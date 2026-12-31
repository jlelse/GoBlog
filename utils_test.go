package main

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.goblog.app/app/pkgs/builderpool"
	"go.goblog.app/app/pkgs/contenttype"
)

func Test_urlize(t *testing.T) {
	assert.Equal(t, "bc-ef", urlize("äbc ef"))
	assert.Equal(t, "this-is-a-test", urlize("This Is A Test"))
}

func Fuzz_urlize(f *testing.F) {
	f.Add("Test")
	f.Fuzz(func(t *testing.T, str string) {
		out := urlize(str)
		if out == "" {
			t.Error("Empty output")
		}
	})
}

func Benchmark_urlize(b *testing.B) {
	for b.Loop() {
		urlize("äbc ef")
	}
}

func Test_sortedStrings(t *testing.T) {
	assert.Equal(t, []string{"a", "b", "c"}, sortedStrings([]string{"a", "c", "b"}))
	assert.Equal(t, []string{"b", "C", "d", "ä"}, sortedStrings([]string{"d", "C", "b", "ä"}))
}

func Test_rawQueryMayContain(t *testing.T) {
	assert.False(t, rawQueryMayContain(httptest.NewRequest(http.MethodGet, "/post", nil), "p:"))
	assert.True(t, rawQueryMayContain(httptest.NewRequest(http.MethodGet, "/post?p:x=1", nil), "p:"))
	assert.True(t, rawQueryMayContain(httptest.NewRequest(http.MethodGet, "/post?%70:x=1", nil), "p:"))
	assert.True(t, rawQueryMayContain(httptest.NewRequest(http.MethodGet, "/post?foo=%20", nil), "p:"))
}

func Test_respondWithMinified(t *testing.T) {
	app := &goBlog{}
	rec := httptest.NewRecorder()
	app.respondWithMinified(rec, httptest.NewRequest(http.MethodGet, "/feed", nil), contenttype.JSON, contenttype.JSONUTF8, func(w io.Writer) error {
		_, err := io.WriteString(w, `{ "a" : 1 }`)
		return err
	})
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, contenttype.JSONUTF8, rec.Header().Get(contentType))
	assert.Equal(t, `{"a":1}`, rec.Body.String())
}

func Test_respondWithMinifiedWriteError(t *testing.T) {
	app := &goBlog{}
	rec := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/feed", nil)
	r.Header.Set("Accept", "application/json")
	app.respondWithMinified(rec, r, "application/json", "application/json; charset=utf-8", func(io.Writer) error {
		return errors.New("write failed")
	})
	// Nothing was sent before the error, so an error response can be served
	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	assert.Contains(t, rec.Body.String(), "Failed to generate response body")
	assert.NotEqual(t, "application/json; charset=utf-8", rec.Header().Get(contentType))
}

func Test_generateRandomString(t *testing.T) {
	assert.Len(t, randomString(30), 30)
	assert.Len(t, randomString(50), 50)
}

func Test_isAbsoluteURL(t *testing.T) {
	assert.True(t, isAbsoluteURL("http://example.com"))
	assert.True(t, isAbsoluteURL("https://example.com"))
	assert.False(t, isAbsoluteURL("/test"))
}

func Test_isHTTPURL(t *testing.T) {
	assert.True(t, isHTTPURL("http://example.com"))
	assert.True(t, isHTTPURL("https://example.com/path?query=1#fragment"))
	assert.True(t, isHTTPURL("  https://example.com  "))
	assert.False(t, isHTTPURL(""))
	assert.False(t, isHTTPURL("/test"))
	assert.False(t, isHTTPURL("//example.com"))
	assert.False(t, isHTTPURL("https:foo"))
	assert.False(t, isHTTPURL("https:/foo"))
	assert.False(t, isHTTPURL("javascript:alert(1)"))
	assert.False(t, isHTTPURL("JavaScript:alert(1)"))
	assert.False(t, isHTTPURL("data:text/html,<script>alert(1)</script>"))
	assert.False(t, isHTTPURL("http://:8080"))
}

func Test_httpURLOrEmpty(t *testing.T) {
	assert.Equal(t, "https://example.com", httpURLOrEmpty(" https://example.com "))
	assert.Empty(t, httpURLOrEmpty("javascript:alert(1)"))
	assert.Empty(t, httpURLOrEmpty("https:foo"))
}

func Test_wordCount(t *testing.T) {
	assert.Equal(t, 3, wordCount("abc def abc"))
}

func Benchmark_wordCount(b *testing.B) {
	for b.Loop() {
		wordCount("abc def abc")
	}
}

func Test_toLocal(t *testing.T) {
	result, err := toLocal("2023-06-15T10:30:00Z")
	require.NoError(t, err)
	assert.NotEmpty(t, result)
	assert.Contains(t, result, "2023")

	result, err = toLocal("2023-06-15")
	require.NoError(t, err)
	assert.NotEmpty(t, result)

	result, err = toLocal("")
	require.NoError(t, err)
	assert.Empty(t, result)

	_, err = toLocal("not-a-date")
	assert.Error(t, err)
}

func Test_toUTC(t *testing.T) {
	result, err := toUTC("2023-06-15T10:30:00+02:00")
	require.NoError(t, err)
	assert.Equal(t, "2023-06-15T08:30:00Z", result)

	result, err = toUTC("")
	require.NoError(t, err)
	assert.Empty(t, result)
}

func Test_toLocalTime(t *testing.T) {
	result := toLocalTime("2023-06-15T10:30:00Z")
	assert.False(t, result.IsZero())
	assert.Equal(t, 2023, result.Year())

	assert.True(t, toLocalTime("").IsZero())
	assert.True(t, toLocalTime("invalid").IsZero())
}

func Test_charCount(t *testing.T) {
	assert.Equal(t, 4, charCount("  t  e\n  s  t €.☺️"))
}

func Benchmark_charCount(b *testing.B) {
	for b.Loop() {
		charCount("  t  e\n  s  t €.☺️")
	}
}

func Test_allLinksFromHTML(t *testing.T) {
	baseUrl := "https://example.net/post/abc"
	html := `<a href="relative1">Test</a><a href="relative1">Test</a><a href="/relative2">Test</a><a href="https://example.com">Test</a>`
	expected := []string{"https://example.net/post/relative1", "https://example.net/relative2", "https://example.com"}

	result, err := allLinksFromHTML(strings.NewReader(html), baseUrl)
	require.NoError(t, err)
	assert.Equal(t, expected, result)
}

func Test_htmlText(t *testing.T) {
	htmlText := func(s string) string {
		text, _ := htmlText(strings.NewReader(s))
		return text
	}

	// Text without HTML
	assert.Equal(t, "This is a test", htmlText("This is a test"))
	// Text without HTML and Emojis
	assert.Equal(t, "This is a test 😁", htmlText("This is a test 😁"))
	// Text without HTML and quoutes
	assert.Equal(t, "This is a 'test'", htmlText("This is a 'test'"))
	// Text with formatting (like bold or italic)
	assert.Equal(t, "This is a test", htmlText("<b>This is a test</b>"))
	assert.Equal(t, "This is a test", htmlText("<i>This is a test</i>"))
	// Unordered list
	assert.Equal(t, "Test\n\nTest", htmlText(`<ul><li>Test</li><li>Test</li></ul>`))
	// Ordered list
	assert.Equal(t, "1. Test\n\n2. Test", htmlText(`<ol><li>Test</li><li>Test</li></ol>`))
	// Nested unordered list
	assert.Equal(t, "Test\n\nTest\n\nTest", htmlText(`<ul><li>Test</li><li><ul><li>Test</li><li>Test</li></ul></li></ul>`))
	// Headers and paragraphs
	assert.Equal(t, "Test\n\nTest", htmlText(`<h1>Test</h1><p>Test</p>`))
	assert.Equal(t, "Test\n\nTest\n\nTest", htmlText(`<h1>Test</h1><p>Test</p><h2>Test</h2>`))
	// Blockquote
	assert.Equal(t, "Test\n\nBlockqoute content", htmlText(`<p>Test</p><blockquote><p>Blockqoute content</p></blockquote>`))
	// Nested blockquotes
	assert.Equal(t, "Blockqoute content\n\nBlockqoute content", htmlText(`<blockquote><p>Blockqoute content</p><blockquote><p>Blockqoute content</p></blockquote></blockquote>`))
	// Code (should be ignored)
	assert.Equal(t, "Test", htmlText(`<p>Test</p><pre><code>Code content</code></pre>`))
	// Inline code (should not be ignored)
	assert.Equal(t, "Test Code content", htmlText(`<p>Test <code>Code content</code></p>`))
	// Iframe (content should be skipped by bluemonday)
	assert.Equal(t, "Hello", htmlText(`<p>Hello</p><iframe>ignored</iframe>`))
	// Entities
	assert.Equal(t, "A & B < C", htmlText(`<p>A &amp; B &lt; C</p>`))
	// Unclosed paragraphs
	assert.Equal(t, "First\n\nSecond", htmlText(`<p>First<p>Second`))
	// Text outside of block elements is kept
	assert.Equal(t, "Before\n\nBlock\n\nAfter", htmlText(`Before<p>Block</p>After`))
	assert.Equal(t, "Test\n\nAfter", htmlText(`<p>Test</p> After`))
	assert.Equal(t, "Test\n\nAfter", htmlText("<blockquote>Test</blockquote>\nAfter"))
	// Text inside elements with child elements is kept
	assert.Equal(t, "Parent\n\nChild", htmlText(`<ul><li>Parent<ul><li>Child</li></ul></li></ul>`))
	// Whitespace around paragraphs is trimmed
	assert.Equal(t, "see\n\nfor details", htmlText(`see <p> for details`))
	assert.Equal(t, "Test\n\nAfter", htmlText(`<p> Test </p><p></p>After`))
	assert.Equal(t, "First\n\nSecond", htmlText("<p>First</p>\n\n<p>Second</p>"))
	assert.Equal(t, "First\n\nSecond", htmlText("<p>First</p>&nbsp;<p>Second</p>"))
	// Line breaks
	assert.Equal(t, "Hi\nthere", htmlText(`<p>Hi<br>there</p>`))
	assert.Equal(t, "line1\nline2", htmlText(`line1<br>line2`))
	assert.Equal(t, "a\n\nb", htmlText(`<p>a<br><br>b</p>`))
	// Pre blocks are ignored, inline code is kept
	assert.Equal(t, "", htmlText(`<pre><code>Code content</code></pre>`))
}

func Test_cleanHTMLText(t *testing.T) {
	// Inline formatting is stripped
	assert.Equal(t, "Test", cleanHTMLText(`<b>Test</b>`))
	// Entities are decoded
	assert.Equal(t, "A & B < C", cleanHTMLText(`<p>A &amp; B &lt; C</p>`))
	// Code blocks are kept
	assert.Equal(t, "func main() {}", cleanHTMLText(`<pre><code>func main() {}</code></pre>`))
	assert.Equal(t, "My config:\n\nport: 8080", cleanHTMLText(`<p>My config:</p><pre><code>port: 8080</code></pre>`))
}

func Benchmark_htmlText(b *testing.B) {
	sb := builderpool.Get()
	defer builderpool.Put(sb)
	for range 100 {
		sb.WriteString(`<p>Test</p><pre><code>Code content</code></pre>`)
	}
	for b.Loop() {
		htmlText(strings.NewReader(sb.String()))
	}
}

func Test_containsStrings(t *testing.T) {
	assert.True(t, containsStrings("Test", "xx", "es", "st"))
	assert.False(t, containsStrings("Test", "xx", "aa"))
}

func Test_matchTimeDiffLocale(t *testing.T) {
	assert.Equal(t, "en", string(matchTimeDiffLocale("en-US")))
	assert.Equal(t, "en", string(matchTimeDiffLocale("en")))
	assert.Equal(t, "de", string(matchTimeDiffLocale("de")))
	assert.Equal(t, "de", string(matchTimeDiffLocale("de-DE")))
	assert.Equal(t, "de", string(matchTimeDiffLocale("de-AT")))
	assert.Equal(t, "pt", string(matchTimeDiffLocale("pt-BR")))
	assert.Equal(t, "pt", string(matchTimeDiffLocale("pt")))
	// Repeated lookups must hit cache cleanly without locking issues
	assert.Equal(t, "en", string(matchTimeDiffLocale("en-US")))
	assert.Equal(t, "en", string(matchTimeDiffLocale("fr")))
}

func Test_unescapedPath(t *testing.T) {
	assert.Equal(t, "/de/posts/fahrradanhänger", unescapedPath("/de/posts/fahrradanh%C3%A4nger"))
	assert.Equal(t, "/de/posts/fahrradanhänger", unescapedPath("/de/posts/fahrradanhänger"))
}

func Test_lowerUnescaptedPath(t *testing.T) {
	assert.Equal(t, "/de/posts/fahrradanhänger", lowerUnescapedPath("/de/posts/fahrradanh%C3%84nger"))
	assert.Equal(t, "/de/posts/fahrradanhänger", lowerUnescapedPath("/de/posts/fahrradanhÄnger"))
}

func Fuzz_lowerUnescaptedPath(f *testing.F) {
	f.Add("/de/posts/fahrradanh%C3%84nger")
	f.Fuzz(func(t *testing.T, str string) {
		out := lowerUnescapedPath(str)
		if out == "" {
			t.Error("Empty output")
		}
	})
}
