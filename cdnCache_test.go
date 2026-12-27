package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.goblog.app/app/pkgs/contenttype"
)

func Test_cdnCacheableType(t *testing.T) {
	for _, tc := range []struct {
		name        string
		contentType string
		want        string
	}{
		{name: "html", contentType: contenttype.HTML, want: cdnCacheableHTML},
		{name: "html with charset", contentType: contenttype.HTMLUTF8, want: cdnCacheableHTML},
		{name: "rss", contentType: contenttype.RSS, want: cdnCacheableFeed},
		{name: "atom", contentType: contenttype.ATOM, want: cdnCacheableFeed},
		{name: "json feed", contentType: contenttype.JSONFeed, want: cdnCacheableFeed},
		{name: "json", contentType: contenttype.JSON, want: cdnCacheableJSON},
		{name: "jrd json", contentType: "application/jrd+json" + contenttype.CharsetUtf8Suffix, want: cdnCacheableJSON},
		{name: "xml", contentType: contenttype.XMLUTF8, want: cdnCacheableXML},
		{name: "application xml", contentType: "application/xml", want: cdnCacheableXML},
		{name: "opensearch", contentType: "application/opensearchdescription+xml" + contenttype.CharsetUtf8Suffix, want: cdnCacheableXML},
		{name: "xrd", contentType: "application/xrd+xml" + contenttype.CharsetUtf8Suffix, want: cdnCacheableXML},
		{name: "text", contentType: contenttype.TextUTF8, want: cdnCacheableText},
		{name: "css", contentType: contenttype.CSSUTF8, want: cdnCacheableAsset},
		{name: "js", contentType: contenttype.JSUTF8, want: cdnCacheableAsset},
		{name: "legacy javascript", contentType: "application/javascript" + contenttype.CharsetUtf8Suffix, want: cdnCacheableAsset},
		{name: "image", contentType: contenttype.PNG, want: cdnCacheableImage},
		{name: "activity streams", contentType: contenttype.AS, want: ""},
		{name: "octet stream", contentType: "application/octet-stream", want: ""},
		{name: "empty", contentType: "", want: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, cdnCacheableType(tc.contentType))
		})
	}
}

func Test_addCDNCacheableFileHeader(t *testing.T) {
	for _, tc := range []struct {
		name     string
		fileName string
		want     string
	}{
		{name: "css", fileName: "styles.css", want: cdnCacheableAsset},
		{name: "js", fileName: "app.js", want: cdnCacheableAsset},
		{name: "text", fileName: "robots.txt", want: cdnCacheableText},
		{name: "image", fileName: "photo.jpg", want: cdnCacheableImage},
		{name: "xml", fileName: "sitemap.xml", want: cdnCacheableXML},
		{name: "unknown", fileName: "file.bin", want: cdnCacheableAsset},
	} {
		t.Run(tc.name, func(t *testing.T) {
			header := make(http.Header)
			addCDNCacheableFileHeader(header, tc.fileName)
			assert.Equal(t, tc.want, header.Get(cdnCacheableHeader))
		})
	}
}

func TestPublicRoutesCDNCache(t *testing.T) {
	app := &goBlog{cfg: createDefaultTestConfig(t)}
	app.cfg.Blogs = map[string]*configBlog{
		"en": {
			Lang: "en",
			Sections: map[string]*configSection{
				"posts": {},
			},
			BlogStats: &configBlogStats{Enabled: true},
			Comments:  &configComments{Enabled: true},
			Map:       &configGeoMap{Enabled: true},
			Contact:   &configContact{Enabled: true},
			Search:    &configSearch{Enabled: true},
		},
	}
	app.cfg.DefaultBlog = "en"
	require.NoError(t, app.initConfig(false))
	require.NoError(t, app.initTemplateAssets())
	require.NoError(t, app.initTemplateStrings())
	handler := app.buildRouter()

	require.NoError(t, app.createPost(&post{
		Path: "/hello", Section: "posts", Status: statusPublished, Visibility: visibilityPublic,
		Published: "2020-10-15T10:00:00Z", Content: "Test post",
	}))
	_, err := app.db.Exec(
		"insert into comments (target, comment, name, website, original) values (?, ?, ?, ?, ?)",
		"/hello", "Test comment", "Test", "", "",
	)
	require.NoError(t, err)

	request := func(path string, headers map[string]string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		for name, value := range headers {
			req.Header.Set(name, value)
		}
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		return res
	}

	compiledAssetPath := app.assetFileName("css/styles.css")
	require.NotEmpty(t, compiledAssetPath)
	compiledJSAssetPath := app.assetFileName("js/share.js")
	require.NotEmpty(t, compiledJSAssetPath)

	for _, tc := range []struct {
		name, path, marker string
	}{
		{name: "statistics", path: "/statistics", marker: cdnCacheableHTML},
		{name: "comment", path: "/comment/1", marker: cdnCacheableHTML},
		{name: "map", path: "/map", marker: cdnCacheableHTML},
		{name: "map tracks", path: "/map/tracks.json", marker: cdnCacheableJSON},
		{name: "map locations", path: "/map/locations.json", marker: cdnCacheableJSON},
		{name: "contact", path: "/contact", marker: cdnCacheableHTML},
		{name: "sitemap", path: "/sitemap.xml", marker: cdnCacheableXML},
		{name: "blog sitemap", path: "/sitemap-blog-features.xml", marker: cdnCacheableXML},
		{name: "llms.txt", path: "/llms.txt", marker: cdnCacheableText},
		{name: "robots.txt", path: "/robots.txt", marker: cdnCacheableText},
		{name: "opensearch", path: "/search/opensearch.xml", marker: cdnCacheableXML},
		{name: "profile image", path: "/profile.png", marker: cdnCacheableImage},
		{name: "compiled css asset", path: compiledAssetPath, marker: cdnCacheableAsset},
		{name: "compiled js asset", path: compiledJSAssetPath, marker: cdnCacheableAsset},
		{name: "leaflet asset", path: "/-/leaflet/leaflet.js", marker: cdnCacheableAsset},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := request(tc.path, nil)
			require.Equal(t, http.StatusOK, res.Code)
			assert.Equal(t, tc.marker, res.Header().Get(cdnCacheableHeader))
		})
	}

	for _, tc := range []struct {
		name    string
		path    string
		headers map[string]string
	}{
		{name: "cache bypass", path: "/statistics?cache=0"},
		{name: "cookie", path: "/statistics", headers: map[string]string{"Cookie": "c=probe"}},
		{name: "authorization", path: "/statistics", headers: map[string]string{"Authorization": "Bearer probe"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Empty(t, request(tc.path, tc.headers).Header().Values(cdnCacheableHeader))
		})
	}

	jsContentType := request(compiledJSAssetPath, nil).Header().Get(contentType)
	assert.Equal(t, contenttype.JSUTF8, jsContentType)
	assert.Equal(t, contenttype.JSUTF8, request("/-/leaflet/leaflet.js", nil).Header().Get(contentType))

	// Assets compiled after the router was built are served directly by the
	// fallback asset handler with the same immutable headers.
	require.NoError(t, app.compileAsset("late.js", strings.NewReader("console.log('late')")))
	lateAsset := request(app.assetFileName("late.js"), nil)
	require.Equal(t, http.StatusOK, lateAsset.Code)
	assert.Equal(t, cdnCacheableAsset, lateAsset.Header().Get(cdnCacheableHeader))
	assert.Equal(t, "public,max-age=31536000,immutable", lateAsset.Header().Get(cacheControl))
	lateETag := lateAsset.Header().Get("ETag")
	require.NotEmpty(t, lateETag)

	lateNotModified := request(app.assetFileName("late.js"), map[string]string{"If-None-Match": lateETag})
	assert.Equal(t, http.StatusNotModified, lateNotModified.Code)

	lateAgain := request(app.assetFileName("late.js"), nil)
	assert.Equal(t, http.StatusOK, lateAgain.Code)
	assert.Equal(t, lateAsset.Body.String(), lateAgain.Body.String())
}
