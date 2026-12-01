package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestServeMediaFileETag(t *testing.T) {
	t.Chdir(t.TempDir())
	require.NoError(t, os.MkdirAll(mediaFilePath, 0o755))

	const filename = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef.txt"
	require.NoError(t, os.WriteFile(filepath.Join(mediaFilePath, filename), []byte("media content"), 0o644))

	app := &goBlog{}
	router := chi.NewRouter()
	router.Get("/m/{file}", app.serveMediaFile)

	request := func(headers map[string]string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/m/"+filename, nil)
		for name, value := range headers {
			req.Header.Set(name, value)
		}
		res := httptest.NewRecorder()
		router.ServeHTTP(res, req)
		return res
	}

	res := request(nil)
	require.Equal(t, http.StatusOK, res.Code)
	assert.Equal(t, `"`+filename+`"`, res.Header().Get("ETag"))
	assert.Equal(t, "public,max-age=31536000,immutable", res.Header().Get(cacheControl))
	assert.Equal(t, "media content", res.Body.String())

	notModified := request(map[string]string{"If-None-Match": res.Header().Get("ETag")})
	assert.Equal(t, http.StatusNotModified, notModified.Code)
	assert.Empty(t, notModified.Body.String())

	wrongETag := request(map[string]string{"If-None-Match": `"wrong"`})
	assert.Equal(t, http.StatusOK, wrongETag.Code)
	assert.Equal(t, "media content", wrongETag.Body.String())
}
