package main

import (
	"bytes"
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/PuerkitoBio/goquery"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.goblog.app/app/pkgs/htmlbuilder"
	"go.goblog.app/app/pkgs/plugintypes"
)

func TestRenderLayoutUpdates(t *testing.T) {
	app := &goBlog{cfg: createDefaultTestConfig(t)}
	require.NoError(t, app.initConfig(false))
	require.NoError(t, app.initTemplateAssets())
	require.NoError(t, app.initTemplateStrings())
	blog := app.cfg.Blogs[app.cfg.DefaultBlog]
	render := func(loggedIn bool) *goquery.Document {
		req := httptest.NewRequest("GET", "/", nil)
		setLoggedIn(req, loggedIn)
		rr := httptest.NewRecorder()
		app.render(rr, req, func(hb *htmlbuilder.HTMLBuilder, rd *renderData) {
			app.renderBase(hb, rd, nil, func(hb *htmlbuilder.HTMLBuilder) {
				hb.WriteTextElement("style", "p { color: red; }")
			})
		}, &renderData{Blog: blog})
		doc, err := goquery.NewDocumentFromReader(rr.Body)
		require.NoError(t, err)
		styles := doc.Find("style")
		require.Equal(t, string(app.namedAsset("css/styles.css").body), styles.First().Text())
		if loggedIn {
			require.Equal(t, string(app.namedAsset("css/admin.css").body), styles.Eq(1).Text())
		} else {
			require.Equal(t, 2, styles.Length())
		}
		require.Equal(t, "p{color:red}", styles.Last().Text())
		return doc
	}
	settings := *blog.blogSettings()
	announce := func(source string) {
		settings.announcement.source = source
		app.publishBlogSettings(blog, settings)
	}
	announce("**New:** [Updates](/updates)")
	require.Equal(t, "New:", render(false).Find("#announcement[data-nosnippet] strong").Text())
	settings.title = "News & Notes"
	app.publishBlogSettings(blog, settings)
	doc := render(true)
	require.Equal(t, "/updates", doc.Find("#announcement a").AttrOr("href", ""))
	require.Equal(t, "RSS (News & Notes)", doc.Find(`link[type="application/rss+xml"]`).AttrOr("title", ""))
	announce("Updated")
	app.profileImageHashString = "newhash"
	doc = render(false)
	require.Equal(t, "Updated", doc.Find("#announcement p").Text())
	require.Contains(t, doc.Find(`link[rel="icon"]`).First().AttrOr("href", ""), "v=newhash")
	announce(`Before![**Photo**](/photo.jpg) after<img src="/raw.jpg">`)
	banner := render(false).Find("#announcement")
	require.Empty(t, banner.Find("img").Nodes)
	require.Equal(t, "Before after", strings.TrimSpace(banner.Text()))
	announce("")
	require.Empty(t, render(false).Find("#announcement").Nodes)
}

func TestBlogTitleSnapshotDuringRender(t *testing.T) {
	app := &goBlog{cfg: createDefaultTestConfig(t)}
	require.NoError(t, app.initConfig(false))
	require.NoError(t, app.initTemplateStrings())
	app.cfg.User.Name = ""
	blog := app.cfg.DefaultBlog
	bc := app.cfg.Blogs[blog]
	app.publishBlogSettings(bc, blogSettings{title: "Before"})
	rr := httptest.NewRecorder()
	app.render(rr, httptest.NewRequest("GET", "/", nil), func(hb *htmlbuilder.HTMLBuilder, rd *renderData) {
		app.renderBase(hb, rd, func(hb *htmlbuilder.HTMLBuilder) {
			require.NoError(t, app.saveBlogSettings(t.Context(), blog, blogSettings{title: "After"}, false))
			rd.renderTitleTag(hb, "Home")
			app.renderPostJSONLD(hb, rd, &post{}, "")
		}, nil)
	}, &renderData{Blog: bc, IsHome: true})
	doc, err := goquery.NewDocumentFromReader(rr.Body)
	require.NoError(t, err)
	require.Equal(t, "After", bc.blogSettings().title)
	require.Equal(t, "Home - Before", doc.Find("title").Text())
	require.Equal(t, "Before", doc.Find(".site-title").Text())
	require.Contains(t, doc.Find("footer").Text(), "Before")
	require.Contains(t, doc.Find(`script[type="application/ld+json"]`).Text(), `"name":"Before"`)
}

func TestBlogMetaDescription(t *testing.T) {
	app := &goBlog{cfg: createDefaultTestConfig(t)}
	require.NoError(t, app.initConfig(false))
	blog := app.cfg.Blogs[app.cfg.DefaultBlog]
	render := func(override string) string {
		rr := httptest.NewRecorder()
		app.render(rr, httptest.NewRequest("GET", "/", nil), func(hb *htmlbuilder.HTMLBuilder, rd *renderData) {
			app.renderBase(hb, rd, nil, nil)
		}, &renderData{Blog: blog, Description: override})
		doc, err := goquery.NewDocumentFromReader(rr.Body)
		require.NoError(t, err)
		return doc.Find(`meta[name="description"]`).AttrOr("content", "missing")
	}
	settings := blogSettings{description: "Short **description**"}
	app.publishBlogSettings(blog, settings)
	require.Equal(t, "Short description", render(""))
	settings.longDescription = "Long [description](/about) & more"
	app.publishBlogSettings(blog, settings)
	require.Equal(t, "Long description & more", render(""))
	require.Equal(t, "Page only", render("Page *only*"))
	require.Equal(t, "Long description & more", render(""))
	app.publishBlogSettings(blog, blogSettings{description: "Updated"})
	require.Equal(t, "Updated", render(""))
	app.publishBlogSettings(blog, blogSettings{})
	require.Equal(t, "missing", render(""))
}

type testUIPlugin struct {
	suffix string
	panic  bool
}

func (p testUIPlugin) Render(_ plugintypes.RenderContext, rendered io.Reader, modified io.Writer) {
	if p.panic {
		panic("ui plugin panic")
	}
	_, _ = io.Copy(modified, rendered)
	_, _ = io.WriteString(modified, p.suffix)
}

func TestChainUIPlugins(t *testing.T) {
	app := &goBlog{}
	plugins := []any{
		testUIPlugin{suffix: "<one>"},
		testUIPlugin{suffix: "<two>"},
	}
	var out bytes.Buffer
	app.chainUIPlugins(plugins, &pluginRenderContext{}, strings.NewReader("original"), &out)
	assert.Equal(t, "original<one><two>", out.String())
}

func TestChainUIPluginsContinuesAfterPanic(t *testing.T) {
	app := &goBlog{}
	plugins := []any{
		testUIPlugin{suffix: "<one>"},
		testUIPlugin{panic: true},
		testUIPlugin{suffix: "<three>"},
	}
	var out bytes.Buffer
	app.chainUIPlugins(plugins, &pluginRenderContext{}, strings.NewReader("original"), &out)
	assert.Equal(t, "original<one><three>", out.String())
}
