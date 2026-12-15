package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
	"go.goblog.app/app/pkgs/htmlbuilder"
)

func socialImageBenchmarkApp(b *testing.B, cacheEnabled bool) (*goBlog, *post) {
	b.Helper()
	cfg := createDefaultTestConfig(b)
	cfg.Cache.Enable = cacheEnabled
	cfg.SocialImages = &configSocialImages{Enabled: true}
	app := &goBlog{cfg: cfg}
	require.NoError(b, app.initConfig(false))
	require.NoError(b, app.initTemplateStrings())
	require.NoError(b, app.createPost(&post{
		Path:       "/testpost",
		Section:    "posts",
		Status:     statusPublished,
		Published:  "2020-10-15T10:00:00Z",
		Parameters: map[string][]string{"title": {"Test Post"}},
		Content:    "Test Content",
	}))
	p, err := app.getPost("/testpost")
	require.NoError(b, err)
	app.d = app.buildRouter()
	return app, p
}

func BenchmarkSocialImageURL(b *testing.B) {
	app, p := socialImageBenchmarkApp(b, true)
	title := app.titleOrFallback(p)
	b.ReportAllocs()
	for b.Loop() {
		_ = app.socialImageURL(p, title, app.renderedBlogTitle(app.getBlogFromPost(p)))
	}
}

func BenchmarkRenderPostOpenGraphMetaWithSocialImage(b *testing.B) {
	app, p := socialImageBenchmarkApp(b, true)
	hb := htmlbuilder.NewHTMLBuilder(io.Discard)
	rd := &renderData{Description: app.postSummary(p), renderedBlogTitle: app.renderedBlogTitle(app.getBlogFromPost(p))}
	b.ReportAllocs()
	for b.Loop() {
		app.renderPostOpenGraphMeta(hb, rd, p, p.RenderedTitle, true)
	}
}

func BenchmarkRenderPostWithSocialImage(b *testing.B) {
	app, _ := socialImageBenchmarkApp(b, true)
	req := httptest.NewRequest(http.MethodGet, "/testpost", nil)
	b.ReportAllocs()
	for b.Loop() {
		rec := httptest.NewRecorder()
		app.servePost(rec, req)
		if rec.Code != http.StatusOK {
			b.Fatalf("unexpected status: %d", rec.Code)
		}
	}
}

func BenchmarkSocialImageRequest(b *testing.B) {
	for _, tc := range []struct {
		name         string
		cacheEnabled bool
		loggedIn     bool
	}{
		{name: "cached", cacheEnabled: true},
		{name: "uncached", cacheEnabled: false},
		{name: "logged-in", cacheEnabled: true, loggedIn: true},
	} {
		b.Run(tc.name, func(b *testing.B) {
			app, p := socialImageBenchmarkApp(b, tc.cacheEnabled)
			imageURL := app.testSocialImageURL(p)
			request := func() {
				req := httptest.NewRequest(http.MethodGet, imageURL, nil)
				if tc.loggedIn {
					setLoggedIn(req, true)
				}
				rec := httptest.NewRecorder()
				app.d.ServeHTTP(rec, req)
				if rec.Code != http.StatusOK {
					b.Fatalf("unexpected status: %d", rec.Code)
				}
			}
			request()
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				request()
			}
		})
	}
}

func BenchmarkSocialImageRouting(b *testing.B) {
	for _, feature := range []string{"disabled", "enabled"} {
		b.Run(feature, func(b *testing.B) {
			app, p := socialImageBenchmarkApp(b, true)
			app.cfg.SocialImages.Enabled = feature == "enabled"
			router := app.buildRouter()
			for _, tc := range []struct {
				name, path string
				status     int
			}{
				{"post", p.Path, http.StatusOK},
				{"missing", "/missing", http.StatusNotFound},
				{"missing-png", "/missing.png", http.StatusNotFound},
			} {
				b.Run(tc.name, func(b *testing.B) {
					request := func() {
						req := httptest.NewRequest(http.MethodGet, tc.path, nil)
						rec := httptest.NewRecorder()
						router.ServeHTTP(rec, req)
						if rec.Code != tc.status {
							b.Fatalf("unexpected status: %d", rec.Code)
						}
					}
					request()
					b.ReportAllocs()
					for b.Loop() {
						request()
					}
				})
			}
		})
	}
}
