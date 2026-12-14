package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/PuerkitoBio/goquery"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.goblog.app/app/pkgs/contenttype"
)

func Test_webmentionBlocklistIncoming(t *testing.T) {
	app := &goBlog{
		cfg: createDefaultTestConfig(t),
	}
	app.cfg.Server.PublicAddress = "https://example.com"

	_ = app.initConfig(false)

	// Insert blocklist entry
	_ = app.addWebmentionBlocklistEntry("blocked.example.com", true, false)

	// Create request with blocked source
	r := httptest.NewRequest(http.MethodPost, "/webmention", strings.NewReader(url.Values{
		"source": {"https://blocked.example.com/post"},
		"target": {"https://example.com/test"},
	}.Encode()))
	r.Header.Set("Content-Type", contenttype.WWWForm)
	w := httptest.NewRecorder()

	app.handleWebmention(w, r)
	assert.Equal(t, http.StatusBadRequest, w.Code)

	// Create request with non-blocked source
	r2 := httptest.NewRequest(http.MethodPost, "/webmention", strings.NewReader(url.Values{
		"source": {"https://allowed.example.com/post"},
		"target": {"https://example.com/test"},
	}.Encode()))
	r2.Header.Set("Content-Type", contenttype.WWWForm)
	w2 := httptest.NewRecorder()

	app.handleWebmention(w2, r2)
	assert.Equal(t, http.StatusAccepted, w2.Code)
}

func Test_webmentionReceivingDisabled(t *testing.T) {
	app := &goBlog{
		cfg: createDefaultTestConfig(t),
	}
	app.cfg.Server.PublicAddress = "https://example.com"

	_ = app.initConfig(false)

	// Enable disable receiving
	app.cfg.Webmention.DisableReceiving = true

	// Create request
	r := httptest.NewRequest(http.MethodPost, "/webmention", strings.NewReader(url.Values{
		"source": {"https://example.net/post"},
		"target": {"https://example.com/test"},
	}.Encode()))
	r.Header.Set("Content-Type", contenttype.WWWForm)
	w := httptest.NewRecorder()

	app.handleWebmention(w, r)
	assert.Equal(t, http.StatusInternalServerError, w.Code)
}

func Test_webmentionTargetBlog(t *testing.T) {
	app := &goBlog{
		cfg: createDefaultTestConfig(t),
	}
	app.cfg.Blogs = map[string]*configBlog{
		"en": {
			Lang:           "en",
			DefaultSection: "posts",
			Sections:       createDefaultSections(),
		},
		"de": {
			Lang:           "de",
			Path:           "/de",
			DefaultSection: "posts",
			Sections:       createDefaultSections(),
		},
	}
	app.cfg.DefaultBlog = "en"

	err := app.initConfig(false)
	require.NoError(t, err)

	err = app.createPost(&post{
		Path:    "/testpost",
		Content: "Test",
	})
	require.NoError(t, err)

	err = app.createPost(&post{
		Blog:    "de",
		Path:    "/de/testpost",
		Content: "Test",
	})
	require.NoError(t, err)

	// Resolves the blog of the target post
	assert.Equal(t, "de", app.webmentionTargetBlog("https://example.com/de/testpost"))
	assert.Equal(t, "en", app.webmentionTargetBlog("https://example.com/testpost"))

	// Unknown target
	assert.Empty(t, app.webmentionTargetBlog("https://example.com/unknown"))

	// Invalid URL
	assert.Empty(t, app.webmentionTargetBlog("://invalid"))

	// Short links and aliases are not resolved
	assert.Empty(t, app.webmentionTargetBlog("https://example.com/s/1"))
}

func TestWebmentionAdminReply(t *testing.T) {
	app := &goBlog{cfg: createDefaultTestConfig(t)}
	app.cfg.DefaultBlog = "first"
	app.cfg.Blogs = map[string]*configBlog{
		"first":  {DefaultSection: "posts", Sections: createDefaultSections()},
		"second": {Path: "/second", DefaultSection: "posts", Sections: createDefaultSections()},
	}
	app.cfg.Micropub.ReplyParam = "responds-to"
	require.NoError(t, app.initConfig(false))
	require.NoError(t, app.initTemplateStrings())
	require.NoError(t, app.createPost(&post{Blog: "second", Path: "/second/target"}))

	source := "https://example.net/post?a=1&b=two#comment"
	admin := httptest.NewRecorder()
	app.render(admin, httptest.NewRequest(http.MethodGet, webmentionPath, nil), app.renderWebmentionAdmin, &renderData{
		Data: &webmentionRenderData{mentions: []*mention{{ID: 1, Source: source, Target: app.getFullAddress("/second/target")}}},
	})
	doc, err := goquery.NewDocumentFromReader(admin.Body)
	require.NoError(t, err)
	href, ok := doc.Find("#mention-1 .actions a").Attr("href")
	require.True(t, ok)
	request := httptest.NewRequest(http.MethodGet, href, nil)
	require.Equal(t, "/second/editor", request.URL.Path)
	editor := httptest.NewRecorder()
	app.serveEditor(editor, request.WithContext(context.WithValue(request.Context(), blogKey, "second")))
	doc, err = goquery.NewDocumentFromReader(editor.Body)
	require.NoError(t, err)
	area := doc.Find("#editor-create")
	assert.Equal(t, "/second/editor/ws?preview=1", area.AttrOr("data-ws", ""))
	p := &post{Content: area.Text() + "\nMy reply"}
	require.NoError(t, app.processContentAndParameters(p))
	assert.Equal(t, []string{source}, p.Parameters["responds-to"])
	assert.Equal(t, "second", p.Blog)
	assert.Equal(t, statusPublished, p.Status)
	assert.Equal(t, visibilityUnlisted, p.Visibility)
}

func Test_webmentions(t *testing.T) {
	app := &goBlog{
		cfg: createDefaultTestConfig(t),
	}
	app.cfg.Server.PublicAddress = "https://example.com"

	_ = app.initConfig(false)

	_ = app.db.insertWebmention(&mention{
		Source:  "https://example.net/test",
		Target:  "https://example.com/täst",
		Created: time.Now().Unix(),
		Title:   "Test-Title",
		Content: "Test-Content",
		Author:  "Test-Author",
	}, webmentionStatusVerified)

	mentions, err := app.getWebmentions(&webmentionsRequestConfig{
		sourcelike: "example.xyz",
	})
	require.NoError(t, err)
	assert.Len(t, mentions, 0)

	count, err := app.db.countWebmentions(&webmentionsRequestConfig{
		sourcelike: "example.net",
	})
	require.NoError(t, err)
	assert.Equal(t, 1, count)

	exists := app.db.webmentionExists(&mention{Source: "Https://Example.net/test", Target: "Https://Example.com/TÄst"})
	assert.True(t, exists)

	mentions = app.getWebmentionsByAddress("https://example.com/täst")
	assert.Len(t, mentions, 0)

	mentions = app.getWebmentionsByAddress("")
	assert.Len(t, mentions, 0)

	mentions, err = app.getWebmentions(&webmentionsRequestConfig{
		sourcelike: "example.net",
	})
	require.NoError(t, err)
	if assert.Len(t, mentions, 1) {
		_ = app.db.approveWebmentionID(mentions[0].ID)
	}

	mentions = app.getWebmentionsByAddress("https://example.com/täst")
	assert.Len(t, mentions, 1)

	mentions = app.getWebmentionsByAddress("https://example.com/t%C3%A4st")
	assert.Len(t, mentions, 1)

	err = app.db.deleteWebmention(&mention{
		Source: "https://example.net/test",
		Target: "https://example.com/T%C3%84ST",
	})
	assert.NoError(t, err)

	mentions = app.getWebmentionsByAddress("https://example.com/täst")
	assert.Len(t, mentions, 0)

}

func Test_webmentionTargetChange(t *testing.T) {
	app := &goBlog{cfg: createDefaultTestConfig(t)}
	require.NoError(t, app.initConfig(false))
	m := &mention{Source: "https://example.net/post", Target: "https://example.com/old%252Fpost"}
	require.NoError(t, app.db.insertWebmention(m, webmentionStatusApproved))
	m.Target = "https://example.com/old%2Fpost"
	mentions := app.getWebmentionsByAddress(m.Target)
	require.Len(t, mentions, 1)
	assert.Equal(t, "https://example.com/old%2fpost", mentions[0].Target)
	m.NewTarget = "https://example.com/T%C3%84ST"
	require.NoError(t, app.db.updateWebmention(m, webmentionStatusApproved))
	assert.Empty(t, app.getWebmentionsByAddress(m.Target))
	assert.Len(t, app.getWebmentionsByAddress("https://example.com/täst"), 1)
}

func BenchmarkWebmentionInsert(b *testing.B) {
	app := &goBlog{cfg: createDefaultTestConfig(b)}
	require.NoError(b, app.initConfig(false))
	m := &mention{Target: "https://example.com/T%C3%84ST"}
	i := 0
	for b.Loop() {
		i++
		m.Source = "https://example.org/" + strconv.Itoa(i)
		if err := app.db.insertWebmention(m, webmentionStatusApproved); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkWebmentionTarget(b *testing.B) {
	app := &goBlog{cfg: createDefaultTestConfig(b)}
	require.NoError(b, app.initConfig(false))
	_, err := app.db.Exec(`with recursive ids(i) as (
		select 1 union all select i+1 from ids where i < 5000
	) insert into webmentions(source, target, target_key, created, status, title, content, author)
	select 'https://example.org/' || i, 'https://example.com/post/' || i, 'https://example.com/post/' || i, i, 'approved', '', '', '' from ids`)
	require.NoError(b, err)
	var mentions []*mention
	for b.Loop() {
		mentions = app.getWebmentionsByAddress("https://example.com/Post/42")
	}
	require.Len(b, mentions, 1)
}

func Test_webmentionURLSanitization(t *testing.T) {
	app := &goBlog{
		cfg: createDefaultTestConfig(t),
	}
	app.cfg.Server.PublicAddress = "https://example.com"

	_ = app.initConfig(false)

	// A URL stored by an older version is sanitized on read and falls back to the source.
	_ = app.db.insertWebmention(&mention{
		Source:  "https://example.net/test",
		Target:  "https://example.com/test",
		URL:     "javascript:alert(1)",
		Created: time.Now().Unix(),
	}, webmentionStatusVerified)

	mentions, err := app.getWebmentions(&webmentionsRequestConfig{
		sourcelike: "example.net",
	})
	require.NoError(t, err)
	require.Len(t, mentions, 1)
	assert.Equal(t, "https://example.net/test", mentions[0].URL)

	// Dangerous schemes are rejected when receiving webmentions.
	r := httptest.NewRequest(http.MethodPost, "/webmention", strings.NewReader(url.Values{
		"source": {"javascript:alert(1)"},
		"target": {"https://example.com/test"},
	}.Encode()))
	r.Header.Set("Content-Type", contenttype.WWWForm)
	w := httptest.NewRecorder()

	app.handleWebmention(w, r)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}
