package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.goblog.app/app/pkgs/socialimage"
)

func socialImageHash(data socialimage.Data) string {
	hash := socialImageHashBytes(data)
	return string(hash[:])
}

func socialImageHashBytes(data socialimage.Data) (hash [16]byte) {
	var input [2048]byte
	buf := input[:0]
	buf = appendSocialImageHashField(buf, socialimage.Version)
	buf = appendSocialImageHashField(buf, data.Title)
	buf = appendSocialImageHashField(buf, data.Header)
	buf = appendSocialImageHashField(buf, data.BlogTitle)
	buf = appendSocialImageHashField(buf, data.Domain)
	buf = appendSocialImageHashField(buf, data.BackgroundColor)
	buf = appendSocialImageHashField(buf, data.TextColor)
	buf = appendSocialImageHashField(buf, data.AccentColor)
	sum := sha256.Sum256(buf)
	hex.Encode(hash[:], sum[:8])
	return hash
}

func socialImagesTestApp(t *testing.T) *goBlog {
	t.Helper()
	cfg := createDefaultTestConfig(t)
	cfg.SocialImages = &configSocialImages{Enabled: true}
	app := &goBlog{cfg: cfg}
	require.NoError(t, app.initConfig(false))
	require.NoError(t, app.initTemplateStrings())
	app.d = app.buildRouter()
	return app
}

func (a *goBlog) testSocialImageURL(p *post) string {
	return a.socialImageURL(p, a.titleOrFallback(p), a.renderedBlogTitle(a.getBlogFromPost(p)))
}

func TestSocialImageOpenGraph(t *testing.T) {
	app := socialImagesTestApp(t)
	app.cfg.User.Name = "Test User"

	require.NoError(t, app.createPost(&post{
		Path:       "/testpost",
		Section:    "posts",
		Status:     statusPublished,
		Published:  "2020-10-15T10:00:00Z",
		Parameters: map[string][]string{"title": {"Test Post"}},
		Content:    "Test Content\n\n![Inline](/inline.png)",
	}))

	doc, resString := seoFetch(t, app, "/testpost")

	ogImages := doc.Find(`meta[property="og:image"]`)
	require.Len(t, ogImages.Nodes, 1, resString)
	ogImage, _ := ogImages.Attr("content")
	assert.True(t, strings.HasPrefix(ogImage, "http://localhost:8080/testpost.png?v="), resString)
	imageURL, err := url.Parse(ogImage)
	require.NoError(t, err)
	assert.Len(t, imageURL.Query().Get(socialImageVersionParam), 16)
	assert.Equal(t, ogImage, doc.Find(`meta[name="twitter:image"]`).AttrOr("content", ""))
	assert.Equal(t, "1200", doc.Find(`meta[property="og:image:width"]`).AttrOr("content", ""), resString)
	assert.Equal(t, "630", doc.Find(`meta[property="og:image:height"]`).AttrOr("content", ""), resString)
	assert.Equal(t, "image/png", doc.Find(`meta[property="og:image:type"]`).AttrOr("content", ""), resString)
	assert.Equal(t, "Test Post", doc.Find(`meta[property="og:image:alt"]`).AttrOr("content", ""), resString)
	assert.Equal(t, "summary_large_image", doc.Find(`meta[name="twitter:card"]`).AttrOr("content", ""), resString)

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, ogImage, nil)
	require.NoError(t, err)
	resp, err := newHandlerClient(app.d).Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, "image/png", resp.Header.Get(contentType))
	assert.Equal(t, immutableCacheControl, resp.Header.Get(cacheControl))
	assert.Equal(t, cdnCacheableImage, resp.Header.Get(cdnCacheableHeader))
	require.NotEmpty(t, resp.Header.Get("ETag"))

	var buf bytes.Buffer
	_, err = buf.ReadFrom(resp.Body)
	require.NoError(t, err)
	body := buf.Bytes()
	cfg, err := png.DecodeConfig(bytes.NewReader(body))
	require.NoError(t, err)
	assert.Equal(t, socialimage.Width, cfg.Width)
	assert.Equal(t, socialimage.Height, cfg.Height)
	decoded, err := png.Decode(bytes.NewReader(body))
	require.NoError(t, err)
	paletted, ok := decoded.(*image.Paletted)
	require.True(t, ok)
	assert.LessOrEqual(t, len(paletted.Palette), socialimage.PaletteSize)
	assert.Less(t, len(body), 25000)
}

func TestSocialImageCaching(t *testing.T) {
	app := socialImagesTestApp(t)

	require.NoError(t, app.createPost(&post{
		Path:       "/testpost",
		Section:    "posts",
		Status:     statusPublished,
		Published:  "2020-10-15T10:00:00Z",
		Parameters: map[string][]string{"title": {"Test Post"}},
		Content:    "Test Content",
	}))

	do := func(target string, headers map[string]string) *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, target, nil)
		for key, value := range headers {
			req.Header.Set(key, value)
		}
		rec := httptest.NewRecorder()
		app.d.ServeHTTP(rec, req)
		return rec
	}

	p, err := app.getPost("/testpost")
	require.NoError(t, err)
	imageURL := app.testSocialImageURL(p)

	first := do(imageURL, nil)
	require.Equal(t, http.StatusOK, first.Code)
	body := append([]byte(nil), first.Body.Bytes()...)
	etag := first.Header().Get("ETag")
	require.NotEmpty(t, etag)

	keyReq := httptest.NewRequest(http.MethodGet, imageURL, nil)
	key := generateCacheKey(keyReq)
	_, ok := app.cache.c.Get(key)
	assert.True(t, ok)

	notModified := do(imageURL, map[string]string{"If-None-Match": etag})
	assert.Equal(t, http.StatusNotModified, notModified.Code)
	assert.Empty(t, notModified.Body.String())
	assert.Equal(t, etag, notModified.Header().Get("ETag"))
	assert.Equal(t, cdnCacheableImage, notModified.Header().Get(cdnCacheableHeader))
	_, ok = app.cache.c.Get(key)
	assert.True(t, ok)

	app.purgeCache()
	_, ok = app.cache.c.Get(key)
	assert.False(t, ok)

	staleURL := app.socialImageURL(p, "Old title", app.renderedBlogTitle(app.getBlogFromPost(p)))
	stale := do(staleURL, nil)
	require.Equal(t, http.StatusOK, stale.Code)
	assert.Equal(t, body, stale.Body.Bytes())
	assert.Equal(t, "public,no-cache", stale.Header().Get(cacheControl))
	_, ok = app.cache.c.Get(key)
	assert.False(t, ok)

	again := do(imageURL, nil)
	require.Equal(t, http.StatusOK, again.Code)
	assert.Equal(t, body, again.Body.Bytes())
	_, ok = app.cache.c.Get(key)
	assert.True(t, ok)
}

func TestSocialImageCachePolicy(t *testing.T) {
	app := socialImagesTestApp(t)
	for _, visibility := range []postVisibility{visibilityPublic, visibilityUnlisted} {
		p := &post{
			Path:       "/" + string(visibility),
			Section:    "posts",
			Status:     statusPublished,
			Visibility: visibility,
			Published:  "2020-10-15T10:00:00Z",
			Content:    "Test Content",
		}
		require.NoError(t, app.createPost(p))
		imageURL := app.testSocialImageURL(p)
		for _, header := range []string{"", "Cookie", "Authorization"} {
			t.Run(string(visibility)+"/"+header, func(t *testing.T) {
				req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, imageURL, nil)
				if header != "" {
					req.Header.Set(header, "test=value")
				}
				if header == "Cookie" {
					setLoggedIn(req, true)
				}
				rec := httptest.NewRecorder()
				app.d.ServeHTTP(rec, req)
				require.Equal(t, http.StatusOK, rec.Code)
				if visibility == visibilityUnlisted && header == "Cookie" {
					assert.Empty(t, rec.Header().Get("ETag"))
					assert.Empty(t, rec.Header().Get(cdnCacheableHeader))
				} else if visibility == visibilityUnlisted {
					assert.Equal(t, "public,no-cache", rec.Header().Get(cacheControl))
					assert.Empty(t, rec.Header().Get(cdnCacheableHeader))
				} else if header == "" {
					assert.Equal(t, immutableCacheControl, rec.Header().Get(cacheControl))
					assert.Equal(t, cdnCacheableImage, rec.Header().Get(cdnCacheableHeader))
				} else {
					assert.Equal(t, immutableCacheControl, rec.Header().Get(cacheControl))
					assert.Empty(t, rec.Header().Get(cdnCacheableHeader))
				}
			})
		}
	}
}

func TestSocialImagePostCacheParity(t *testing.T) {
	for _, tc := range []struct {
		name       string
		private    bool
		disable    bool
		visibility postVisibility
	}{
		{name: "private mode", private: true, visibility: visibilityPublic},
		{name: "unlisted", visibility: visibilityUnlisted},
		{name: "cache disabled", disable: true, visibility: visibilityPublic},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := createDefaultTestConfig(t)
			cfg.Cache.Enable = !tc.disable
			cfg.PrivateMode = &configPrivateMode{Enabled: tc.private}
			cfg.SocialImages = &configSocialImages{Enabled: true}
			app := &goBlog{cfg: cfg}
			require.NoError(t, app.initConfig(false))
			require.NoError(t, app.initTemplateStrings())
			router := app.buildRouter()
			p := &post{
				Path: "/example", Section: "posts", Status: statusPublished,
				Visibility: tc.visibility, Published: "2020-10-15T10:00:00Z", Content: "Test Content",
			}
			require.NoError(t, app.createPost(p))
			headers := func(target string) http.Header {
				req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, target, nil)
				setLoggedIn(req, tc.private)
				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, req)
				require.Equal(t, http.StatusOK, rec.Code)
				return rec.Header()
			}
			page := headers(p.Path)
			card := headers(app.testSocialImageURL(p))
			require.Equal(t, "image/png", card.Get(contentType))
			assert.Equal(t, page.Get(cacheControl), card.Get(cacheControl))
			assert.Empty(t, card.Get(cdnCacheableHeader))
		})
	}
}

func TestSocialImagePNGFallback(t *testing.T) {
	app := socialImagesTestApp(t)
	app.assetFiles = map[string]*assetFile{"dynamic.png": {contentType: "image/png", body: []byte("dynamic asset")}}
	app.cfg.PathRedirects = []*configRegexRedirect{{From: `^/old\.png$`, To: "/new.png"}}
	require.NoError(t, app.initRegexRedirects())
	require.NoError(t, app.createPost(&post{
		Path: "/old", Section: "posts", Status: statusPublished, Content: "Test Content",
		Parameters: map[string][]string{"images": {"/m/photo.jpg"}},
	}))

	get := func(path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		app.d.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil))
		return rec
	}
	asset := get("/dynamic.png")
	require.Equal(t, http.StatusOK, asset.Code)
	assert.Equal(t, "dynamic asset", asset.Body.String())
	redirect := get("/old.png")
	require.Equal(t, http.StatusFound, redirect.Code)
	assert.Equal(t, "/new.png", redirect.Header().Get("Location"))
}

func TestSocialImagePostLookupErrors(t *testing.T) {
	app := socialImagesTestApp(t)
	handler := app.socialImageMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}), http.NotFoundHandler())
	status := func(path string) int {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec.Code
	}
	require.Equal(t, http.StatusNotFound, status("/missing.png"))
	require.Equal(t, http.StatusNotFound, status("/missing.jpg"))
	require.NoError(t, app.db.close())
	assert.Equal(t, http.StatusInternalServerError, status("/missing2.png"))
}

func TestSocialImageNotFound(t *testing.T) {
	app := socialImagesTestApp(t)

	require.NoError(t, app.createPost(&post{
		Path:       "/private",
		Section:    "posts",
		Status:     statusPublished,
		Visibility: visibilityPrivate,
		Published:  "2020-10-15T10:00:00Z",
		Parameters: map[string][]string{"title": {"Private Post"}},
		Content:    "Test Content",
	}))

	p, err := app.getPost("/private")
	require.NoError(t, err)
	for _, path := range []string{
		"http://localhost:8080/does-not-exist.png",
		"http://localhost:8080/bad/does-not-exist.jpg",
		app.testSocialImageURL(p),
	} {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, path, nil)
		require.NoError(t, err)
		resp, err := newHandlerClient(app.d).Do(req)
		require.NoError(t, err)
		_ = resp.Body.Close()
		assert.Equal(t, http.StatusNotFound, resp.StatusCode, path)
	}
}

func TestRenderedBlogTitle(t *testing.T) {
	app := &goBlog{cfg: createDefaultTestConfig(t)}
	require.NoError(t, app.initConfig(false))
	require.NoError(t, app.initTemplateStrings())
	bc := app.cfg.Blogs[app.cfg.DefaultBlog]
	app.publishBlogSettings(bc, blogSettings{title: "Test's"})
	assert.Equal(t, "Test\u2019s", app.renderedBlogTitle(bc))
	app.publishBlogSettings(bc, blogSettings{title: "Other's"})
	assert.Equal(t, "Other\u2019s", app.renderedBlogTitle(bc))
}

func TestSocialImageHashChangesWithTitle(t *testing.T) {
	data := socialimage.Data{
		Title:     "First Title",
		Header:    "Mon 2 Jan 2006",
		BlogTitle: "Blog",
		Domain:    "example.com",
	}
	other := data
	other.Title = "Second Title"
	assert.NotEqual(t, socialImageHash(data), socialImageHash(other))
}

func TestSocialImageDataISOHeader(t *testing.T) {
	app := socialImagesTestApp(t)

	require.NoError(t, app.createPost(&post{
		Path:       "/testpost",
		Section:    "posts",
		Status:     statusPublished,
		Published:  "2020-10-15T10:00:00Z",
		Parameters: map[string][]string{"title": {"Test Post"}},
		Content:    "Test Content",
	}))

	p, err := app.getPost("/testpost")
	require.NoError(t, err)
	title := app.titleOrFallback(p)
	blogTitle := app.renderedBlogTitle(app.getBlogFromPost(p))
	data := app.socialImageData(p, title, blogTitle)
	assert.Equal(t, "2020-10-15", data.Header)
	hash := app.socialImageHashForPost(p, title, blogTitle)
	assert.Equal(t, socialImageHash(data), string(hash[:]))
}

func TestSocialImageUsesVersionedBlogTitle(t *testing.T) {
	app := socialImagesTestApp(t)
	p := &post{Path: "/note", Section: "posts", Status: statusPublished, Content: "Note"}
	require.NoError(t, app.createPost(p))
	target := app.testSocialImageURL(p)
	want := httptest.NewRecorder()
	app.d.ServeHTTP(want, httptest.NewRequest(http.MethodGet, target, nil))
	require.Equal(t, immutableCacheControl, want.Header().Get(cacheControl))

	handler := app.socialImageMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.NoError(t, app.saveBlogSettings(r.Context(), app.cfg.DefaultBlog, blogSettings{title: "Updated"}, false))
		app.serveSocialImage(w, r)
	}), http.NotFoundHandler())
	got := httptest.NewRecorder()
	handler.ServeHTTP(got, httptest.NewRequest(http.MethodGet, target, nil))
	require.Equal(t, want.Body.Bytes(), got.Body.Bytes())
	require.NotEqual(t, target, app.testSocialImageURL(p))
}

func TestSocialImageDisabled(t *testing.T) {
	app := &goBlog{cfg: createDefaultTestConfig(t)}
	require.NoError(t, app.initConfig(false))
	require.NoError(t, app.initTemplateStrings())
	app.d = app.buildRouter()

	require.NoError(t, app.createPost(&post{
		Path:       "/testpost",
		Section:    "posts",
		Status:     statusPublished,
		Published:  "2020-10-15T10:00:00Z",
		Parameters: map[string][]string{"title": {"Test Post"}},
		Content:    "Test Content",
	}))

	doc, resString := seoFetch(t, app, "/testpost")
	assert.Len(t, doc.Find(`meta[property="og:image"]`).Nodes, 0, resString)

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://localhost:8080/testpost.png", nil)
	require.NoError(t, err)
	resp, err := newHandlerClient(app.d).Do(req)
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusNotFound, resp.StatusCode)
}

func TestSocialImagePrefersPostImage(t *testing.T) {
	app := socialImagesTestApp(t)
	p := &post{
		Path:       "/attached",
		Section:    "posts",
		Status:     statusPublished,
		Published:  "2020-10-15T10:00:00Z",
		Parameters: map[string][]string{"title": {"Test Post"}, "images": {"/m/abc.jpg", "/m/def.jpg"}},
		Content:    "Test Content",
	}
	require.NoError(t, app.createPost(p))
	doc, page := seoFetch(t, app, p.Path)
	images := doc.Find(`meta[property="og:image"]`)
	require.Len(t, images.Nodes, 1)
	assert.Equal(t, "http://localhost:8080/m/abc.jpg", images.AttrOr("content", ""))
	assert.NotContains(t, page, "attached.png")

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, app.testSocialImageURL(p), nil)
	require.NoError(t, err)
	resp, err := newHandlerClient(app.d).Do(req)
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusNotFound, resp.StatusCode)
}

func TestSocialImageDoesNotShadowPNGPost(t *testing.T) {
	app := socialImagesTestApp(t)
	require.NoError(t, app.createPost(&post{
		Path:       "/already.png",
		Section:    "posts",
		Status:     statusPublished,
		Published:  "2020-10-15T10:00:00Z",
		Parameters: map[string][]string{"title": {"Actual PNG Post"}},
		Content:    "Test Content",
	}))

	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/already.png", nil)
	rec := httptest.NewRecorder()
	app.d.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Header().Get(contentType), "text/html")
	assert.Contains(t, rec.Body.String(), "Actual PNG Post")
}
