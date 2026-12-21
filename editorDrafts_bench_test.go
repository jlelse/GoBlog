package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"go.goblog.app/app/pkgs/htmlbuilder"
)

func benchmarkEditorDraftsApp(b *testing.B, draftContents ...string) (*goBlog, string, *configBlog, context.Context) {
	b.Helper()
	app := &goBlog{cfg: createDefaultTestConfig(b)}
	require.NoError(b, app.initConfig(false))
	b.Cleanup(app.shutdown.ShutdownAndWait)
	require.NoError(b, app.initTemplateStrings())
	blog, bc := app.getBlog(nil)
	ctx := context.Background()
	for i, content := range draftContents {
		var id string
		if i == 0 {
			drafts := ensureEditorDraftForTest(b, app, ctx, blog, bc)
			id = drafts.resolveID("")
		} else {
			var err error
			id, err = app.createEditorDraft(ctx, blog, bc, nil)
			require.NoError(b, err)
		}
		if len(content) == 0 {
			continue
		}
		changed := false
		err := app.setEditorDraftContent(ctx, blog, bc, id, []byte(content), nil, func(changedNow bool, _ uint64) { changed = changedNow })
		require.NoError(b, err)
		require.True(b, changed)
	}
	return app, blog, bc, ctx
}

func BenchmarkEditorDraftLabel(b *testing.B) {
	app := &goBlog{cfg: createDefaultTestConfig(b)}
	require.NoError(b, app.initConfig(false))
	b.Cleanup(app.shutdown.ShutdownAndWait)
	body := strings.Repeat("Paragraph with some **markdown** and a [link](https://example.com).\n\n", 40)
	for _, tc := range []struct {
		name    string
		content string
	}{
		{"title", "---\ntitle: A normal post title\nsection: posts\n---\n" + body},
		{"fallback", body},
		{"fallback-with-code", "First paragraph.\n\n```go\n" + strings.Repeat("func example() { println(\"hello\") }\n", 100) + "```\n"},
		{"invalid-yaml", "---\ntitle: One\ntitle: Two\n---\n" + body},
	} {
		b.Run(tc.name, func(b *testing.B) {
			content := []byte(tc.content)
			b.SetBytes(int64(len(content)))
			b.ReportAllocs()
			for b.Loop() {
				if app.editorDraftLabel(content) == "" && tc.name != "invalid-yaml" {
					b.Fatal("missing label")
				}
			}
		})
	}
}

func BenchmarkEditorDraftSave(b *testing.B) {
	payloads := [][]byte{
		[]byte("---\ntitle: Draft A\n---\n" + strings.Repeat("Some content for draft A. ", 2500)),
		[]byte("---\ntitle: Draft B\n---\n" + strings.Repeat("Some content for draft B. ", 2500)),
	}
	otherContent := "---\ntitle: Other draft\n---\n" + strings.Repeat("Other content. ", 4000)
	for _, tc := range []struct {
		name        string
		otherDrafts int
	}{
		{"single-draft", 0},
		{"multiple-drafts", 4},
	} {
		b.Run(tc.name, func(b *testing.B) {
			contents := make([]string, 0, 1+tc.otherDrafts)
			activeDraftID := "1"
			if tc.otherDrafts > 0 {
				contents = append(contents, otherContent)
				activeDraftID = "2"
			}
			contents = append(contents, string(payloads[1]))
			for range tc.otherDrafts {
				contents = append(contents, otherContent)
			}
			app, blog, bc, ctx := benchmarkEditorDraftsApp(b, contents...)
			changed := false
			err := app.setEditorDraftContent(ctx, blog, bc, activeDraftID, payloads[1], nil, func(changedNow bool, _ uint64) { changed = changedNow })
			require.NoError(b, err)
			require.False(b, changed)
			b.SetBytes(int64(len(payloads[0])))
			b.ReportAllocs()
			for i := 0; b.Loop(); i++ {
				changed := false
				err := app.setEditorDraftContent(ctx, blog, bc, activeDraftID, payloads[i&1], nil, func(changedNow bool, _ uint64) { changed = changedNow })
				if err != nil || !changed {
					b.Fatalf("unexpected save result: changed=%v err=%v", changed, err)
				}
			}
		})
	}
}

func BenchmarkEditorRenderData(b *testing.B) {
	content := "---\ntitle: Draft title\nstatus: draft\n---\n" + strings.Repeat("Some draft content with **markdown**. ", 200)
	app, _, _, _ := benchmarkEditorDraftsApp(b, content, "Fallback title line\n\nMore content.", content, "", content)
	b.ReportAllocs()
	for b.Loop() {
		req := httptest.NewRequest(http.MethodGet, "/editor?draft=2", nil)
		edrd, err := app.newEditorRenderData(req)
		require.NoError(b, err)
		if len(edrd.drafts.Drafts) != 5 || edrd.currentDraftID != "2" {
			b.Fatal("unexpected editor render data")
		}
	}
}

func BenchmarkRenderEditorDrafts(b *testing.B) {
	app := &goBlog{cfg: createDefaultTestConfig(b)}
	require.NoError(b, app.initConfig(false))
	b.Cleanup(app.shutdown.ShutdownAndWait)
	require.NoError(b, app.initTemplateStrings())
	rd := &renderData{Blog: app.cfg.Blogs[app.cfg.DefaultBlog]}
	edrd := &editorRenderData{
		currentDraftID: "1",
		drafts: &editorDrafts{Drafts: []*editorDraft{
			{ID: "1", Label: "First draft"},
			{ID: "2", Label: "Second draft"},
			{ID: "3", Label: ""},
		}},
	}
	hb := htmlbuilder.NewHTMLBuilder(io.Discard)
	b.ReportAllocs()
	for b.Loop() {
		app.renderEditorDrafts(hb, rd, edrd)
	}
}
