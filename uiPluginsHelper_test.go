package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/PuerkitoBio/goquery"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.goblog.app/app/pkgs/htmlbuilder"
	"go.goblog.app/app/pkgs/plugintypes"
)

func TestWrapForPlugins(t *testing.T) {
	app := &goBlog{}
	var out bytes.Buffer
	hb, finish := app.wrapForPlugins(&out, "test", []any{struct{}{}}, func(_ any, doc *goquery.Document) {
		doc.Find("article").AppendHtml(`<p class="plugin">added</p>`)
	}, selectorBodyInner)
	hb.WriteUnescaped(`<article><p>original</p></article>`)
	finish()
	finish() // finish must be idempotent

	assert.Equal(t, `<article><p>original</p><p class="plugin">added</p></article>`, out.String())
}

func TestFilteredOutUIPluginSkipsWrapping(t *testing.T) {
	app := &goBlog{}
	plugins := app.filterUIPlugins("test", []any{boolFilterPlugin{}}, &pluginRenderContext{})
	var out bytes.Buffer
	orig := htmlbuilder.NewHTMLBuilder(&out)
	hb, finish := app.wrapForPlugins(orig, "test", plugins, func(any, *goquery.Document) {
		t.Fatal("filtered plugin must not receive the document")
	}, selectorBodyInner)
	assert.Same(t, orig, hb)
	finish()
	hb.WriteUnescaped("<p>unchanged</p>")
	assert.Equal(t, "<p>unchanged</p>", out.String())

	var modified bytes.Buffer
	app.chainUIPlugins(plugins, &pluginRenderContext{}, strings.NewReader("original"), &modified)
	assert.Equal(t, "original", modified.String())
}

func TestWrapForPluginsWithoutPlugins(t *testing.T) {
	app := &goBlog{}
	var out bytes.Buffer
	orig := htmlbuilder.NewHTMLBuilder(&out)
	hb, finish := app.wrapForPlugins(orig, "test", nil, func(any, *goquery.Document) {}, selectorBodyInner)
	assert.Same(t, orig, hb)
	finish()

	hb.WriteUnescaped("<p>unchanged</p>")
	assert.Equal(t, "<p>unchanged</p>", out.String())
}

func TestWrapForPluginsPluginPanicKeepsHTML(t *testing.T) {
	app := &goBlog{}
	var out bytes.Buffer
	hb, finish := app.wrapForPlugins(&out, "test", []any{struct{}{}}, func(any, *goquery.Document) {
		panic("plugin panic")
	}, selectorBodyInner)
	hb.WriteUnescaped(`<article><p>original</p></article>`)
	finish()

	assert.Equal(t, `<article><p>original</p></article>`, out.String())
}

var benchmarkPluginFragment = strings.Repeat(`<article class="h-entry border-bottom"><h2 class="p-name"><a href="/x">Title</a></h2><p>Some summary text with <a href="/y">a link</a> and more text to make it realistic.</p><div class="e-content"><p>Content</p></div></article>`, 4)

type panicFilterPlugin struct{}

func (panicFilterPlugin) ShouldRender(plugintypes.RenderContext) bool {
	panic("filter panic")
}

type boolFilterPlugin struct {
	enabled bool
}

func (p boolFilterPlugin) ShouldRender(plugintypes.RenderContext) bool {
	return p.enabled
}

func TestFilterUIPluginsPanicSkipsPlugin(t *testing.T) {
	app := &goBlog{}
	plugins := app.filterUIPlugins("test", []any{panicFilterPlugin{}, struct{}{}}, &pluginRenderContext{path: "/"})
	require.Len(t, plugins, 1)
	assert.Equal(t, struct{}{}, plugins[0])
}

func TestFilterUIPluginsBranches(t *testing.T) {
	app := &goBlog{}
	rc := &pluginRenderContext{}
	disabled := boolFilterPlugin{}
	enabled := boolFilterPlugin{enabled: true}

	plugins := app.filterUIPlugins("test", []any{disabled, disabled}, rc)
	assert.Empty(t, plugins)

	plugins = app.filterUIPlugins("test", []any{enabled, disabled}, rc)
	assert.Equal(t, []any{enabled}, plugins)

	plugins = app.filterUIPlugins("test", []any{enabled, disabled, enabled, enabled}, rc)
	assert.Equal(t, []any{enabled, enabled, enabled}, plugins)
}

func TestUIPluginPathFilter(t *testing.T) {
	root := t.TempDir()
	writeTestPlugin(t, root, "pathfilter", `package pathfilter

import (
	"github.com/PuerkitoBio/goquery"
	"go.goblog.app/app/pkgs/plugintypes"
)

type plugin struct{}

func GetPlugin() (plugintypes.UI2, plugintypes.UIFilter) {
	p := plugin{}
	return p, p
}

func (plugin) ShouldRender(rc plugintypes.RenderContext) bool {
	return rc.GetPath() == "/yes"
}

func (plugin) RenderWithDocument(_ plugintypes.RenderContext, doc *goquery.Document) {
	doc.Find("main").AppendHtml("<p>filtered</p>")
}
`)
	app := &goBlog{cfg: createDefaultTestConfig(t)}
	app.cfg.Plugins = []*configPlugin{{Path: root, Import: "pathfilter"}}
	require.NoError(t, app.initConfig(false))
	require.NoError(t, app.initTemplateAssets())
	require.NoError(t, app.initTemplateStrings())
	require.NoError(t, app.initPlugins())
	renderPage := func(path string) string {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rr := httptest.NewRecorder()
		app.render(rr, req, func(hb *htmlbuilder.HTMLBuilder, _ *renderData) {
			hb.WriteElementOpen("main")
			hb.WriteElementClose("main")
		}, &renderData{BlogString: app.cfg.DefaultBlog})
		return rr.Body.String()
	}
	assert.NotContains(t, renderPage("/no"), "filtered")
	assert.Contains(t, renderPage("/yes"), "filtered")
}

func TestUIPluginSummaryFilter(t *testing.T) {
	root := t.TempDir()
	writeTestPlugin(t, root, "summaryfilter", `package summaryfilter

import (
	"github.com/PuerkitoBio/goquery"
	"go.goblog.app/app/pkgs/plugintypes"
)

type plugin struct{}

func GetPlugin() (plugintypes.UISummary, plugintypes.UIFilter) {
	p := plugin{}
	return p, p
}

func (plugin) ShouldRender(rc plugintypes.RenderContext) bool {
	return rc.GetPath() == "/yes"
}

func (plugin) RenderSummaryForPost(_ plugintypes.RenderContext, _ plugintypes.Post, doc *goquery.Document) {
	doc.Find("article").AppendHtml("<p>summary-filtered</p>")
}
`)
	app := &goBlog{cfg: createDefaultTestConfig(t)}
	app.cfg.Plugins = []*configPlugin{{Path: root, Import: "summaryfilter"}}
	require.NoError(t, app.initConfig(false))
	require.NoError(t, app.initTemplateAssets())
	require.NoError(t, app.initTemplateStrings())
	require.NoError(t, app.initPlugins())
	bc := app.cfg.Blogs[app.cfg.DefaultBlog]
	p := &post{
		Blog:       app.cfg.DefaultBlog,
		Path:       "/summary-post",
		Content:    "content",
		Published:  "2020-10-15T10:00:00Z",
		Parameters: map[string][]string{},
	}
	renderSummary := func(path string) string {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rr := httptest.NewRecorder()
		app.render(rr, req, func(hb *htmlbuilder.HTMLBuilder, rd *renderData) {
			app.renderSummary(hb, rd, bc, p, defaultSummary)
		}, &renderData{BlogString: app.cfg.DefaultBlog})
		return rr.Body.String()
	}
	assert.Contains(t, renderSummary("/yes"), "summary-filtered")
	assert.NotContains(t, renderSummary("/no"), "summary-filtered")
}

func BenchmarkWrapForPlugins(b *testing.B) {
	app := &goBlog{}
	plugins := []any{struct{}{}}
	pluginRender := func(_ any, doc *goquery.Document) {
		doc.Find("article").AppendHtml("<p>plugin</p>")
	}
	b.SetBytes(int64(len(benchmarkPluginFragment)))
	b.ReportAllocs()
	for b.Loop() {
		var out bytes.Buffer
		hb, finish := app.wrapForPlugins(&out, "summary", plugins, pluginRender, selectorBodyInner)
		hb.WriteUnescaped(benchmarkPluginFragment)
		finish()
	}
}
