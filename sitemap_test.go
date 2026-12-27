package main

import (
	"context"
	"encoding/xml"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gophertools/requests/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_sitemap(t *testing.T) {
	var err error

	app := &goBlog{
		cfg: createDefaultTestConfig(t),
	}

	_ = app.initConfig(false)

	app.d = app.buildRouter()

	err = app.createPost(&post{
		Path:      "/testpost",
		Section:   "posts",
		Status:    "published",
		Published: "2020-10-15T10:00:00Z",
		Parameters: map[string][]string{
			"title": {"Test Post"},
			"tags":  {"Test"},
		},
		Content: "Test Content",
	})
	require.NoError(t, err)

	client := newHandlerClient(app.d)

	var resString string

	err = requests.
		URL("http://localhost:8080/sitemap.xml").
		CheckStatus(http.StatusOK).
		ToString(&resString).
		Client(client).Fetch(context.Background())
	require.NoError(t, err)

	assert.Contains(t, resString, "http://localhost:8080/sitemap-blog-posts.xml")
	assert.Contains(t, resString, "http://localhost:8080/sitemap-blog-features.xml")
	assert.Contains(t, resString, "http://localhost:8080/sitemap-blog-archives.xml")

	err = requests.
		URL("http://localhost:8080/sitemap-blog-posts.xml").
		CheckStatus(http.StatusOK).
		ToString(&resString).
		Client(client).Fetch(context.Background())
	require.NoError(t, err)

	assert.Contains(t, resString, "http://localhost:8080/testpost")

	err = requests.
		URL("http://localhost:8080/sitemap-blog-archives.xml").
		CheckStatus(http.StatusOK).
		ToString(&resString).
		Client(client).Fetch(context.Background())
	require.NoError(t, err)

	assert.Contains(t, resString, "http://localhost:8080/tags/test</loc>")

	err = requests.
		URL("http://localhost:8080/sitemap-blog-features.xml").
		CheckStatus(http.StatusOK).
		ToString(&resString).
		Client(client).Fetch(context.Background())
	require.NoError(t, err)

	assert.Contains(t, resString, "http://localhost:8080</loc>")
}

func Test_sitemapSingleLevelIndex(t *testing.T) {
	app := &goBlog{
		cfg: createDefaultTestConfig(t),
	}
	_ = app.initConfig(false)
	app.d = app.buildRouter()

	client := newHandlerClient(app.d)

	var resString string
	err := requests.
		URL("http://localhost:8080/sitemap.xml").
		CheckStatus(http.StatusOK).
		ToString(&resString).
		Client(client).Fetch(context.Background())
	require.NoError(t, err)

	var index struct {
		XMLName  xml.Name
		Sitemaps []struct {
			Loc string `xml:"loc"`
		} `xml:"sitemap"`
	}
	require.NoError(t, xml.Unmarshal([]byte(resString), &index))
	assert.Equal(t, "sitemapindex", index.XMLName.Local)
	require.NotEmpty(t, index.Sitemaps)
	assert.Len(t, index.Sitemaps, 3)

	for _, s := range index.Sitemaps {
		require.NotEqual(t, "http://localhost:8080/sitemap-blog.xml", s.Loc)
		var leaf struct {
			XMLName xml.Name
			URLs    []struct {
				Loc string `xml:"loc"`
			} `xml:"url"`
		}
		var leafString string
		err := requests.
			URL(s.Loc).
			CheckStatus(http.StatusOK).
			ToString(&leafString).
			Client(client).Fetch(context.Background())
		require.NoError(t, err, s.Loc)
		require.NoError(t, xml.Unmarshal([]byte(leafString), &leaf), s.Loc)
		assert.Equal(t, "urlset", leaf.XMLName.Local, "%s should be a sitemap, not a sitemap index", s.Loc)
	}
}

func Test_sitemapBlogRedirect(t *testing.T) {
	app := &goBlog{
		cfg: createDefaultTestConfig(t),
	}
	_ = app.initConfig(false)
	app.d = app.buildRouter()

	client := newHandlerClient(app.d)
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

	res, err := client.Get("http://localhost:8080/sitemap-blog.xml")
	require.NoError(t, err)
	defer func() { _ = res.Body.Close() }()

	assert.Equal(t, http.StatusMovedPermanently, res.StatusCode)
	assert.Equal(t, "http://localhost:8080/sitemap.xml", res.Header.Get("Location"))
}

func Test_sitemapXMLValidity(t *testing.T) {
	app := &goBlog{
		cfg: createDefaultTestConfig(t),
	}
	_ = app.initConfig(false)
	app.d = app.buildRouter()

	err := app.createPost(&post{
		Path:      "/testpost",
		Section:   "posts",
		Status:    "published",
		Published: "2020-10-15T10:00:00Z",
		Content:   "Test Content",
	})
	require.NoError(t, err)

	client := newHandlerClient(app.d)

	sitemapPaths := []string{
		"http://localhost:8080/sitemap.xml",
		"http://localhost:8080/sitemap-blog-features.xml",
		"http://localhost:8080/sitemap-blog-archives.xml",
		"http://localhost:8080/sitemap-blog-posts.xml",
	}

	for _, u := range sitemapPaths {
		var resString string
		err := requests.
			URL(u).
			CheckStatus(http.StatusOK).
			ToString(&resString).
			Client(client).Fetch(context.Background())
		require.NoError(t, err, u)
		assert.Contains(t, resString, "http://www.sitemaps.org/schemas/sitemap/0.9", "missing XML namespace in %s", u)
		assert.Contains(t, resString, `<script xmlns="http://www.w3.org/1999/xhtml"`, "missing sitemap script in %s", u)
	}
}

func Test_sitemapScript(t *testing.T) {
	app := &goBlog{
		cfg: createDefaultTestConfig(t),
	}
	_ = app.initConfig(false)
	require.NoError(t, app.initTemplateAssets())
	app.d = app.buildRouter()

	err := app.createPost(&post{
		Path:      "/testpost",
		Section:   "posts",
		Status:    "published",
		Published: "2020-10-15T10:00:00Z",
		Content:   "Test Content",
	})
	require.NoError(t, err)

	client := newHandlerClient(app.d)

	var resString string
	err = requests.
		URL("http://localhost:8080/sitemap-blog-posts.xml").
		CheckStatus(http.StatusOK).
		ToString(&resString).
		Client(client).Fetch(context.Background())
	require.NoError(t, err)

	var doc struct {
		XMLName xml.Name
		Script  struct {
			Src              string `xml:"src,attr"`
			Defer            string `xml:"defer,attr"`
			Integrity        string `xml:"integrity,attr"`
			DataCSS          string `xml:"data-css,attr"`
			DataCSSIntegrity string `xml:"data-css-integrity,attr"`
		} `xml:"script"`
		URLs []struct {
			Loc string `xml:"loc"`
		} `xml:"url"`
	}
	require.NoError(t, xml.Unmarshal([]byte(resString), &doc))
	assert.Equal(t, "urlset", doc.XMLName.Local)
	assert.NotEmpty(t, doc.Script.Src)
	assert.NotEmpty(t, doc.Script.Integrity)
	assert.NotEmpty(t, doc.Script.DataCSS)
	assert.NotEmpty(t, doc.Script.DataCSSIntegrity, "missing CSS integrity hash")
	assert.NotEmpty(t, doc.URLs)
}

func Test_sitemapFeatures(t *testing.T) {
	app := &goBlog{
		cfg: createDefaultTestConfig(t),
	}
	_ = app.initConfig(false)

	bc := app.cfg.Blogs[app.cfg.DefaultBlog]
	bc.Photos = &configPhotos{Enabled: true}
	bc.Search = &configSearch{Enabled: true}
	bc.BlogStats = &configBlogStats{Enabled: true}
	bc.Map = &configGeoMap{Enabled: true}
	bc.Contact = &configContact{Enabled: true}

	app.d = app.buildRouter()

	client := newHandlerClient(app.d)

	var resString string
	err := requests.
		URL("http://localhost:8080/sitemap-blog-features.xml").
		CheckStatus(http.StatusOK).
		ToString(&resString).
		Client(client).Fetch(context.Background())
	require.NoError(t, err)

	assert.Contains(t, resString, "http://localhost:8080</loc>")
	assert.Contains(t, resString, "http://localhost:8080/photos</loc>")
	assert.NotContains(t, resString, "http://localhost:8080/search</loc>")
	assert.Contains(t, resString, "http://localhost:8080/statistics</loc>")
	assert.Contains(t, resString, "http://localhost:8080/map</loc>")
	assert.Contains(t, resString, "http://localhost:8080/contact</loc>")
}

func Test_sitemapArchivesLastMod(t *testing.T) {
	app := &goBlog{
		cfg: createDefaultTestConfig(t),
	}
	_ = app.initConfig(false)
	app.d = app.buildRouter()

	err := app.createPost(&post{
		Path:      "/testpost",
		Section:   "posts",
		Status:    "published",
		Published: "2020-10-15T10:00:00Z",
		Updated:   "2023-05-20T12:00:00Z",
		Parameters: map[string][]string{
			"title": {"Test Post"},
			"tags":  {"Test"},
		},
		Content: "Test Content",
	})
	require.NoError(t, err)

	for _, p := range []*post{
		{Path: "/older", Status: statusPublished, Published: "2020-01-01T10:00:00Z", Parameters: map[string][]string{"tags": {"test", "Other"}}},
		{Path: "/draft", Status: statusDraft, Published: "2024-01-01T10:00:00Z", Parameters: map[string][]string{"tags": {"Test", "Hidden"}}},
	} {
		require.NoError(t, app.createPost(p))
	}

	client := newHandlerClient(app.d)

	var resString string
	err = requests.
		URL("http://localhost:8080/sitemap-blog-archives.xml").
		CheckStatus(http.StatusOK).
		ToString(&resString).
		Client(client).Fetch(context.Background())
	require.NoError(t, err)

	type sitemapURL struct {
		Loc     string `xml:"loc"`
		LastMod string `xml:"lastmod"`
	}
	type urlSet struct {
		URLs []sitemapURL `xml:"url"`
	}
	var parsed urlSet
	require.NoError(t, xml.Unmarshal([]byte(resString), &parsed))

	urlsByLoc := map[string]string{}
	for _, u := range parsed.URLs {
		urlsByLoc[u.Loc] = u.LastMod
		if u.Loc == "http://localhost:8080/tags/test" {
			got, err := time.Parse(time.RFC3339, u.LastMod)
			require.NoError(t, err)
			assert.True(t, got.Equal(toLocalTime("2023-05-20T12:00:00Z")))
		}
	}
	assert.NotContains(t, urlsByLoc, "http://localhost:8080/tags/hidden")
	other, err := time.Parse(time.RFC3339, urlsByLoc["http://localhost:8080/tags/other"])
	require.NoError(t, err)
	assert.True(t, other.Equal(toLocalTime("2020-01-01T10:00:00Z")))

	// Section, taxonomy value, taxonomy index, and date archives should all
	// carry the latest timestamp from the post.
	expectedTime := toLocalTime("2023-05-20T12:00:00Z")
	for _, loc := range []string{
		"http://localhost:8080/posts",     // Section
		"http://localhost:8080/tags",      // Taxonomy index
		"http://localhost:8080/tags/test", // Taxonomy value
	} {
		lm, ok := urlsByLoc[loc]
		require.True(t, ok, "missing url entry: %s", loc)
		assert.NotEmpty(t, lm, "missing lastmod for: %s", loc)
		got, err := time.Parse(time.RFC3339, lm)
		assert.NoError(t, err, "invalid lastmod for %s: %q", loc, lm)
		assert.True(t, got.Equal(expectedTime), "expected %s lastmod=%s, got %s", loc, expectedTime, got)
	}
}

func Test_sitemapArchivesMultipleSectionsAndTaxonomies(t *testing.T) {
	app := &goBlog{
		cfg: createDefaultTestConfig(t),
	}
	require.NoError(t, app.initConfig(false))
	bc := app.cfg.Blogs[app.cfg.DefaultBlog]
	bc.Sections["notes"] = &configSection{Name: "notes", Title: "Notes"}
	bc.Taxonomies = append(bc.Taxonomies, &configTaxonomy{Name: "series", Title: "Series"})
	app.d = app.buildRouter()

	for _, p := range []*post{
		{Path: "/a", Section: "posts", Status: statusPublished, Visibility: visibilityPublic, Published: "2020-10-15T10:00:00Z", Parameters: map[string][]string{"tags": {"Test", "Other"}, "series": {"S1"}}},
		{Path: "/b", Section: "notes", Status: statusPublished, Visibility: visibilityPublic, Published: "2021-01-02T03:04:05Z", Updated: "2022-06-07T08:09:10Z", Parameters: map[string][]string{"tags": {"test"}, "series": {"S2"}}},
		{Path: "/c", Section: "posts", Status: statusDraft, Visibility: visibilityPublic, Published: "2024-01-01T10:00:00Z", Parameters: map[string][]string{"tags": {"Hidden"}}},
	} {
		require.NoError(t, app.createPost(p))
	}

	client := newHandlerClient(app.d)
	var resString string
	err := requests.
		URL("http://localhost:8080/sitemap-blog-archives.xml").
		CheckStatus(http.StatusOK).
		ToString(&resString).
		Client(client).Fetch(context.Background())
	require.NoError(t, err)

	type sitemapURL struct {
		Loc     string `xml:"loc"`
		LastMod string `xml:"lastmod"`
	}
	type urlSet struct {
		URLs []sitemapURL `xml:"url"`
	}
	var parsed urlSet
	require.NoError(t, xml.Unmarshal([]byte(resString), &parsed))
	urlsByLoc := map[string]string{}
	for _, u := range parsed.URLs {
		urlsByLoc[u.Loc] = u.LastMod
	}

	expected := map[string]string{
		"http://localhost:8080/posts":      "2020-10-15T10:00:00Z",
		"http://localhost:8080/notes":      "2022-06-07T08:09:10Z",
		"http://localhost:8080/tags":       "2022-06-07T08:09:10Z",
		"http://localhost:8080/tags/test":  "2022-06-07T08:09:10Z",
		"http://localhost:8080/tags/other": "2020-10-15T10:00:00Z",
		"http://localhost:8080/series":     "2022-06-07T08:09:10Z",
		"http://localhost:8080/series/s1":  "2020-10-15T10:00:00Z",
		"http://localhost:8080/series/s2":  "2022-06-07T08:09:10Z",
	}
	for loc, want := range expected {
		got, ok := urlsByLoc[loc]
		require.True(t, ok, "missing url entry: %s", loc)
		parsedTime, err := time.Parse(time.RFC3339, got)
		require.NoError(t, err, loc)
		assert.True(t, parsedTime.Equal(toLocalTime(want)), "%s: expected %s, got %s", loc, want, got)
	}
	assert.NotContains(t, urlsByLoc, "http://localhost:8080/tags/hidden")
}

func BenchmarkArchiveSitemap(b *testing.B) {
	app := &goBlog{cfg: createDefaultTestConfig(b)}
	require.NoError(b, app.initConfig(false))
	_, err := app.db.Exec(`with recursive ids(i) as (
		select 1 union all select i+1 from ids where i < 1000
	) insert into posts(path, blog, section, status, visibility, published, content)
	select '/post/' || i, ?, 'posts', 'published', 'public', '2020-10-15T10:00:00Z', 'post' from ids`, app.cfg.DefaultBlog)
	require.NoError(b, err)
	_, err = app.db.Exec(`insert into post_parameters(path, parameter, value)
		select path, 'tags', 'tag' || (rowid % 100) from posts`)
	require.NoError(b, err)
	req := httptest.NewRequestWithContext(b.Context(), "GET", sitemapBlogArchivesPath, nil)
	var rec *httptest.ResponseRecorder
	for b.Loop() {
		rec = httptest.NewRecorder()
		app.serveSitemapBlogArchives(rec, req)
	}
	require.Equal(b, 100, strings.Count(rec.Body.String(), "/tags/tag"), rec.Body.String())
}

func Test_sitemapPostsLastMod(t *testing.T) {
	app := &goBlog{
		cfg: createDefaultTestConfig(t),
	}
	_ = app.initConfig(false)
	app.d = app.buildRouter()

	err := app.createPost(&post{
		Path:      "/testpost",
		Section:   "posts",
		Status:    "published",
		Published: "2020-10-15T10:00:00Z",
		Updated:   "2023-05-20T12:00:00Z",
		Content:   "Test Content",
	})
	require.NoError(t, err)

	client := newHandlerClient(app.d)

	var resString string
	err = requests.
		URL("http://localhost:8080/sitemap-blog-posts.xml").
		CheckStatus(http.StatusOK).
		ToString(&resString).
		Client(client).Fetch(context.Background())
	require.NoError(t, err)

	assert.Contains(t, resString, "http://localhost:8080/testpost")
	assert.Contains(t, resString, "2023-05-20")
}
