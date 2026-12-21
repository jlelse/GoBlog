package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func dialWS(t *testing.T, h http.Handler, query string) *websocket.Conn {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	wsURL := "ws://" + strings.TrimPrefix(srv.URL, "http://") + "/editor/ws?" + query
	c, resp, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close(); _ = resp.Body.Close() })
	require.NotNil(t, c)
	return c
}

func readInitialSync(t *testing.T, c *websocket.Conn, expected string) {
	t.Helper()
	for {
		mt, msg, err := c.ReadMessage()
		require.NoError(t, err)
		require.Equal(t, websocket.TextMessage, mt)
		if strings.HasPrefix(string(msg), "drafts:") || strings.HasPrefix(string(msg), "draftgen:") {
			continue
		}
		assert.Equal(t, "sync:"+expected, string(msg))
		return
	}
}

func writeDraftSave(t *testing.T, c *websocket.Conn, saveID, draftID, generation, content string) {
	t.Helper()
	require.NoError(t, c.WriteMessage(websocket.BinaryMessage, []byte(saveID+"\n"+draftID+"\n"+generation+"\n"+content)))
}

func saveDraftAndWaitAck(t *testing.T, c *websocket.Conn, saveID, draftID, generation, content string) {
	t.Helper()
	writeDraftSave(t, c, saveID, draftID, generation, content)
	mt, msg, err := c.ReadMessage()
	require.NoError(t, err)
	require.Equal(t, websocket.TextMessage, mt)
	assert.Equal(t, "saved:"+saveID, string(msg))
}

func Test_editorPreview(t *testing.T) {
	app := &goBlog{
		cfg: createDefaultTestConfig(t),
	}
	_ = app.initConfig(false)
	_ = app.initTemplateStrings()

	h := http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		app.serveEditorWebsocket(rw, r.WithContext(context.WithValue(r.Context(), blogKey, "default")))
	})

	c := dialWS(t, h, "preview=1")

	// Should receive the trigger to send content for preview

	mt, msg, err := c.ReadMessage()
	require.NoError(t, err)
	require.Equal(t, websocket.TextMessage, mt)

	msgStr := string(msg)
	assert.Equal(t, "triggerpreview", msgStr)

	// Write correct preview content

	err = c.WriteMessage(websocket.TextMessage, []byte("---\ntitle: Title\nsection: posts\n---\nContent."))
	require.NoError(t, err)

	mt, msg, err = c.ReadMessage()
	require.NoError(t, err)
	require.Equal(t, websocket.TextMessage, mt)

	msgStr = string(msg)
	assert.Contains(t, msgStr, "preview:")
	assert.Contains(t, msgStr, "<h1")
	assert.Contains(t, msgStr, ">Title")
	assert.Contains(t, msgStr, "<p>Content")
	assert.Contains(t, msgStr, "Posts")

	// Write content that fails to render

	err = c.WriteMessage(websocket.TextMessage, []byte("---\ntitle: Title\ntitle: Test\n---\nContent."))
	require.NoError(t, err)

	mt, msg, err = c.ReadMessage()
	require.NoError(t, err)
	require.Equal(t, websocket.TextMessage, mt)

	msgStr = string(msg)
	assert.Equal(t, "preview:yaml: construct errors: line 2: mapping key \"title\" already defined at line 1", msgStr)
}

func Test_editorFormat(t *testing.T) {
	app := &goBlog{
		cfg: createDefaultTestConfig(t),
	}
	_ = app.initConfig(false)
	_ = app.initTemplateStrings()

	h := http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		app.serveEditorWebsocket(rw, r.WithContext(context.WithValue(r.Context(), blogKey, "default")))
	})

	t.Run("Bold with selection", func(t *testing.T) {
		c := dialWS(t, h, "preview=1")

		// Consume triggerpreview
		mt, msg, err := c.ReadMessage()
		require.NoError(t, err)
		require.Equal(t, websocket.TextMessage, mt)
		require.Equal(t, "triggerpreview", string(msg))

		// "Hello World": select "World" at bytes 6..11
		err = c.WriteMessage(websocket.TextMessage, []byte("format:bold:6:11:Hello World"))
		require.NoError(t, err)

		mt, msg, err = c.ReadMessage()
		require.NoError(t, err)
		require.Equal(t, websocket.TextMessage, mt)
		assert.Equal(t, "formatted:Hello **World**:15", string(msg))
	})

	t.Run("Italic with selection", func(t *testing.T) {
		c := dialWS(t, h, "preview=1")

		mt, msg, err := c.ReadMessage()
		require.NoError(t, err)
		require.Equal(t, "triggerpreview", string(msg))

		// "Hello World": select "Hello" at bytes 0..5
		err = c.WriteMessage(websocket.TextMessage, []byte("format:italic:0:5:Hello World"))
		require.NoError(t, err)

		mt, msg, err = c.ReadMessage()
		require.NoError(t, err)
		require.Equal(t, websocket.TextMessage, mt)
		assert.Equal(t, "formatted:*Hello* World:7", string(msg))
	})

	t.Run("Strikethrough with selection", func(t *testing.T) {
		c := dialWS(t, h, "preview=1")

		mt, msg, err := c.ReadMessage()
		require.NoError(t, err)
		require.Equal(t, "triggerpreview", string(msg))

		// "Hello World": select "World" at bytes 6..11
		err = c.WriteMessage(websocket.TextMessage, []byte("format:strikethrough:6:11:Hello World"))
		require.NoError(t, err)

		mt, msg, err = c.ReadMessage()
		require.NoError(t, err)
		require.Equal(t, websocket.TextMessage, mt)
		assert.Equal(t, "formatted:Hello ~~World~~:15", string(msg))
	})

	t.Run("Link with selection", func(t *testing.T) {
		c := dialWS(t, h, "preview=1")

		mt, msg, err := c.ReadMessage()
		require.NoError(t, err)
		require.Equal(t, "triggerpreview", string(msg))

		// "Hello World": select "World" at bytes 6..11
		err = c.WriteMessage(websocket.TextMessage, []byte("format:link:6:11:Hello World"))
		require.NoError(t, err)

		mt, msg, err = c.ReadMessage()
		require.NoError(t, err)
		require.Equal(t, websocket.TextMessage, mt)
		// [World]() — cursor after "(" at position 14
		assert.Equal(t, "formatted:Hello [World]():14", string(msg))
	})

	t.Run("Link with no selection", func(t *testing.T) {
		c := dialWS(t, h, "preview=1")

		mt, msg, err := c.ReadMessage()
		require.NoError(t, err)
		require.Equal(t, "triggerpreview", string(msg))

		// start==end=5, inserts []()
		err = c.WriteMessage(websocket.TextMessage, []byte("format:link:5:5:Hello World"))
		require.NoError(t, err)

		mt, msg, err = c.ReadMessage()
		require.NoError(t, err)
		require.Equal(t, websocket.TextMessage, mt)
		// []() = 4 chars, cursor after "[" at 5+1=6
		assert.Equal(t, "formatted:Hello[]() World:6", string(msg))
	})

	t.Run("Bold with no selection inserts markers", func(t *testing.T) {
		c := dialWS(t, h, "preview=1")

		mt, msg, err := c.ReadMessage()
		require.NoError(t, err)
		require.Equal(t, "triggerpreview", string(msg))

		// start==end=5 means no selection, inserts empty bold markers
		err = c.WriteMessage(websocket.TextMessage, []byte("format:bold:5:5:Hello World"))
		require.NoError(t, err)

		mt, msg, err = c.ReadMessage()
		require.NoError(t, err)
		require.Equal(t, websocket.TextMessage, mt)
		// "Hello" + "****" + " World" = "Hello**** World", cursor at 5+2=7
		assert.Equal(t, "formatted:Hello**** World:7", string(msg))
	})

	t.Run("Unknown action is ignored", func(t *testing.T) {
		c := dialWS(t, h, "preview=1")

		mt, msg, err := c.ReadMessage()
		require.NoError(t, err)
		require.Equal(t, "triggerpreview", string(msg))

		err = c.WriteMessage(websocket.TextMessage, []byte("format:underline:0:5:Hello"))
		require.NoError(t, err)

		// Send something else to get a response (the unknown action sends nothing back)
		err = c.WriteMessage(websocket.TextMessage, []byte("Some content"))
		require.NoError(t, err)

		mt, msg, err = c.ReadMessage()
		require.NoError(t, err)
		require.Equal(t, websocket.TextMessage, mt)
		// Should get a preview for the regular content
		assert.Contains(t, string(msg), "preview:")
	})

	t.Run("Malformed message with too few parts", func(t *testing.T) {
		c := dialWS(t, h, "preview=1")

		mt, msg, err := c.ReadMessage()
		require.NoError(t, err)
		require.Equal(t, "triggerpreview", string(msg))

		err = c.WriteMessage(websocket.TextMessage, []byte("format:bold:0"))
		require.NoError(t, err)

		// Send something else to verify connection still works
		err = c.WriteMessage(websocket.TextMessage, []byte("Test"))
		require.NoError(t, err)

		mt, msg, err = c.ReadMessage()
		require.NoError(t, err)
		require.Equal(t, websocket.TextMessage, mt)
		assert.Contains(t, string(msg), "preview:")
	})

	t.Run("Invalid start value", func(t *testing.T) {
		c := dialWS(t, h, "preview=1")

		mt, msg, err := c.ReadMessage()
		require.NoError(t, err)
		require.Equal(t, "triggerpreview", string(msg))

		err = c.WriteMessage(websocket.TextMessage, []byte("format:bold:abc:5:Hello"))
		require.NoError(t, err)

		// Send something else to verify connection still works
		err = c.WriteMessage(websocket.TextMessage, []byte("Test"))
		require.NoError(t, err)

		mt, msg, err = c.ReadMessage()
		require.NoError(t, err)
		require.Equal(t, websocket.TextMessage, mt)
		assert.Contains(t, string(msg), "preview:")
	})

	t.Run("Start beyond content length", func(t *testing.T) {
		c := dialWS(t, h, "preview=1")

		mt, msg, err := c.ReadMessage()
		require.NoError(t, err)
		require.Equal(t, "triggerpreview", string(msg))

		err = c.WriteMessage(websocket.TextMessage, []byte("format:bold:0:100:Hello"))
		require.NoError(t, err)

		// Send something else to verify connection still works
		err = c.WriteMessage(websocket.TextMessage, []byte("Test"))
		require.NoError(t, err)

		mt, msg, err = c.ReadMessage()
		require.NoError(t, err)
		require.Equal(t, websocket.TextMessage, mt)
		assert.Contains(t, string(msg), "preview:")
	})

	t.Run("Content with colons", func(t *testing.T) {
		c := dialWS(t, h, "preview=1")

		mt, msg, err := c.ReadMessage()
		require.NoError(t, err)
		require.Equal(t, "triggerpreview", string(msg))

		// Content "Hello: World" with selection "World" (positions 7-12)
		err = c.WriteMessage(websocket.TextMessage, []byte("format:bold:7:12:Hello: World"))
		require.NoError(t, err)

		mt, msg, err = c.ReadMessage()
		require.NoError(t, err)
		require.Equal(t, websocket.TextMessage, mt)
		assert.Equal(t, "formatted:Hello: **World**:16", string(msg))
	})

	t.Run("Bold with umlaut content (JS positions converted to byte offsets)", func(t *testing.T) {
		c := dialWS(t, h, "preview=1")

		mt, msg, err := c.ReadMessage()
		require.NoError(t, err)
		require.Equal(t, "triggerpreview", string(msg))

		// "für Fall ist": JS sends positions 4..8 for "Fall" (ü is 1 UTF-16 code unit)
		// Go converts to byte offsets 5..9 (ü is 2 UTF-8 bytes)
		err = c.WriteMessage(websocket.TextMessage, []byte("format:bold:4:8:für Fall ist"))
		require.NoError(t, err)

		mt, resp, err := c.ReadMessage()
		require.NoError(t, err)
		require.Equal(t, websocket.TextMessage, mt)

		respStr := string(resp)
		t.Logf("Response: %s", respStr)
		assert.Equal(t, "formatted:für **Fall** ist:12", respStr)
	})

	t.Run("Bold with emoji and umlaut content", func(t *testing.T) {
		c := dialWS(t, h, "preview=1")

		mt, msg, err := c.ReadMessage()
		require.NoError(t, err)
		require.Equal(t, "triggerpreview", string(msg))

		// "für 😉 Fall ist": JS sends 7..11 for "Fall"
		// (f=0 ü=1 r=2 ' '=3 😉=4,5 ' '=6 F=7 a=8 l=9 l=10)
		err = c.WriteMessage(websocket.TextMessage, []byte("format:bold:7:11:für 😉 Fall ist"))
		require.NoError(t, err)

		mt, resp, err := c.ReadMessage()
		require.NoError(t, err)
		require.Equal(t, websocket.TextMessage, mt)

		respStr := string(resp)
		t.Logf("Response: %s", respStr)
		assert.Equal(t, "formatted:für 😉 **Fall** ist:15", respStr)
	})

	t.Run("Format with sync does not broadcast", func(t *testing.T) {
		c1 := dialWS(t, h, "sync=1")
		readInitialSync(t, c1, "")
		c2 := dialWS(t, h, "sync=1")
		readInitialSync(t, c2, "")

		// Seed state so c2 gets initial sync
		saveDraftAndWaitAck(t, c1, "1", "1", "0", "Initial")

		mt, msg, err := c2.ReadMessage()
		require.NoError(t, err)
		require.Equal(t, "sync:Initial", string(msg))

		// Send format message on c1
		err = c1.WriteMessage(websocket.TextMessage, []byte("format:bold:0:5:Hello"))
		require.NoError(t, err)

		// c1 should receive the formatted response
		mt, msg, err = c1.ReadMessage()
		require.NoError(t, err)
		require.Equal(t, websocket.TextMessage, mt)
		assert.Equal(t, "formatted:**Hello**:9", string(msg))

		// A regular message after format should still sync to c2
		writeDraftSave(t, c1, "2", "1", "0", "After format")

		mt, msg, err = c2.ReadMessage()
		require.NoError(t, err)
		require.Equal(t, websocket.TextMessage, mt)
		assert.Equal(t, "sync:After format", string(msg))
	})
}

func Test_editorSync(t *testing.T) {
	app := &goBlog{
		cfg: createDefaultTestConfig(t),
	}
	_ = app.initConfig(false)
	_ = app.initTemplateStrings()

	h := http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		app.serveEditorWebsocket(rw, r.WithContext(context.WithValue(r.Context(), blogKey, "default")))
	})

	c1 := dialWS(t, h, "sync=1")
	readInitialSync(t, c1, "")
	c2 := dialWS(t, h, "sync=1")
	readInitialSync(t, c2, "")

	// Send message on editor connection 1, should be received by connection 2

	writeDraftSave(t, c1, "1", "1", "0", "Test")

	mt, msg, err := c2.ReadMessage()
	require.NoError(t, err)
	require.Equal(t, websocket.TextMessage, mt)

	msgStr := string(msg)
	assert.Equal(t, "sync:Test", msgStr)

	// Connection 3 should receive the initial state

	c3 := dialWS(t, h, "sync=1")
	readInitialSync(t, c3, "Test")
}

func Test_editorSyncSendsEmptyInitialState(t *testing.T) {
	app := &goBlog{
		cfg: createDefaultTestConfig(t),
	}
	_ = app.initConfig(false)
	_ = app.initTemplateStrings()

	h := http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		app.serveEditorWebsocket(rw, r.WithContext(context.WithValue(r.Context(), blogKey, "default")))
	})

	c1 := dialWS(t, h, "sync=1")
	readInitialSync(t, c1, "")
	c2 := dialWS(t, h, "sync=1")
	readInitialSync(t, c2, "")
	writeDraftSave(t, c1, "1", "1", "0", "Some content")

	mt, msg, err := c2.ReadMessage()
	require.NoError(t, err)
	require.Equal(t, websocket.TextMessage, mt)
	assert.Equal(t, "sync:Some content", string(msg))

	writeDraftSave(t, c1, "2", "1", "0", "")
	mt, msg, err = c2.ReadMessage()
	require.NoError(t, err)
	require.Equal(t, websocket.TextMessage, mt)
	assert.Equal(t, "sync:", string(msg))

	c3 := dialWS(t, h, "sync=1")
	readInitialSync(t, c3, "")
}

func Test_editorSyncDrafts(t *testing.T) {
	app := &goBlog{
		cfg: createDefaultTestConfig(t),
	}
	_ = app.initConfig(false)
	_ = app.initTemplateStrings()
	blog, bc := app.getBlog(nil)
	ensureEditorDraftForTest(t, app, context.Background(), blog, bc)
	draft2, err := app.createEditorDraft(context.Background(), blog, bc, nil)
	require.NoError(t, err)
	require.Equal(t, "2", draft2)

	h := http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		app.serveEditorWebsocket(rw, r.WithContext(context.WithValue(r.Context(), blogKey, "default")))
	})

	c1 := dialWS(t, h, "sync=1&draft=1")
	readInitialSync(t, c1, "")
	c1b := dialWS(t, h, "sync=1&draft=1")
	readInitialSync(t, c1b, "")
	c2 := dialWS(t, h, "sync=1&draft=2")
	readInitialSync(t, c2, "")

	saveDraftAndWaitAck(t, c1, "1", "1", "0", "Draft one")

	mt, msg, err := c1b.ReadMessage()
	require.NoError(t, err)
	require.Equal(t, websocket.TextMessage, mt)
	assert.Equal(t, "sync:Draft one", string(msg))

	// Other drafts do not receive updates
	err = c2.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
	require.NoError(t, err)
	_, _, err = c2.ReadMessage()
	require.Error(t, err)

	// Draft two has its own state
	c2b := dialWS(t, h, "sync=1&draft=2")
	readInitialSync(t, c2b, "")
	writeDraftSave(t, c2b, "1", "2", "0", "Draft two")

	// Draft one does not receive draft two updates
	err = c1.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
	require.NoError(t, err)
	_, _, err = c1.ReadMessage()
	require.Error(t, err)

	c2c := dialWS(t, h, "sync=1&draft=2")
	readInitialSync(t, c2c, "Draft two")

	c1c := dialWS(t, h, "sync=1&draft=1")
	readInitialSync(t, c1c, "Draft one")

	// Unknown draft falls back to the first draft
	c1d := dialWS(t, h, "sync=1&draft=missing")
	mt, msg, err = c1d.ReadMessage()
	require.NoError(t, err)
	require.Equal(t, websocket.TextMessage, mt)
	assert.Equal(t, "draft:1", string(msg))
	readInitialSync(t, c1d, "Draft one")
}

func Test_editorSyncBinarySaveAck(t *testing.T) {
	app := &goBlog{
		cfg: createDefaultTestConfig(t),
	}
	require.NoError(t, app.initConfig(false))
	require.NoError(t, app.initTemplateStrings())
	blog, _ := app.getBlog(nil)

	h := http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		app.serveEditorWebsocket(rw, r.WithContext(context.WithValue(r.Context(), blogKey, "default")))
	})

	c1 := dialWS(t, h, "sync=1&draft=1")
	readInitialSync(t, c1, "")
	c2 := dialWS(t, h, "sync=1&draft=1")
	readInitialSync(t, c2, "")

	require.NoError(t, c1.WriteMessage(websocket.BinaryMessage, []byte("7\n1\n0\nBinary saved")))
	mt, msg, err := c1.ReadMessage()
	require.NoError(t, err)
	require.Equal(t, websocket.TextMessage, mt)
	assert.Equal(t, "saved:7", string(msg))

	mt, msg, err = c2.ReadMessage()
	require.NoError(t, err)
	require.Equal(t, websocket.TextMessage, mt)
	assert.Equal(t, "sync:Binary saved", string(msg))

	content, _, err := app.loadEditorDraftContentAndGeneration(context.Background(), blog, "1")
	require.NoError(t, err)
	assert.Equal(t, "Binary saved", string(content))

	require.NoError(t, c1.WriteMessage(websocket.BinaryMessage, []byte("8\n1\n0\nBinary saved")))
	mt, msg, err = c1.ReadMessage()
	require.NoError(t, err)
	require.Equal(t, websocket.TextMessage, mt)
	assert.Equal(t, "saved:8", string(msg))

	require.NoError(t, c1.WriteMessage(websocket.BinaryMessage, []byte("invalid")))
	mt, msg, err = c1.ReadMessage()
	require.NoError(t, err)
	require.Equal(t, websocket.TextMessage, mt)
	assert.Equal(t, "savefailed:", string(msg))

	// A save bound to another draft ID is rejected and resynchronizes the current draft.
	writeDraftSave(t, c1, "9", "2", "0", "Wrong draft")
	mt, msg, err = c1.ReadMessage()
	require.NoError(t, err)
	require.Equal(t, websocket.TextMessage, mt)
	assert.Equal(t, "savefailed:9", string(msg))
	mt, msg, err = c1.ReadMessage()
	require.NoError(t, err)
	require.Equal(t, websocket.TextMessage, mt)
	assert.Equal(t, "cleared:", string(msg))
	mt, msg, err = c1.ReadMessage()
	require.NoError(t, err)
	require.Equal(t, websocket.TextMessage, mt)
	assert.Equal(t, "draftgen:0", string(msg))
	mt, msg, err = c1.ReadMessage()
	require.NoError(t, err)
	require.Equal(t, websocket.TextMessage, mt)
	assert.Equal(t, "sync:Binary saved", string(msg))
	content, _, err = app.loadEditorDraftContentAndGeneration(context.Background(), blog, "1")
	require.NoError(t, err)
	assert.Equal(t, "Binary saved", string(content))
}

func Test_editorBinarySaveSendsPreview(t *testing.T) {
	app := &goBlog{
		cfg: createDefaultTestConfig(t),
	}
	require.NoError(t, app.initConfig(false))
	require.NoError(t, app.initTemplateStrings())

	h := http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		app.serveEditorWebsocket(rw, r.WithContext(context.WithValue(r.Context(), blogKey, "default")))
	})

	c1 := dialWS(t, h, "sync=1&preview=1&draft=1")
	readInitialSync(t, c1, "")
	c2 := dialWS(t, h, "sync=1&preview=1&draft=1")
	readInitialSync(t, c2, "")
	require.NoError(t, c1.SetReadDeadline(time.Now().Add(2*time.Second)))
	require.NoError(t, c2.SetReadDeadline(time.Now().Add(2*time.Second)))
	require.NoError(t, c1.WriteMessage(websocket.BinaryMessage, []byte("1\n1\n0\n---\ntitle: Preview Title\n---\nBody")))

	// Origin receives the acknowledgement before the preview.
	mt, msg, err := c1.ReadMessage()
	require.NoError(t, err)
	require.Equal(t, websocket.TextMessage, mt)
	assert.Equal(t, "saved:1", string(msg))
	mt, msg, err = c1.ReadMessage()
	require.NoError(t, err)
	require.Equal(t, websocket.TextMessage, mt)
	assert.Contains(t, string(msg), "preview:")
	assert.Contains(t, string(msg), "Preview Title")

	// Other tabs receive the synced content before the refreshed preview.
	mt, msg, err = c2.ReadMessage()
	require.NoError(t, err)
	require.Equal(t, websocket.TextMessage, mt)
	assert.Contains(t, string(msg), "sync:")
	mt, msg, err = c2.ReadMessage()
	require.NoError(t, err)
	require.Equal(t, websocket.TextMessage, mt)
	assert.Contains(t, string(msg), "preview:")
	assert.Contains(t, string(msg), "<p>Body")
}

func Test_editorInitialSyncSentBeforePreview(t *testing.T) {
	app := &goBlog{
		cfg: createDefaultTestConfig(t),
	}
	require.NoError(t, app.initConfig(false))
	require.NoError(t, app.initTemplateStrings())
	blog, bc := app.getBlog(nil)
	drafts := ensureEditorDraftForTest(t, app, context.Background(), blog, bc)
	err := app.setEditorDraftContent(context.Background(), blog, bc, drafts.Drafts[0].ID, []byte("---\ntitle: Initial\n---\nBody"), nil, nil)
	require.NoError(t, err)

	h := http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		app.serveEditorWebsocket(rw, r.WithContext(context.WithValue(r.Context(), blogKey, "default")))
	})

	c := dialWS(t, h, "sync=1&preview=1&draft=1")
	readInitialSync(t, c, "---\ntitle: Initial\n---\nBody")
	require.NoError(t, c.SetReadDeadline(time.Now().Add(2*time.Second)))
	mt, msg, err := c.ReadMessage()
	require.NoError(t, err)
	require.Equal(t, websocket.TextMessage, mt)
	assert.Contains(t, string(msg), "preview:")
	assert.Contains(t, string(msg), "Initial")
}

func Test_editorClearAfterPublishWebSocket(t *testing.T) {
	app := &goBlog{
		cfg: createDefaultTestConfig(t),
	}
	require.NoError(t, app.initConfig(false))
	require.NoError(t, app.initTemplateStrings())
	blog, bc := app.getBlog(nil)
	ctx := context.Background()
	drafts := ensureEditorDraftForTest(t, app, ctx, blog, bc)
	draftID := drafts.Drafts[0].ID
	err := app.setEditorDraftContent(ctx, blog, bc, draftID, []byte("Old"), nil, nil)
	require.NoError(t, err)

	h := http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		app.serveEditorWebsocket(rw, r.WithContext(context.WithValue(r.Context(), blogKey, "default")))
	})

	c := dialWS(t, h, "sync=1&draft=1")
	readInitialSync(t, c, "Old")
	require.NoError(t, c.SetReadDeadline(time.Now().Add(2*time.Second)))

	app.clearEditorDraftAfterPublish(blog, bc, draftID)

	mt, msg, err := c.ReadMessage()
	require.NoError(t, err)
	require.Equal(t, websocket.TextMessage, mt)
	assert.Equal(t, "cleared:", string(msg))
	mt, msg, err = c.ReadMessage()
	require.NoError(t, err)
	require.Equal(t, websocket.TextMessage, mt)
	assert.Equal(t, "draftgen:1", string(msg))
	mt, msg, err = c.ReadMessage()
	require.NoError(t, err)
	require.Equal(t, websocket.TextMessage, mt)
	assert.Equal(t, "sync:", string(msg))

	// A save using the pre-clear generation is rejected with the current generation; a save with the new generation succeeds.
	require.NoError(t, c.WriteMessage(websocket.BinaryMessage, []byte("1\n1\n0\nStale")))
	mt, msg, err = c.ReadMessage()
	require.NoError(t, err)
	require.Equal(t, websocket.TextMessage, mt)
	assert.Equal(t, "savefailed:1", string(msg))
	mt, msg, err = c.ReadMessage()
	require.NoError(t, err)
	require.Equal(t, websocket.TextMessage, mt)
	assert.Equal(t, "cleared:", string(msg))
	mt, msg, err = c.ReadMessage()
	require.NoError(t, err)
	require.Equal(t, websocket.TextMessage, mt)
	assert.Equal(t, "draftgen:1", string(msg))
	mt, msg, err = c.ReadMessage()
	require.NoError(t, err)
	require.Equal(t, websocket.TextMessage, mt)
	assert.Equal(t, "sync:", string(msg))

	require.NoError(t, c.WriteMessage(websocket.BinaryMessage, []byte("2\n1\n1\nFresh")))
	mt, msg, err = c.ReadMessage()
	require.NoError(t, err)
	require.Equal(t, websocket.TextMessage, mt)
	assert.Equal(t, "saved:2", string(msg))
	content, _, err := app.loadEditorDraftContentAndGeneration(ctx, blog, draftID)
	require.NoError(t, err)
	assert.Equal(t, "Fresh", string(content))
}

func Test_editorSyncDraftListUpdates(t *testing.T) {
	app := &goBlog{
		cfg: createDefaultTestConfig(t),
	}
	require.NoError(t, app.initConfig(false))
	require.NoError(t, app.initTemplateStrings())
	blog, _ := app.getBlog(nil)

	h := http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		app.serveEditorWebsocket(rw, r.WithContext(context.WithValue(r.Context(), blogKey, "default")))
	})

	c1 := dialWS(t, h, "sync=1&draft=1")
	var mt int
	var msg []byte
	var err error
	for !strings.HasPrefix(string(msg), "drafts:") {
		mt, msg, err = c1.ReadMessage()
		require.NoError(t, err)
		require.Equal(t, websocket.TextMessage, mt)
	}
	var entries []editorDraftListEntry
	require.NoError(t, json.Unmarshal(msg[len("drafts:"):], &entries))
	require.Equal(t, []editorDraftListEntry{{ID: "1", Label: "Draft 1"}}, entries)
	readInitialSync(t, c1, "")

	// Create a draft and verify other connections receive the updated list
	newReq := httptest.NewRequest(http.MethodPost, "/editor", nil)
	newReq.Form = url.Values{"editoraction": {"newdraft"}}
	newRec := httptest.NewRecorder()
	app.serveEditorPost(newRec, newReq.WithContext(context.WithValue(newReq.Context(), blogKey, blog)))
	require.Equal(t, http.StatusFound, newRec.Code)
	mt, msg, err = c1.ReadMessage()
	require.NoError(t, err)
	require.Equal(t, websocket.TextMessage, mt)
	require.True(t, strings.HasPrefix(string(msg), "drafts:"))
	entries = nil
	require.NoError(t, json.Unmarshal(msg[len("drafts:"):], &entries))
	require.Equal(t, []editorDraftListEntry{
		{ID: "1", Label: "Draft 1"},
		{ID: "2", Label: "Draft 2"},
	}, entries)

	// Delete the new draft and verify other connections receive the updated list
	deleteReq := httptest.NewRequest(http.MethodPost, "/editor", nil)
	deleteReq.Form = url.Values{"editoraction": {"deletedraft"}, "draft": {"2"}}
	deleteRec := httptest.NewRecorder()
	app.serveEditorPost(deleteRec, deleteReq.WithContext(context.WithValue(deleteReq.Context(), blogKey, blog)))
	require.Equal(t, http.StatusFound, deleteRec.Code)
	mt, msg, err = c1.ReadMessage()
	require.NoError(t, err)
	require.Equal(t, websocket.TextMessage, mt)
	require.True(t, strings.HasPrefix(string(msg), "drafts:"))
	entries = nil
	require.NoError(t, json.Unmarshal(msg[len("drafts:"):], &entries))
	require.Equal(t, []editorDraftListEntry{{ID: "1", Label: "Draft 1"}}, entries)
}

func Test_editorSyncDraftDeleteClosesConnection(t *testing.T) {
	app := &goBlog{
		cfg: createDefaultTestConfig(t),
	}
	require.NoError(t, app.initConfig(false))
	require.NoError(t, app.initTemplateStrings())
	blog, bc := app.getBlog(nil)
	ensureEditorDraftForTest(t, app, context.Background(), blog, bc)
	draft2, err := app.createEditorDraft(context.Background(), blog, bc, nil)
	require.NoError(t, err)
	require.Equal(t, "2", draft2)

	h := http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		app.serveEditorWebsocket(rw, r.WithContext(context.WithValue(r.Context(), blogKey, "default")))
	})

	c1 := dialWS(t, h, "sync=1&draft=1")
	readInitialSync(t, c1, "")
	c2 := dialWS(t, h, "sync=1&draft=2")
	readInitialSync(t, c2, "")
	require.Eventually(t, func() bool {
		count := 0
		bc.esws.Range(func(_, _ any) bool {
			count++
			return true
		})
		return count == 2
	}, time.Second, 10*time.Millisecond)

	nextID, err := app.deleteEditorDraft(context.Background(), blog, bc, draft2, nil)
	require.NoError(t, err)
	assert.Equal(t, "1", nextID)

	require.NoError(t, c2.SetReadDeadline(time.Now().Add(time.Second)))
	_, _, err = c2.ReadMessage()
	require.Error(t, err)

	// Reconnecting to the deleted draft falls back to the empty first draft and resets the editor content
	c2Reconnect := dialWS(t, h, "sync=1&draft=2")
	require.NoError(t, c2Reconnect.SetReadDeadline(time.Now().Add(time.Second)))
	mt, msg, err := c2Reconnect.ReadMessage()
	require.NoError(t, err)
	require.Equal(t, websocket.TextMessage, mt)
	assert.Equal(t, "draft:1", string(msg))
	readInitialSync(t, c2Reconnect, "")

	writeDraftSave(t, c1, "1", "1", "0", "Draft one still works")
}
