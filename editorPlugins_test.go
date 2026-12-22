package main

import (
	"context"
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/PuerkitoBio/goquery"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.goblog.app/app/pkgs/plugintypes"
)

func readEditorPluginResult(t *testing.T, c *websocket.Conn) editorPluginResultMessage {
	t.Helper()
	for {
		mt, message, err := c.ReadMessage()
		require.NoError(t, err)
		require.Equal(t, websocket.TextMessage, mt)
		if !strings.HasPrefix(string(message), editorPluginResultMessagePrefix) {
			continue
		}
		var result editorPluginResultMessage
		require.NoError(t, json.Unmarshal(message[len(editorPluginResultMessagePrefix):], &result))
		return result
	}
}

func sendEditorPluginAction(t *testing.T, c *websocket.Conn, request editorPluginActionMessage) editorPluginResultMessage {
	t.Helper()
	payload, err := json.Marshal(request)
	require.NoError(t, err)
	require.NoError(t, c.WriteMessage(websocket.BinaryMessage, []byte(editorPluginMessagePrefix+string(payload))))
	result := readEditorPluginResult(t, c)
	assert.Equal(t, request.ID, result.ID)
	return result
}

func consumeEditorTrigger(t *testing.T, c *websocket.Conn) {
	t.Helper()
	mt, message, err := c.ReadMessage()
	require.NoError(t, err)
	require.Equal(t, websocket.TextMessage, mt)
	require.Equal(t, "triggerpreview", string(message))
}

func TestEditorContentHash(t *testing.T) {
	assert.Equal(t, "cbf29ce484222325", editorContentHash(nil))
	assert.Equal(t, "62459d1b48d61df0", editorContentHash([]byte("Hello 😀 World")))
}

func TestEditorPluginAction(t *testing.T) {
	root := t.TempDir()
	writeTestPlugin(t, root, "editorplugin", `package editorplugin

import (
	"context"
	"errors"

	"go.goblog.app/app/pkgs/plugintypes"
)

type plugin struct{}

func GetPlugin() plugintypes.Editor { return plugin{} }

func (plugin) HandleEditorAction(_ context.Context, action plugintypes.EditorAction) (plugintypes.EditorResult, bool, error) {
	if action.Action == "test.data" {
		return plugintypes.EditorResult{Data: "payload"}, true, nil
	}
	if action.Action == "test.echo" {
		return plugintypes.EditorResult{Data: action.Content}, true, nil
	}
	if action.Action != "test.replace" {
		return plugintypes.EditorResult{}, false, nil
	}
	if action.Blog != "default" {
		return plugintypes.EditorResult{}, true, errors.New("wrong blog")
	}
	content := action.Content[:action.Start] + action.Data + action.Content[action.End:]
	return plugintypes.EditorResult{Content: &content, Cursor: action.Start + len(action.Data)}, true, nil
}
`)

	app := &goBlog{cfg: createDefaultTestConfig(t)}
	app.cfg.Plugins = []*configPlugin{{Path: root, Import: "editorplugin"}}
	require.NoError(t, app.initConfig(false))
	require.NoError(t, app.initPlugins())
	require.NoError(t, app.initTemplateStrings())

	h := http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		app.serveEditorWebsocket(rw, r.WithContext(context.WithValue(r.Context(), blogKey, "default")))
	})
	c := dialWS(t, h, "preview=1")
	consumeEditorTrigger(t, c)

	const content = "Hello 😀 World"
	require.NoError(t, c.WriteMessage(websocket.TextMessage, []byte(content)))
	contentHash := editorContentHash([]byte(content))

	result := sendEditorPluginAction(t, c, editorPluginActionMessage{
		ID: "1", Action: "test.replace", Start: 9, End: 14, Data: "Go🙂", ContentHash: contentHash,
	})
	assert.Empty(t, result.Error)
	require.NotNil(t, result.Content)
	assert.Equal(t, "Hello 😀 Go🙂", *result.Content)
	assert.Equal(t, 13, result.Cursor)

	result = sendEditorPluginAction(t, c, editorPluginActionMessage{
		ID: "2", Action: "test.replace", Start: 0, End: 14, ContentHash: contentHash,
	})
	assert.Empty(t, result.Error)
	require.NotNil(t, result.Content, result.Error)
	assert.Empty(t, *result.Content)
	assert.Zero(t, result.Cursor)

	result = sendEditorPluginAction(t, c, editorPluginActionMessage{
		ID: "3", Action: "test.data", ContentHash: contentHash,
	})
	assert.Empty(t, result.Error)
	assert.Nil(t, result.Content)
	assert.Equal(t, "payload", result.Data)

	result = sendEditorPluginAction(t, c, editorPluginActionMessage{
		ID: "4", Action: "test.unknown", ContentHash: contentHash,
	})
	assert.NotEmpty(t, result.Error)

	result = sendEditorPluginAction(t, c, editorPluginActionMessage{
		ID: "5", Action: "test.replace", ContentHash: editorContentHash([]byte("different")),
	})
	assert.NotEmpty(t, result.Error)

	const prefixedContent = "plugin: editor content"
	require.NoError(t, c.WriteMessage(websocket.TextMessage, []byte(prefixedContent)))
	prefixedHash := editorContentHash([]byte(prefixedContent))
	result = sendEditorPluginAction(t, c, editorPluginActionMessage{
		ID: "6", Action: "test.echo", ContentHash: prefixedHash,
	})
	assert.Empty(t, result.Error)
	assert.Equal(t, prefixedContent, result.Data)
}

func TestEmbeddedLanguageToolPlugin(t *testing.T) {
	app := &goBlog{cfg: createDefaultTestConfig(t)}
	app.cfg.Plugins = []*configPlugin{{Path: "embedded:languagetool", Import: "languagetool"}}
	require.NoError(t, app.initConfig(false))
	require.NoError(t, app.initPlugins())
	require.NoError(t, app.initTemplateAssets())

	require.Len(t, app.getPlugins(pluginEditorType), 1)
	require.NotEmpty(t, app.AssetHash("languagetool.js"))
	js := app.namedAsset("languagetool.js")
	require.NotNil(t, js)
	assert.Contains(t, string(js.body), "goBlogEditor.applyAction")
	assert.Contains(t, string(js.body), "languagetool.check")
	assert.Contains(t, string(js.body), "languagetool.replace")
	assert.NotContains(t, string(js.body), "execCommand")
	assert.NotContains(t, string(js.body), "fetch(")
	assert.NotContains(t, string(js.body), "/x/languagetool")
}

func TestLanguageToolBackendActions(t *testing.T) {
	formCh := make(chan url.Values, 1)
	ltServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		formCh <- r.Form
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"matches":[{"message":"Test issue","offset":6,"length":5,"replacements":[{"value":"Earth"}]}]}`))
	}))
	t.Cleanup(ltServer.Close)

	app := &goBlog{cfg: createDefaultTestConfig(t)}
	app.cfg.Plugins = []*configPlugin{{
		Path: "embedded:languagetool", Import: "languagetool",
		Config: map[string]any{
			"endpoint": ltServer.URL,
			"language": "en-US",
			"level":    "picky",
			"apikey":   "secret",
		},
	}}
	require.NoError(t, app.initConfig(false))
	require.NoError(t, app.initPlugins())
	require.NoError(t, app.initTemplateStrings())

	h := http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		app.serveEditorWebsocket(rw, r.WithContext(context.WithValue(r.Context(), blogKey, "default")))
	})
	c := dialWS(t, h, "preview=1")
	consumeEditorTrigger(t, c)

	content := "---\ntitle: 😀\n---\nHello World"
	require.NoError(t, c.WriteMessage(websocket.TextMessage, []byte(content)))
	contentHash := editorContentHash([]byte(content))
	result := sendEditorPluginAction(t, c, editorPluginActionMessage{
		ID: "check", Action: "languagetool.check", ContentHash: contentHash,
	})
	require.Empty(t, result.Error)
	assert.Nil(t, result.Content)

	var checkData struct {
		Matches []struct {
			Message      string `json:"message"`
			Offset       int    `json:"offset"`
			Length       int    `json:"length"`
			Replacements []struct {
				Value string `json:"value"`
			} `json:"replacements"`
		} `json:"matches"`
	}
	require.NoError(t, json.Unmarshal([]byte(result.Data), &checkData))
	require.Len(t, checkData.Matches, 1)
	prefixLength := jsLen(content[:strings.Index(content, "Hello")])
	assert.Equal(t, prefixLength+6, checkData.Matches[0].Offset)
	assert.Equal(t, 5, checkData.Matches[0].Length)
	require.Len(t, checkData.Matches[0].Replacements, 1)
	assert.Equal(t, "Earth", checkData.Matches[0].Replacements[0].Value)

	form := <-formCh
	assert.Equal(t, "Hello World", form.Get("text"))
	assert.Equal(t, "en-US", form.Get("language"))
	assert.Equal(t, "picky", form.Get("level"))
	assert.Equal(t, "secret", form.Get("apiKey"))

	result = sendEditorPluginAction(t, c, editorPluginActionMessage{
		ID: "replace", Action: "languagetool.replace",
		Start: checkData.Matches[0].Offset, End: checkData.Matches[0].Offset + checkData.Matches[0].Length,
		Data: "Earth", ContentHash: contentHash,
	})
	require.Empty(t, result.Error)
	require.NotNil(t, result.Content)
	assert.Equal(t, strings.Replace(content, "World", "Earth", 1), *result.Content)
	assert.Equal(t, checkData.Matches[0].Offset+len("Earth"), result.Cursor)
}

func TestLanguageToolErrorResponses(t *testing.T) {
	tests := []struct {
		name    string
		status  int
		body    string
		wantErr string
	}{
		{name: "api error message", status: http.StatusBadRequest, body: `{"message":"bad input"}`, wantErr: "bad input"},
		{name: "status fallback", status: http.StatusInternalServerError, body: `not json`, wantErr: "LanguageTool returned 500 Internal Server Error"},
		{name: "invalid response", status: http.StatusOK, body: `not json`, wantErr: "invalid LanguageTool response"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			}))
			t.Cleanup(server.Close)

			app := &goBlog{cfg: createDefaultTestConfig(t)}
			app.cfg.Plugins = []*configPlugin{{
				Path: "embedded:languagetool", Import: "languagetool",
				Config: map[string]any{"endpoint": server.URL},
			}}
			require.NoError(t, app.initConfig(false))
			require.NoError(t, app.initPlugins())
			editorPlugins := app.getPlugins(pluginEditorType)
			require.Len(t, editorPlugins, 1)

			_, handled, err := editorPlugins[0].(plugintypes.Editor).HandleEditorAction(context.Background(), plugintypes.EditorAction{
				Action: "languagetool.check", Content: "Hello",
			})
			assert.True(t, handled)
			require.EqualError(t, err, tt.wantErr)
		})
	}
}

func TestEditorPluginResultUsesUndoableReplacement(t *testing.T) {
	source, err := os.ReadFile("templates/assets/js/editor.js")
	require.NoError(t, err)
	assert.Contains(t, string(source), "execUndoableReplace(element, result.content, result.cursor);")
	assert.NotContains(t, string(source), "element.value = result.content;")
}

func TestLanguageToolCSPAndUIFilter(t *testing.T) {
	app := &goBlog{cfg: createDefaultTestConfig(t)}
	app.cfg.Plugins = []*configPlugin{{Path: "embedded:languagetool", Import: "languagetool"}}
	require.NoError(t, app.initConfig(false))
	require.NoError(t, app.initPlugins())
	require.NoError(t, app.initTemplateAssets())
	require.NoError(t, app.initTemplateStrings())

	uiPlugins := app.getPlugins(pluginUI2Type)
	require.Len(t, uiPlugins, 1)
	filter, ok := uiPlugins[0].(plugintypes.UIFilter)
	require.True(t, ok)
	assert.True(t, filter.ShouldRender(&pluginRenderContext{loggedIn: true, editorPage: true, path: "/editor"}))
	assert.False(t, filter.ShouldRender(&pluginRenderContext{loggedIn: false, editorPage: true, path: "/editor"}))
	assert.False(t, filter.ShouldRender(&pluginRenderContext{loggedIn: true, path: "/posts/editor"}))
	assert.Empty(t, app.filterUIPlugins(pluginUI2Type, uiPlugins, &pluginRenderContext{loggedIn: true, path: "/posts/editor"}))

	app.reloadRouter()
	assetVersion := app.assetVersion.Load()
	var initialCSP string
	handler := app.securityHeaders(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		initialCSP = w.Header().Get(cspHeader)
		app.getRouter().ServeHTTP(w, r)
	}))
	req := httptest.NewRequest(http.MethodGet, "/editor", nil)
	setLoggedIn(req, true)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, assetVersion, app.assetVersion.Load(), "rendering must not compile assets after the CSP was computed")
	assert.Contains(t, initialCSP, "'"+app.AssetHash("languagetool.js")+"'")
	assert.Contains(t, initialCSP, "'"+app.AssetHash("languagetool.css")+"'")

	body := rec.Body.String()
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(body))
	require.NoError(t, err)
	script := doc.Find(`script[integrity="` + app.AssetHash("languagetool.js") + `"]`)
	require.Equal(t, 1, script.Length())
	scriptPath := script.AttrOr("src", "")
	require.Equal(t, app.AssetPath("languagetool.js"), scriptPath)
	editorIndex := strings.Index(body, app.AssetPath("js/editor.js"))
	languagetoolIndex := strings.Index(body, scriptPath)
	require.NotEqual(t, -1, editorIndex)
	require.NotEqual(t, -1, languagetoolIndex)
	assert.Less(t, editorIndex, languagetoolIndex)
	assert.Equal(t, 1, doc.Find(`link[href="`+app.AssetPath("languagetool.css")+`"]`).Length())

	for _, asset := range []struct {
		name string
		path string
	}{
		{name: "languagetool.js", path: scriptPath},
		{name: "languagetool.css", path: app.AssetPath("languagetool.css")},
	} {
		assetRec := httptest.NewRecorder()
		app.getRouter().ServeHTTP(assetRec, httptest.NewRequest(http.MethodGet, asset.path, nil))
		assert.Equal(t, http.StatusOK, assetRec.Code, asset.name)
		assert.Equal(t, string(app.namedAsset(asset.name).body), assetRec.Body.String(), asset.name)
	}
}
