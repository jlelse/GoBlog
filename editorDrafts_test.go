package main

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/PuerkitoBio/goquery"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func ensureEditorDraftForTest(t testing.TB, app *goBlog, ctx context.Context, blog string, bc *configBlog) *editorDrafts {
	t.Helper()
	bc.esm.Lock()
	defer bc.esm.Unlock()
	drafts, err := app.ensureEditorDraftLocked(ctx, blog)
	require.NoError(t, err)
	return drafts
}

func TestEditorDrafts(t *testing.T) {
	app := &goBlog{cfg: createDefaultTestConfig(t)}
	require.NoError(t, app.initConfig(false))
	blog, bc := app.getBlog(nil)
	ctx := context.Background()

	drafts := ensureEditorDraftForTest(t, app, ctx, blog, bc)
	require.Len(t, drafts.Drafts, 1)
	assert.Equal(t, "1", drafts.resolveID(""))
	assert.Equal(t, "1", drafts.resolveID("missing"))

	id, err := app.createEditorDraft(ctx, blog, bc, nil)
	require.NoError(t, err)
	assert.Equal(t, "2", id)

	changed := false
	err = app.setEditorDraftContent(ctx, blog, bc, id, []byte("Content"), nil, func(changedNow bool, _ uint64) { changed = changedNow })
	require.NoError(t, err)
	assert.True(t, changed)

	changed = false
	err = app.setEditorDraftContent(ctx, blog, bc, id, []byte("Content"), nil, func(changedNow bool, _ uint64) { changed = changedNow })
	require.NoError(t, err)
	assert.False(t, changed)

	drafts, err = app.loadEditorDrafts(ctx, blog)
	require.NoError(t, err)
	assert.Equal(t, "Content", drafts.findDraft("2").Label)
	content, _, err := app.loadEditorDraftContentAndGeneration(ctx, blog, "2")
	require.NoError(t, err)
	assert.Equal(t, "Content", string(content))
	content, _, err = app.loadEditorDraftContentAndGeneration(ctx, blog, "1")
	require.NoError(t, err)
	assert.Empty(t, content)

	nextID, err := app.deleteEditorDraft(ctx, blog, bc, "2", nil)
	require.NoError(t, err)
	assert.Equal(t, "1", nextID)
	content, _, err = app.loadEditorDraftContentAndGeneration(ctx, blog, "2")
	require.NoError(t, err)
	assert.Empty(t, content)

	err = app.setEditorDraftContent(ctx, blog, bc, "2", []byte("Deleted"), nil, nil)
	require.ErrorIs(t, err, errEditorDraftNotFound)
	err = app.setEditorDraftContent(ctx, blog, bc, "invalid", []byte("Invalid"), nil, nil)
	require.ErrorIs(t, err, errEditorDraftNotFound)

	nextID, err = app.deleteEditorDraft(ctx, blog, bc, "1", nil)
	require.NoError(t, err)
	assert.NotEmpty(t, nextID)
	drafts, err = app.loadEditorDrafts(ctx, blog)
	require.NoError(t, err)
	require.Len(t, drafts.Drafts, 1)
	assert.Equal(t, nextID, drafts.Drafts[0].ID)
}

func TestEditorDraftsMigration(t *testing.T) {
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "migration.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	_, err = db.Exec("create table persistent_cache (key text primary key, data blob, date text not null)")
	require.NoError(t, err)
	for key, data := range map[string][]byte{
		"editorstate_en":    []byte("Legacy content"),
		"editorstate_de":    {},
		"editorstate_extra": []byte("not a blog key"),
		"editorstate_":      []byte("empty blog key"),
		"other_key":         []byte("keep me"),
	} {
		_, err = db.Exec("insert into persistent_cache (key, data, date) values (?, ?, ?)", key, data, "2020-01-01T00:00:00Z")
		require.NoError(t, err)
	}
	migration, err := dbMigrations.ReadFile("dbmigrations/00047.sql")
	require.NoError(t, err)
	_, err = db.Exec(string(migration))
	require.NoError(t, err)

	rows, err := db.Query("select blog, content from editor_drafts order by blog")
	require.NoError(t, err)
	defer rows.Close()
	got := map[string]string{}
	for rows.Next() {
		var blog string
		var content []byte
		require.NoError(t, rows.Scan(&blog, &content))
		got[blog] = string(content)
	}
	require.NoError(t, rows.Err())
	assert.Equal(t, map[string]string{
		"de":    "",
		"en":    "Legacy content",
		"extra": "not a blog key",
	}, got)

	var remaining int
	require.NoError(t, db.QueryRow("select count(*) from persistent_cache where key like 'editorstate!_%' escape '!'").Scan(&remaining))
	assert.Equal(t, 0, remaining)
	require.NoError(t, db.QueryRow("select count(*) from persistent_cache where key = 'other_key'").Scan(&remaining))
	assert.Equal(t, 1, remaining)
}

func TestEditorDraftLabel(t *testing.T) {
	app := &goBlog{cfg: createDefaultTestConfig(t)}
	require.NoError(t, app.initConfig(false))
	assert.Empty(t, app.editorDraftLabel(nil))
	assert.Empty(t, app.editorDraftLabel([]byte(" \n\t ")))
	assert.Equal(t, "First line", app.editorDraftLabel([]byte("First line\n\nSecond paragraph")))
	assert.Equal(t, "My Title", app.editorDraftLabel([]byte("---\ntitle: My Title\nstatus: draft\n---\nBody")))
	assert.Equal(t, "Quoted Title", app.editorDraftLabel([]byte("---\ntitle: \"Quoted Title\"\n---\nBody")))
	assert.Equal(t, "Plus Separator", app.editorDraftLabel([]byte("+++\ntitle: Plus Separator\n+++\nBody")))
	assert.Equal(t, "Another Title", app.editorDraftLabel([]byte("xxx\ntitle: Another Title\nxxx\nBody")))
	assert.Equal(t, "Body line", app.editorDraftLabel([]byte("---\nstatus: draft\n---\n\nBody line")))
	assert.Empty(t, app.editorDraftLabel([]byte("---\nstatus: draft\n---\n")))
	assert.Empty(t, app.editorDraftLabel([]byte("---\ntitle: One\ntitle: Two\n---\nBody")))
	long := strings.Repeat("a", 100)
	assert.Equal(t, strings.Repeat("a", 27)+"…", app.editorDraftLabel([]byte(long)))
}

func TestServeEditorDrafts(t *testing.T) {
	app := &goBlog{cfg: createDefaultTestConfig(t)}
	require.NoError(t, app.initConfig(false))
	require.NoError(t, app.initTemplateStrings())
	blog, bc := app.getBlog(nil)
	ctx := context.Background()
	ensureEditorDraftForTest(t, app, ctx, blog, bc)
	id, err := app.createEditorDraft(ctx, blog, bc, nil)
	require.NoError(t, err)
	require.Equal(t, "2", id)
	err = app.setEditorDraftContent(ctx, blog, bc, id, []byte("---\ntitle: Second\n---\nBody"), nil, nil)
	require.NoError(t, err)

	t.Run("New draft preserves query params", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/editor?p%3Atitle=Hello", nil)
		req.Form = url.Values{"editoraction": {"newdraft"}}
		rec := httptest.NewRecorder()
		app.serveEditorPost(rec, req)
		assert.Equal(t, http.StatusFound, rec.Code)
		assert.Equal(t, "/editor?draft=3&p%3Atitle=Hello", rec.Header().Get("Location"))
	})

	t.Run("Delete draft", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/editor", nil)
		req.Form = url.Values{"editoraction": {"deletedraft"}, "draft": {"3"}}
		rec := httptest.NewRecorder()
		app.serveEditorPost(rec, req)
		assert.Equal(t, http.StatusFound, rec.Code)
		assert.Equal(t, "/editor?draft=1", rec.Header().Get("Location"))
	})

	t.Run("Render selector and websocket path", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/editor", nil)
		rec := httptest.NewRecorder()
		app.serveEditor(rec, req.WithContext(context.WithValue(req.Context(), blogKey, blog)))
		require.Equal(t, http.StatusOK, rec.Code)
		doc, err := goquery.NewDocumentFromReader(rec.Body)
		require.NoError(t, err)
		selectEl := doc.Find("#editor-drafts-select")
		require.Equal(t, 1, selectEl.Length())
		assert.Equal(t, 2, selectEl.Find("option").Length())
		assert.Equal(t, "Draft 1", selectEl.Find("option").Eq(0).Text())
		assert.Equal(t, "Second", selectEl.Find("option").Eq(1).Text())
		assert.Equal(t, "1", selectEl.Find("option[selected]").AttrOr("value", ""))
		assert.Equal(t, "/editor/ws?preview=1&sync=1&draft=1", doc.Find("#editor-create").AttrOr("data-ws", ""))
	})

	t.Run("Render selected draft", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/editor?draft=2", nil)
		rec := httptest.NewRecorder()
		app.serveEditor(rec, req.WithContext(context.WithValue(req.Context(), blogKey, blog)))
		require.Equal(t, http.StatusOK, rec.Code)
		doc, err := goquery.NewDocumentFromReader(rec.Body)
		require.NoError(t, err)
		assert.Equal(t, "2", doc.Find("#editor-drafts-select option[selected]").AttrOr("value", ""))
		assert.Equal(t, "/editor/ws?preview=1&sync=1&draft=2", doc.Find("#editor-create").AttrOr("data-ws", ""))
		assert.Equal(t, "2", doc.Find("#editor-drafts-current").AttrOr("value", ""))
		assert.Contains(t, doc.Find("#editor-create").Text(), "Body")
		assert.Equal(t, "2", doc.Find("form.fw input[name='draft']").AttrOr("value", ""))
	})

	t.Run("Render selected draft with normalized ID", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/editor?draft=02", nil)
		rec := httptest.NewRecorder()
		app.serveEditor(rec, req.WithContext(context.WithValue(req.Context(), blogKey, blog)))
		require.Equal(t, http.StatusOK, rec.Code)
		doc, err := goquery.NewDocumentFromReader(rec.Body)
		require.NoError(t, err)
		assert.Equal(t, "2", doc.Find("#editor-drafts-select option[selected]").AttrOr("value", ""))
		assert.Equal(t, "/editor/ws?preview=1&sync=1&draft=2", doc.Find("#editor-create").AttrOr("data-ws", ""))
		assert.Equal(t, "2", doc.Find("#editor-drafts-current").AttrOr("value", ""))
	})

	t.Run("Render missing draft falls back to first draft", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/editor?draft=999", nil)
		rec := httptest.NewRecorder()
		app.serveEditor(rec, req.WithContext(context.WithValue(req.Context(), blogKey, blog)))
		require.Equal(t, http.StatusOK, rec.Code)
		doc, err := goquery.NewDocumentFromReader(rec.Body)
		require.NoError(t, err)
		assert.Equal(t, "1", doc.Find("#editor-drafts-select option[selected]").AttrOr("value", ""))
		assert.Equal(t, "1", doc.Find("#editor-drafts-current").AttrOr("value", ""))
		assert.Equal(t, "/editor/ws?preview=1&sync=1&draft=1", doc.Find("#editor-create").AttrOr("data-ws", ""))
	})
}

func TestClearEditorDraftAfterPublish(t *testing.T) {
	app := &goBlog{cfg: createDefaultTestConfig(t)}
	require.NoError(t, app.initConfig(false))
	require.NoError(t, app.initTemplateStrings())
	blog, bc := app.getBlog(nil)
	ctx := context.Background()
	drafts := ensureEditorDraftForTest(t, app, ctx, blog, bc)
	draftID := drafts.Drafts[0].ID
	generation := uint64(0)
	err := app.setEditorDraftContent(ctx, blog, bc, draftID, []byte("---\ntitle: Draft\n---\nBody"), &generation, nil)
	require.NoError(t, err)

	app.clearEditorDraftAfterPublish(blog, bc, draftID)
	content, _, err := app.loadEditorDraftContentAndGeneration(ctx, blog, draftID)
	require.NoError(t, err)
	assert.Empty(t, content)

	err = app.setEditorDraftContent(ctx, blog, bc, draftID, []byte("Stale"), &generation, nil)
	require.ErrorIs(t, err, errEditorDraftStale)
	content, _, err = app.loadEditorDraftContentAndGeneration(ctx, blog, draftID)
	require.NoError(t, err)
	assert.Empty(t, content)
}

func TestEditorReplyPresetDoesNotCreateDraft(t *testing.T) {
	app := &goBlog{cfg: createDefaultTestConfig(t)}
	require.NoError(t, app.initConfig(false))
	blog, _ := app.getBlog(nil)
	req := httptest.NewRequest(http.MethodGet, "/editor?p%3Areplylink=https%3A%2F%2Fexample.com", nil)
	edrd, err := app.newEditorRenderData(req)
	require.NoError(t, err)
	assert.Nil(t, edrd.drafts)
	assert.Empty(t, edrd.currentDraftID)
	drafts, err := app.loadEditorDrafts(context.Background(), blog)
	require.NoError(t, err)
	assert.Empty(t, drafts.Drafts)
}

func TestEditorDraftsConcurrentSave(t *testing.T) {
	app := &goBlog{cfg: createDefaultTestConfig(t)}
	require.NoError(t, app.initConfig(false))
	blog, bc := app.getBlog(nil)
	ctx := context.Background()
	drafts := ensureEditorDraftForTest(t, app, ctx, blog, bc)
	draftID := drafts.resolveID("")
	const n = 10
	contents := make([]string, n)
	for i := range n {
		contents[i] = fmt.Sprintf("Draft content %d", i)
	}
	var wg sync.WaitGroup
	var lastNotified string
	errs := make(chan error, n)
	for cerr := range n {
		wg.Go(func() {
			err := app.setEditorDraftContent(ctx, blog, bc, draftID, []byte(contents[cerr]), nil, func(changed bool, _ uint64) {
				if changed {
					lastNotified = contents[cerr]
				}
			})
			if err != nil {
				errs <- err
			}
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	content, _, err := app.loadEditorDraftContentAndGeneration(ctx, blog, draftID)
	require.NoError(t, err)
	assert.Contains(t, contents, string(content))
	assert.Equal(t, string(content), lastNotified)
	loaded, err := app.loadEditorDrafts(ctx, blog)
	require.NoError(t, err)
	require.Len(t, loaded.Drafts, 1)
	assert.Equal(t, string(content), loaded.Drafts[0].Label)

	// Concurrent saves of identical content should all report no change and no error.
	err = app.setEditorDraftContent(ctx, blog, bc, draftID, []byte("Same content"), nil, nil)
	require.NoError(t, err)
	errs = make(chan error, n)
	changedResults := make(chan bool, n)
	for range n {
		wg.Go(func() {
			changed := false
			err := app.setEditorDraftContent(ctx, blog, bc, draftID, []byte("Same content"), nil, func(changedNow bool, _ uint64) { changed = changedNow })
			if err != nil {
				errs <- err
				return
			}
			changedResults <- changed
		})
	}
	wg.Wait()
	close(errs)
	close(changedResults)
	for err := range errs {
		require.NoError(t, err)
	}
	for changed := range changedResults {
		assert.False(t, changed)
	}
}

func TestEditorDraftsConcurrentCreate(t *testing.T) {
	app := &goBlog{cfg: createDefaultTestConfig(t)}
	require.NoError(t, app.initConfig(false))
	blog, bc := app.getBlog(nil)
	ctx := context.Background()
	const n = 10
	var wg sync.WaitGroup
	ids := make(chan string, n)
	errs := make(chan error, n)
	for range n {
		wg.Go(func() {
			id, err := app.createEditorDraft(ctx, blog, bc, nil)
			if err != nil {
				errs <- err
				return
			}
			ids <- id
		})
	}
	wg.Wait()
	close(ids)
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	seen := map[string]bool{}
	for id := range ids {
		require.NotEmpty(t, id)
		require.False(t, seen[id], "duplicate draft ID %q", id)
		seen[id] = true
	}
	drafts, err := app.loadEditorDrafts(ctx, blog)
	require.NoError(t, err)
	require.Len(t, drafts.Drafts, n)
}
