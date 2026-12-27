package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func createMicropubScopeTestEnv(t *testing.T) *goBlog {
	t.Helper()
	app := createMicropubTestEnv(t)
	require.NoError(t, app.createPost(&post{
		Path:       "/private/post",
		Content:    "SECRET PRIVATE CONTENT",
		Status:     statusDraft,
		Visibility: visibilityPrivate,
	}))
	require.NoError(t, app.createPost(&post{
		Path:       "/unlisted/post",
		Content:    "SECRET UNLISTED CONTENT",
		Status:     statusPublished,
		Visibility: visibilityUnlisted,
	}))
	require.NoError(t, app.createPost(&post{
		Path:       "/public/post",
		Content:    "Public content",
		Status:     statusPublished,
		Visibility: visibilityPublic,
	}))
	return app
}

func addMicropubTestToken(t *testing.T, app *goBlog, token, scope string) {
	t.Helper()
	_, err := app.db.Exec(
		"insert into indieauthtoken (time, token, client, scope) values (?, ?, ?, ?)",
		time.Now().UTC().Unix(), token, "https://client.example.com/", scope,
	)
	require.NoError(t, err)
}

func micropubTestRequest(app *goBlog, token, query string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, "http://localhost:8080/micropub?q="+query, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	app.checkOAuth(app.getMicropubImplementation().getHandler()).ServeHTTP(rec, req)
	rec.Flush()
	return rec
}

func Test_micropubSourceRequiresReadScope(t *testing.T) {
	app := createMicropubScopeTestEnv(t)
	addMicropubTestToken(t, app, "media-token", "media")
	addMicropubTestToken(t, app, "create-token", "create")
	addMicropubTestToken(t, app, "write-token", "write")
	addMicropubTestToken(t, app, "read-token", "read")

	t.Run("Anonymous", func(t *testing.T) {
		rec := micropubTestRequest(app, "", "source&url=http://localhost:8080/private/post")
		assert.Equal(t, http.StatusUnauthorized, rec.Code)
		assert.NotContains(t, rec.Body.String(), "SECRET")
	})

	for _, scope := range []string{"media-token", "create-token", "write-token"} {
		t.Run("Single source denied for "+scope, func(t *testing.T) {
			rec := micropubTestRequest(app, scope, "source&url=http://localhost:8080/private/post")
			assert.Equal(t, http.StatusForbidden, rec.Code)
			assert.Contains(t, rec.Header().Get(contentType), "application/json")
			assert.Contains(t, rec.Body.String(), "insufficient_scope")
			assert.NotContains(t, rec.Body.String(), "SECRET")
		})

		t.Run("Post list denied for "+scope, func(t *testing.T) {
			rec := micropubTestRequest(app, scope, "source&limit=-1&offset=0")
			assert.Equal(t, http.StatusForbidden, rec.Code)
			assert.Contains(t, rec.Body.String(), "insufficient_scope")
			assert.NotContains(t, rec.Body.String(), "SECRET")
		})
	}

	t.Run("Single source allowed for read scope", func(t *testing.T) {
		rec := micropubTestRequest(app, "read-token", "source&url=http://localhost:8080/private/post")
		assert.Equal(t, http.StatusOK, rec.Code)
		assert.Contains(t, rec.Body.String(), "SECRET PRIVATE CONTENT")
	})

	t.Run("Post list allowed for read scope", func(t *testing.T) {
		rec := micropubTestRequest(app, "read-token", "source&limit=-1&offset=0")
		assert.Equal(t, http.StatusOK, rec.Code)
		assert.Contains(t, rec.Body.String(), "SECRET PRIVATE CONTENT")
	})

	t.Run("Config query still allowed for media scope", func(t *testing.T) {
		rec := micropubTestRequest(app, "media-token", "config")
		assert.Equal(t, http.StatusOK, rec.Code)
	})

	t.Run("Create still denied for media scope", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "http://localhost:8080/micropub", strings.NewReader("h=entry&content=Test"))
		req.Header.Set("Authorization", "Bearer media-token")
		req.Header.Set(contentType, "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		app.checkOAuth(app.getMicropubImplementation().getHandler()).ServeHTTP(rec, req)
		assert.Equal(t, http.StatusForbidden, rec.Code)
	})
}

func Test_micropubHasScope(t *testing.T) {
	testCases := []struct {
		name   string
		scopes string
		noCtx  bool
		scope  string
		want   bool
	}{
		{name: "Exact match", scopes: "media", scope: "media", want: true},
		{name: "Multiple scopes", scopes: "create update media", scope: "media", want: true},
		{name: "Missing scope", scopes: "media", scope: "read", want: false},
		{name: "Substring is not a match", scopes: "mediacreate", scope: "media", want: false},
		{name: "Substring inside other scope", scopes: "thread", scope: "read", want: false},
		{name: "Granular scope does not grant root", scopes: "read:accounts", scope: "read", want: false},
		{name: "Root scope grants granular permission", scopes: "read", scope: "read:accounts", want: true},
		{name: "No scope in context", noCtx: true, scope: "media", want: false},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			if !tc.noCtx {
				req = req.WithContext(context.WithValue(req.Context(), oauthScope, tc.scopes))
			}
			app := &goBlog{}
			assert.Equal(t, tc.want, app.getMicropubImplementation().HasScope(req, tc.scope))
		})
	}
}
