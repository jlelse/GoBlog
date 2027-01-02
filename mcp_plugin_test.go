package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type mcpTestResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *struct {
		Code    int             `json:"code"`
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data"`
	} `json:"error"`
}

func newMCPTestApp(t *testing.T) (*goBlog, string) {
	t.Helper()
	cfg := createDefaultTestConfig(t)
	cfg.Server.PublicAddress = "https://blog.example.com"
	app := &goBlog{cfg: cfg}
	app.cfg.Plugins = []*configPlugin{{
		Path:   "embedded:mcp",
		Import: "mcp",
		Config: map[string]any{
			"path": "/custom-mcp",
		},
	}}
	require.NoError(t, app.initConfig(false))
	_, token, err := app.createAppPassword("MCP test")
	require.NoError(t, err)
	require.NoError(t, app.initPlugins())
	app.reloadRouter()
	return app, token
}

func mcpPost(t *testing.T, app *goBlog, token string, body any, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	data, err := json.Marshal(body)
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, "/custom-mcp", bytes.NewReader(data))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	rr := httptest.NewRecorder()
	app.getAppRouter().ServeHTTP(rr, req)
	return rr
}

func decodeMCPResponse(t *testing.T, rr *httptest.ResponseRecorder) mcpTestResponse {
	t.Helper()
	var resp mcpTestResponse
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &resp))
	return resp
}

func mcpRequest(id any, method string, params any) map[string]any {
	req := map[string]any{
		"jsonrpc": "2.0",
		"method":  method,
	}
	if id != nil {
		req["id"] = id
	}
	if params != nil {
		req["params"] = params
	}
	return req
}

func TestEmbeddedPluginMCP(t *testing.T) {
	app, token := newMCPTestApp(t)
	protocolHeader := map[string]string{"MCP-Protocol-Version": "2025-11-25"}

	t.Run("OriginValidation", func(t *testing.T) {
		for _, origin := range []string{"https://evil.example.com", "https://blog.example.com"} {
			rr := mcpPost(t, app, token, mcpRequest(1, "ping", nil), map[string]string{"Origin": origin})
			assert.Equal(t, http.StatusForbidden, rr.Code, origin)
			assert.Empty(t, rr.Header().Get("Access-Control-Allow-Origin"))
			resp := decodeMCPResponse(t, rr)
			require.NotNil(t, resp.Error)
		}

		req := httptest.NewRequest(http.MethodOptions, "/custom-mcp", nil)
		rr := httptest.NewRecorder()
		app.getAppRouter().ServeHTTP(rr, req)
		assert.Equal(t, http.StatusNoContent, rr.Code)
	})

	t.Run("Authentication", func(t *testing.T) {
		rr := mcpPost(t, app, "", mcpRequest(1, "ping", nil), protocolHeader)
		assert.Equal(t, http.StatusUnauthorized, rr.Code)
		assert.Contains(t, rr.Header().Get("WWW-Authenticate"), "Bearer")

		rr = mcpPost(t, app, "", mcpRequest(1, "ping", nil), map[string]string{
			"Authorization":        "bearer " + token,
			"MCP-Protocol-Version": "2025-11-25",
		})
		assert.Equal(t, http.StatusOK, rr.Code)
	})

	t.Run("ProtocolVersion", func(t *testing.T) {
		for requested, expected := range map[string]string{
			"2025-03-26": "2025-03-26",
			"2025-06-18": "2025-06-18",
			"2025-11-25": "2025-11-25",
			"1999-01-01": "2025-11-25",
		} {
			rr := mcpPost(t, app, token, mcpRequest(1, "initialize", map[string]any{
				"protocolVersion": requested,
				"capabilities":    map[string]any{},
				"clientInfo":      map[string]any{"name": "test", "version": "1"},
			}), nil)
			require.Equal(t, http.StatusOK, rr.Code, requested)
			resp := decodeMCPResponse(t, rr)
			var result struct {
				ProtocolVersion string `json:"protocolVersion"`
			}
			require.NoError(t, json.Unmarshal(resp.Result, &result))
			assert.Equal(t, expected, result.ProtocolVersion)
		}

		rr := mcpPost(t, app, token, mcpRequest(1, "ping", nil), map[string]string{"MCP-Protocol-Version": "1999-01-01"})
		assert.Equal(t, http.StatusBadRequest, rr.Code)
		resp := decodeMCPResponse(t, rr)
		require.NotNil(t, resp.Error)
		assert.Equal(t, -32602, resp.Error.Code)

		rr = mcpPost(t, app, token, mcpRequest(1, "ping", nil), nil)
		assert.Equal(t, http.StatusOK, rr.Code)
	})

	t.Run("JSONRPC", func(t *testing.T) {
		rr := mcpPost(t, app, token, mcpRequest(nil, "notifications/initialized", nil), protocolHeader)
		assert.Equal(t, http.StatusAccepted, rr.Code)
		assert.Empty(t, rr.Body.String())

		req := httptest.NewRequest(http.MethodPost, "/custom-mcp", bytes.NewReader([]byte(`{`)))
		req.Header.Set("Authorization", "Bearer "+token)
		rr = httptest.NewRecorder()
		app.getAppRouter().ServeHTTP(rr, req)
		assert.Equal(t, http.StatusBadRequest, rr.Code)
		resp := decodeMCPResponse(t, rr)
		require.NotNil(t, resp.Error)
		assert.Equal(t, -32700, resp.Error.Code)

		rr = mcpPost(t, app, token, map[string]any{
			"jsonrpc": "2.0",
			"id":      nil,
			"method":  "ping",
		}, protocolHeader)
		assert.Equal(t, http.StatusOK, rr.Code)
		assert.JSONEq(t, "null", string(decodeMCPResponse(t, rr).ID))
	})

	t.Run("ToolsList", func(t *testing.T) {
		rr := mcpPost(t, app, token, mcpRequest(1, "tools/list", nil), protocolHeader)
		require.Equal(t, http.StatusOK, rr.Code)
		resp := decodeMCPResponse(t, rr)
		var result struct {
			Tools []struct {
				Name        string         `json:"name"`
				Annotations map[string]any `json:"annotations"`
			} `json:"tools"`
		}
		require.NoError(t, json.Unmarshal(resp.Result, &result))
		require.Len(t, result.Tools, 12)
		for _, tool := range result.Tools {
			assert.Equal(t, true, tool.Annotations["readOnlyHint"], tool.Name)
			assert.Equal(t, false, tool.Annotations["openWorldHint"], tool.Name)
		}
	})

	t.Run("ToolsCall", func(t *testing.T) {
		require.NoError(t, app.db.insertWebmention(&mention{
			Source:  "https://source.example.com/post",
			Target:  "https://blog.example.com/post",
			URL:     "https://source.example.com/post",
			Created: time.Now().Unix(),
			Title:   "Mention title",
			Content: "Mention content",
			Author:  "Alice",
		}, webmentionStatusApproved))

		callTool := func(name string, arguments any) []map[string]any {
			rr := mcpPost(t, app, token, mcpRequest(1, "tools/call", map[string]any{
				"name":      name,
				"arguments": arguments,
			}), protocolHeader)
			require.Equal(t, http.StatusOK, rr.Code, name)
			resp := decodeMCPResponse(t, rr)
			require.Nil(t, resp.Error, name)
			var result struct {
				Content []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content"`
				IsError bool `json:"isError"`
			}
			require.NoError(t, json.Unmarshal(resp.Result, &result), name)
			require.False(t, result.IsError, name)
			require.NotEmpty(t, result.Content, name)
			var items []map[string]any
			require.NoError(t, json.Unmarshal([]byte(result.Content[0].Text), &items), name)
			return items
		}

		webmentions := callTool("list_webmentions", map[string]any{})
		require.NotEmpty(t, webmentions)
		assert.Equal(t, "Mention content", webmentions[0]["content"])

		countResult := func(name string, arguments any) int {
			rr := mcpPost(t, app, token, mcpRequest(1, "tools/call", map[string]any{
				"name":      name,
				"arguments": arguments,
			}), protocolHeader)
			require.Equal(t, http.StatusOK, rr.Code, name)
			resp := decodeMCPResponse(t, rr)
			require.Nil(t, resp.Error, name)
			var result struct {
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
			}
			require.NoError(t, json.Unmarshal(resp.Result, &result), name)
			require.NotEmpty(t, result.Content, name)
			var count map[string]int
			require.NoError(t, json.Unmarshal([]byte(result.Content[0].Text), &count), name)
			return count["count"]
		}
		assert.Equal(t, 1, countResult("count_webmentions", map[string]any{}))
		assert.Equal(t, 0, countResult("count_webmentions", map[string]any{"status": "verified"}))
		assert.Equal(t, 0, countResult("count_comments", map[string]any{}))

		rr := mcpPost(t, app, token, mcpRequest(1, "tools/call", map[string]any{
			"name":      "get_blog_stats",
			"arguments": map[string]any{"blog": app.cfg.DefaultBlog},
		}), protocolHeader)
		require.Equal(t, http.StatusOK, rr.Code)
		resp := decodeMCPResponse(t, rr)
		var result struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		}
		require.NoError(t, json.Unmarshal(resp.Result, &result))
		require.NotEmpty(t, result.Content)
		var stats map[string]any
		require.NoError(t, json.Unmarshal([]byte(result.Content[0].Text), &stats))
		assert.Contains(t, stats, "total")
		assert.Contains(t, stats, "noDate")
		assert.Contains(t, stats, "years")
		assert.Contains(t, stats, "months")
		assert.NotContains(t, stats, "Total")
		total, ok := stats["total"].(map[string]any)
		require.True(t, ok)
		assert.Contains(t, total, "wordsPerPost")
		assert.NotContains(t, total, "WordsPerPost")
	})

	t.Run("Methods", func(t *testing.T) {
		for _, method := range []string{http.MethodGet, http.MethodDelete} {
			req := httptest.NewRequest(method, "/custom-mcp", nil)
			rr := httptest.NewRecorder()
			app.getAppRouter().ServeHTTP(rr, req)
			assert.Equal(t, http.StatusMethodNotAllowed, rr.Code, method)
			assert.Contains(t, rr.Header().Get("Allow"), "POST", method)
		}
	})
}
