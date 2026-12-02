package main

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTemplateAssetETag(t *testing.T) {
	app := &goBlog{cfg: createDefaultTestConfig(t)}
	require.NoError(t, app.initTemplateAssets())

	path := app.assetFileName("js/share.js")
	require.NotEmpty(t, path)
	af, ok := app.assetFiles[strings.TrimPrefix(path, "/")]
	require.True(t, ok)

	request := func(headers map[string]string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		for name, value := range headers {
			req.Header.Set(name, value)
		}
		res := httptest.NewRecorder()
		app.serveAsset(res, req)
		return res
	}

	sum := sha256.Sum256(af.body)

	res := request(nil)
	require.Equal(t, http.StatusOK, res.Code)
	assert.Equal(t, `"`+hex.EncodeToString(sum[:])+`"`, res.Header().Get("ETag"))
	assert.Equal(t, "public,max-age=31536000,immutable", res.Header().Get(cacheControl))
	assert.Equal(t, af.body, res.Body.Bytes())

	notModified := request(map[string]string{"If-None-Match": res.Header().Get("ETag")})
	assert.Equal(t, http.StatusNotModified, notModified.Code)
	assert.Empty(t, notModified.Body.String())

	wrongETag := request(map[string]string{"If-None-Match": `"wrong"`})
	assert.Equal(t, http.StatusOK, wrongETag.Code)
	assert.Equal(t, af.body, wrongETag.Body.Bytes())
}
