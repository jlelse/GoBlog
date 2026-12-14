package main

import (
	"bytes"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.goblog.app/app/pkgs/socialimage"
)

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
	assert.True(t, strings.HasPrefix(ogImage, "http://localhost:8080/social-image/"), resString)
	assert.True(t, strings.HasSuffix(ogImage, "/testpost.png"), resString)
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

	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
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

	p, err := app.getPost("/testpost")
	require.NoError(t, err)
	imageURL := app.socialImageURL(p, app.titleOrFallback(p))

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, imageURL, nil)
	require.NoError(t, err)
	resp, err := newHandlerClient(app.d).Do(req)
	require.NoError(t, err)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	_ = resp.Body.Close()
	etag := resp.Header.Get("ETag")
	require.NotEmpty(t, etag)

	key := "social-image:" + socialImageHash(app.socialImageData(p, app.titleOrFallback(p)))
	_, ok := app.cache.c.Get(key)
	assert.True(t, ok)
	app.purgeCache()

	req, err = http.NewRequestWithContext(t.Context(), http.MethodGet, imageURL, nil)
	require.NoError(t, err)
	req.Header.Set("If-None-Match", etag)
	resp, err = newHandlerClient(app.d).Do(req)
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusNotModified, resp.StatusCode)
	assert.Empty(t, resp.Header.Get(cdnCacheableHeader))
	_, ok = app.cache.c.Get(key)
	assert.False(t, ok, "a conditional hit should skip rendering")

	req, err = http.NewRequestWithContext(t.Context(), http.MethodGet, imageURL, nil)
	require.NoError(t, err)
	resp, err = newHandlerClient(app.d).Do(req)
	require.NoError(t, err)
	body2, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, body, body2)

	staleURL := app.socialImageURL(p, "Old title")
	req, err = http.NewRequestWithContext(t.Context(), http.MethodGet, staleURL, nil)
	require.NoError(t, err)
	resp, err = newHandlerClient(app.d).Do(req)
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusNotFound, resp.StatusCode)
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
		imageURL := app.socialImageURL(p, app.titleOrFallback(p))
		for _, header := range []string{"", "Cookie", "Authorization"} {
			t.Run(string(visibility)+"/"+header, func(t *testing.T) {
				req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, imageURL, nil)
				if header != "" {
					req.Header.Set(header, "test=value")
				}
				rec := httptest.NewRecorder()
				app.d.ServeHTTP(rec, req)
				require.Equal(t, http.StatusOK, rec.Code)
				if visibility == visibilityUnlisted {
					assert.Equal(t, "private,no-store", rec.Header().Get(cacheControl))
				}
				if visibility == visibilityPublic && header == "" {
					assert.Equal(t, cdnCacheableImage, rec.Header().Get(cdnCacheableHeader))
				} else {
					assert.Empty(t, rec.Header().Get(cdnCacheableHeader))
				}
			})
		}
	}
}

func TestSocialImagePostLookupErrors(t *testing.T) {
	app := socialImagesTestApp(t)
	status := func() int {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/social-image/0123456789abcdef/missing.png", nil)
		rec := httptest.NewRecorder()
		app.serveSocialImage(rec, req)
		return rec.Code
	}
	require.Equal(t, http.StatusNotFound, status())
	require.NoError(t, app.db.close())
	assert.Equal(t, http.StatusInternalServerError, status())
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
		"http://localhost:8080/social-image/bad/does-not-exist.jpg",
		app.socialImageURL(p, app.titleOrFallback(p)),
	} {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, path, nil)
		require.NoError(t, err)
		resp, err := newHandlerClient(app.d).Do(req)
		require.NoError(t, err)
		_ = resp.Body.Close()
		assert.Equal(t, http.StatusNotFound, resp.StatusCode, path)
	}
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
	assert.Equal(t, "2020-10-15", app.socialImageData(p, app.titleOrFallback(p)).Header)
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

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://localhost:8080/social-image/bad/testpost.jpg", nil)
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
	assert.NotContains(t, page, "/social-image/")

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, app.socialImageURL(p, "Test Post"), nil)
	require.NoError(t, err)
	resp, err := newHandlerClient(app.d).Do(req)
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusNotFound, resp.StatusCode)
}
