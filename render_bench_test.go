package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"go.goblog.app/app/pkgs/bufferpool"
	"go.goblog.app/app/pkgs/htmlbuilder"
	"go.goblog.app/app/pkgs/plugintypes"
)

var benchmarkPageContent = strings.Repeat(`<article class="h-entry border-bottom"><h2 class="p-name"><a href="/x">Title</a></h2><p>Some summary text with <a href="/y">a link</a> and more text to make it realistic.</p><div class="e-content"><p>Content</p></div></article>`, 24)

func benchmarkRenderApp(b *testing.B) (*goBlog, *configBlog) {
	app := &goBlog{cfg: createDefaultTestConfig(b)}
	blog := createDefaultBlog()
	blog.Menus = map[string]*configMenu{
		"main":   {Items: []*configMenuItem{{Title: "Home", Link: "/"}, {Title: "Posts", Link: "/posts"}, {Title: "About", Link: "/about"}}},
		"footer": {Items: []*configMenuItem{{Title: "Terms & Privacy", Link: "/privacy"}}},
	}
	app.cfg.Blogs = map[string]*configBlog{"default": blog}
	require.NoError(b, app.initConfig(false))
	return app, blog
}

func BenchmarkBlogSettingsRead(b *testing.B) {
	_, blog := benchmarkRenderApp(b)
	b.ReportAllocs()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			if blog.blogSettings().title == "" {
				b.Error("missing blog title")
			}
		}
	})
}

func BenchmarkRenderMenuLinks(b *testing.B) {
	app, blog := benchmarkRenderApp(b)
	hb := htmlbuilder.NewHTMLBuilder(io.Discard)
	b.ReportAllocs()
	for b.Loop() {
		app.renderMenuLinks(hb, blog.menus()["main"])
		app.renderMenuLinks(hb, blog.menus()["footer"])
	}
}

func BenchmarkRenderLayout(b *testing.B) {
	app, blog := benchmarkRenderApp(b)
	require.NoError(b, app.initTemplateStrings())
	require.NoError(b, app.initTemplateAssets())
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rd := &renderData{Blog: blog}
	app.checkRenderData(req, rd)
	rd.renderedBlogTitle = app.renderedBlogTitle(blog)
	body := func(hb *htmlbuilder.HTMLBuilder) { hb.WriteUnescaped(benchmarkPageContent) }
	page := func(hb *htmlbuilder.HTMLBuilder, rd *renderData) { app.renderBase(hb, rd, nil, body) }
	for _, tc := range []struct {
		name   string
		render func(*htmlbuilder.HTMLBuilder)
	}{
		{"HeadLinks", func(hb *htmlbuilder.HTMLBuilder) { app.renderHeadLinks(hb, rd) }},
		{"Header", func(hb *htmlbuilder.HTMLBuilder) { app.renderHeader(hb, rd, blog.blogSettings()) }},
		{"Footer", func(hb *htmlbuilder.HTMLBuilder) { app.renderFooter(hb, rd) }},
		{"Base", func(hb *htmlbuilder.HTMLBuilder) { page(hb, rd) }},
	} {
		b.Run(tc.name, func(b *testing.B) {
			buf := bufferpool.Get()
			defer bufferpool.Put(buf)
			hb := htmlbuilder.NewHTMLBuilder(buf)
			b.ReportAllocs()
			for b.Loop() {
				buf.Reset()
				tc.render(hb)
			}
		})
	}
	b.Run("HeaderWithAnnouncement", func(b *testing.B) {
		settings := *blog.blogSettings()
		defer app.publishBlogSettings(blog, settings)
		settings.announcement.source = "**New:** Read the [latest updates](/updates)."
		app.publishBlogSettings(blog, settings)
		buf := bufferpool.Get()
		defer bufferpool.Put(buf)
		hb := htmlbuilder.NewHTMLBuilder(buf)
		b.ReportAllocs()
		for b.Loop() {
			buf.Reset()
			app.renderHeader(hb, rd, blog.blogSettings())
		}
	})
	b.Run("Response", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			app.render(httptest.NewRecorder(), req, page, &renderData{Blog: blog})
		}
	})
}

func BenchmarkRenderUntitledPost(b *testing.B) {
	app, blog := benchmarkRenderApp(b)
	require.NoError(b, app.initTemplateStrings())
	req := httptest.NewRequest(http.MethodGet, "/note", nil)
	p := &post{
		Blog: app.cfg.DefaultBlog, Path: "/note", Section: "posts", Published: "2020-10-15T10:00:00Z",
		Content: "An **untitled** post with a [link](/about) and enough text for a fallback title.\n\nSecond paragraph.",
	}
	buf := bufferpool.Get()
	defer bufferpool.Put(buf)
	hb := htmlbuilder.NewHTMLBuilder(buf)
	b.ReportAllocs()
	for b.Loop() {
		buf.Reset()
		rd := &renderData{Blog: blog, Data: p}
		app.checkRenderData(req, rd)
		app.renderPost(hb, rd)
	}
}

func BenchmarkRenderNoPlugins(b *testing.B) {
	app := &goBlog{cfg: createDefaultTestConfig(b)}
	require.NoError(b, app.initConfig(false))
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	b.SetBytes(int64(len(benchmarkPageContent)))
	b.ReportAllocs()
	for b.Loop() {
		rr := httptest.NewRecorder()
		app.render(rr, req, func(hb *htmlbuilder.HTMLBuilder, _ *renderData) {
			hb.WriteUnescaped(benchmarkPageContent)
		}, &renderData{BlogString: app.cfg.DefaultBlog})
	}
}

type benchmarkUIPlugin struct{}

func (benchmarkUIPlugin) Render(_ plugintypes.RenderContext, rendered io.Reader, modified io.Writer) {
	_, _ = io.Copy(modified, rendered)
	_, _ = io.WriteString(modified, "<p>plugin</p>")
}

func BenchmarkChainUIPlugins(b *testing.B) {
	app := &goBlog{}
	plugins := []any{benchmarkUIPlugin{}, benchmarkUIPlugin{}}
	b.SetBytes(int64(len(benchmarkPageContent)))
	b.ReportAllocs()
	for b.Loop() {
		out := bufferpool.Get()
		app.chainUIPlugins(plugins, &pluginRenderContext{}, strings.NewReader(benchmarkPageContent), out)
		bufferpool.Put(out)
	}
}
