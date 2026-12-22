package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"time"
)

var (
	errEditorDraftNotFound = errors.New("editor draft not found")
	errEditorDraftStale    = errors.New("editor draft changed")
)

type editorDraft struct {
	ID    string
	Label string
}

type editorDrafts struct {
	Drafts []*editorDraft
}

type editorDraftListEntry struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

func (a *goBlog) editorDraftListEntries(lang string, drafts *editorDrafts) []editorDraftListEntry {
	if drafts == nil {
		return []editorDraftListEntry{}
	}
	fallbackPrefix := a.ts.GetTemplateStringVariant(lang, "editordraft")
	entries := make([]editorDraftListEntry, 0, len(drafts.Drafts))
	for _, draft := range drafts.Drafts {
		label := draft.Label
		if label == "" {
			label = fallbackPrefix + " " + draft.ID
		}
		entries = append(entries, editorDraftListEntry{ID: draft.ID, Label: label})
	}
	return entries
}

func (a *goBlog) editorDraftListMessage(lang string, drafts *editorDrafts) ([]byte, error) {
	return json.Marshal(a.editorDraftListEntries(lang, drafts))
}

// Must be called with bc.esm held.
func (bc *configBlog) editorDraftRevision(draftID string) uint64 {
	return bc.esrevs[draftID]
}

// Must be called with bc.esm held.
func (bc *configBlog) nextEditorDraftRevision(draftID string) uint64 {
	if bc.esrevs == nil {
		bc.esrevs = make(map[string]uint64)
	}
	bc.esrevs[draftID]++
	return bc.esrevs[draftID]
}

func normalizeEditorDraftID(draftID string) string {
	if id, err := strconv.ParseInt(draftID, 10, 64); err == nil {
		return strconv.FormatInt(id, 10)
	}
	return draftID
}

func (a *goBlog) loadEditorDrafts(ctx context.Context, blog string) (*editorDrafts, error) {
	rows, err := a.db.QueryContext(ctx, "select id, title from editor_drafts where blog = @blog order by id", sql.Named("blog", blog))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	drafts := &editorDrafts{}
	for rows.Next() {
		var id int64
		var title string
		if err := rows.Scan(&id, &title); err != nil {
			return nil, err
		}
		drafts.Drafts = append(drafts.Drafts, &editorDraft{
			ID:    strconv.FormatInt(id, 10),
			Label: title,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return drafts, nil
}

func (a *goBlog) ensureEditorDraftLocked(ctx context.Context, blog string) (*editorDrafts, error) {
	drafts, err := a.loadEditorDrafts(ctx, blog)
	if err != nil {
		return nil, err
	}
	if len(drafts.Drafts) > 0 {
		return drafts, nil
	}
	id, err := a.insertEditorDraft(ctx, blog)
	if err != nil {
		return nil, err
	}
	return &editorDrafts{Drafts: []*editorDraft{{ID: id}}}, nil
}

func (a *goBlog) insertEditorDraft(ctx context.Context, blog string) (string, error) {
	res, err := a.db.ExecContext(ctx, "insert into editor_drafts (blog) values (@blog)", sql.Named("blog", blog))
	if err != nil {
		return "", err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return "", err
	}
	return strconv.FormatInt(id, 10), nil
}

func (a *goBlog) loadEditorDraftContentAndGeneration(ctx context.Context, blog, draftID string) ([]byte, uint64, error) {
	id, err := strconv.ParseInt(draftID, 10, 64)
	if err != nil {
		return nil, 0, nil
	}
	row, err := a.db.QueryRowContext(ctx, "select content, generation from editor_drafts where blog = @blog and id = @id",
		sql.Named("blog", blog), sql.Named("id", id))
	if err != nil {
		return nil, 0, err
	}
	var content []byte
	var generation uint64
	if err := row.Scan(&content, &generation); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, 0, nil
		}
		return nil, 0, err
	}
	return content, generation, nil
}

func (d *editorDrafts) findDraft(id string) *editorDraft {
	for _, draft := range d.Drafts {
		if draft.ID == id {
			return draft
		}
	}
	return nil
}

func (d *editorDrafts) resolveID(id string) string {
	if id != "" && d.findDraft(id) != nil {
		return id
	}
	if len(d.Drafts) > 0 {
		return d.Drafts[0].ID
	}
	return ""
}

func (a *goBlog) editorDraftExists(ctx context.Context, blog string, id int64) (bool, error) {
	row, err := a.db.QueryRowContext(ctx,
		"select exists(select 1 from editor_drafts where blog = @blog and id = @id)",
		sql.Named("blog", blog), sql.Named("id", id))
	if err != nil {
		return false, err
	}
	var exists int
	if err := row.Scan(&exists); err != nil {
		return false, err
	}
	return exists != 0, nil
}

func (a *goBlog) setEditorDraftContent(ctx context.Context, blog string, bc *configBlog, draftID string, content []byte, expectedGeneration *uint64, onSaved func(changed bool, revision uint64)) error {
	id, err := strconv.ParseInt(draftID, 10, 64)
	if err != nil {
		return errEditorDraftNotFound
	}
	draftKey := strconv.FormatInt(id, 10)
	if content == nil {
		content = []byte{}
	}
	bc.esm.Lock()
	defer bc.esm.Unlock()
	row, err := a.db.QueryRowContext(ctx, "select content, generation from editor_drafts where blog = @blog and id = @id",
		sql.Named("blog", blog), sql.Named("id", id))
	if err != nil {
		return err
	}
	var existing []byte
	var generation uint64
	err = row.Scan(&existing, &generation)
	if errors.Is(err, sql.ErrNoRows) {
		return errEditorDraftNotFound
	}
	if err != nil {
		return err
	}
	if expectedGeneration != nil && *expectedGeneration != generation {
		return errEditorDraftStale
	}
	if bytes.Equal(existing, content) {
		if onSaved != nil {
			onSaved(false, bc.editorDraftRevision(draftKey))
		}
		return nil
	}
	label := a.editorDraftLabel(content)
	res, err := a.db.ExecContext(ctx,
		"update editor_drafts set content = @newcontent, title = @title where blog = @blog and id = @id and content <> @newcontent",
		sql.Named("newcontent", content), sql.Named("title", label), sql.Named("blog", blog), sql.Named("id", id))
	if err != nil {
		return err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		exists, err := a.editorDraftExists(ctx, blog, id)
		if err != nil {
			return err
		}
		if !exists {
			return errEditorDraftNotFound
		}
		if onSaved != nil {
			onSaved(false, bc.editorDraftRevision(draftKey))
		}
		return nil
	}
	revision := bc.nextEditorDraftRevision(draftKey)
	if onSaved != nil {
		onSaved(true, revision)
	}
	return nil
}

func (a *goBlog) createEditorDraft(ctx context.Context, blog string, bc *configBlog, onChanged func(*editorDrafts)) (string, error) {
	bc.esm.Lock()
	defer bc.esm.Unlock()
	id, err := a.insertEditorDraft(ctx, blog)
	if err != nil {
		return "", err
	}
	drafts, err := a.loadEditorDrafts(ctx, blog)
	if err != nil {
		return "", err
	}
	if onChanged != nil {
		onChanged(drafts)
	}
	return id, nil
}

func (a *goBlog) deleteEditorDraft(ctx context.Context, blog string, bc *configBlog, draftID string, onChanged func(*editorDrafts)) (string, error) {
	bc.esm.Lock()
	defer bc.esm.Unlock()
	if id, err := strconv.ParseInt(draftID, 10, 64); err == nil {
		if _, err := a.db.ExecContext(ctx, "delete from editor_drafts where blog = @blog and id = @id",
			sql.Named("blog", blog), sql.Named("id", id)); err != nil {
			return "", err
		}
		draftKey := strconv.FormatInt(id, 10)
		delete(bc.esrevs, draftKey)
		a.closeEditorDraftConnections(bc, draftKey)
	}
	drafts, err := a.loadEditorDrafts(ctx, blog)
	if err != nil {
		return "", err
	}
	if len(drafts.Drafts) == 0 {
		newID, err := a.insertEditorDraft(ctx, blog)
		if err != nil {
			return "", err
		}
		drafts = &editorDrafts{Drafts: []*editorDraft{{ID: newID}}}
		if onChanged != nil {
			onChanged(drafts)
		}
		return newID, nil
	}
	if onChanged != nil {
		onChanged(drafts)
	}
	return drafts.Drafts[0].ID, nil
}

func (a *goBlog) broadcastEditorDraftList(bc *configBlog, drafts *editorDrafts) {
	payload, err := a.editorDraftListMessage(bc.Lang, drafts)
	if err != nil {
		a.error("Failed to encode editor draft list", "err", err)
		return
	}
	bc.esws.Range(func(key, value any) bool {
		ec, ok := value.(*editorWSConnection)
		if !ok {
			return true
		}
		if !ec.sendText("drafts:", payload) {
			bc.esws.Delete(key)
		}
		return true
	})
}

func (a *goBlog) clearEditorDraftAfterPublish(blog string, bc *configBlog, draftID string) {
	id, err := strconv.ParseInt(draftID, 10, 64)
	if err != nil {
		return
	}
	draftKey := strconv.FormatInt(id, 10)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	bc.esm.Lock()
	res, err := a.db.ExecContext(ctx,
		"update editor_drafts set content = x'', title = '', generation = generation + 1 where blog = @blog and id = @id",
		sql.Named("blog", blog), sql.Named("id", id))
	if err != nil {
		bc.esm.Unlock()
		a.error("Failed to clear editor draft", "err", err)
		return
	}
	affected, err := res.RowsAffected()
	if err != nil {
		bc.esm.Unlock()
		a.error("Failed to clear editor draft", "err", err)
		return
	}
	if affected == 0 {
		bc.esm.Unlock()
		return
	}
	var generation uint64
	row, err := a.db.QueryRowContext(ctx, "select generation from editor_drafts where blog = @blog and id = @id",
		sql.Named("blog", blog), sql.Named("id", id))
	if err != nil {
		bc.esm.Unlock()
		a.error("Failed to load editor draft generation", "err", err)
		return
	}
	if err := row.Scan(&generation); err != nil {
		bc.esm.Unlock()
		a.error("Failed to load editor draft generation", "err", err)
		return
	}
	bc.nextEditorDraftRevision(draftKey)
	bc.esws.Range(func(key, value any) bool {
		ec, ok := value.(*editorWSConnection)
		if !ok || ec.draftID != draftKey {
			return true
		}
		ec.setContent(nil)
		if !ec.sendText("cleared:", nil) ||
			!ec.sendText("draftgen:", []byte(strconv.FormatUint(generation, 10))) ||
			!ec.sendText("sync:", []byte{}) {
			bc.esws.Delete(key)
		}
		return true
	})
	bc.esm.Unlock()
}

func (a *goBlog) closeEditorDraftConnections(bc *configBlog, draftID string) {
	bc.esws.Range(func(key, value any) bool {
		ec, ok := value.(*editorWSConnection)
		if ok && ec.draftID == draftID {
			bc.esws.Delete(key)
			_ = ec.conn.CloseNow()
		}
		return true
	})
}

func (a *goBlog) editorDraftLabel(content []byte) string {
	p := &post{Content: string(content)}
	if err := a.processContentAndParameters(p); err != nil {
		return ""
	}
	if title := p.Title(); title != "" {
		p.RenderedTitle = a.renderMdTitle(title)
	}
	return a.titleOrFallback(p)
}
