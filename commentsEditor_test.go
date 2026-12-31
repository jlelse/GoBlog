package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/gophertools/requests/v2"
	"github.com/spf13/cast"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.goblog.app/app/pkgs/contenttype"
	"golang.org/x/net/html"
)

func Test_commentsEditor(t *testing.T) {

	app := &goBlog{
		cfg: createDefaultTestConfig(t),
	}
	app.cfg.Server.PublicAddress = "https://example.com"

	err := app.initConfig(false)
	require.NoError(t, err)
	require.NoError(t, err)

	bc := app.cfg.Blogs[app.cfg.DefaultBlog]

	addr, _, err := app.createComment(bc, "https://example.com/abc", "Test", "Name", "https://example.org", "")
	require.NoError(t, err)

	splittedAddr := strings.Split(addr, "/")
	id := cast.ToInt(splittedAddr[len(splittedAddr)-1])

	comments, err := app.db.getComments(&commentsRequestConfig{id: id})
	require.NoError(t, err)
	require.Len(t, comments, 1)

	comment := comments[0]

	assert.Equal(t, "/abc", comment.Target)
	assert.Equal(t, "Test", comment.Comment)
	assert.Equal(t, "Name", comment.Name)
	assert.Equal(t, "https://example.org", comment.Website)

	handlerClient := newHandlerClient(http.HandlerFunc(app.serveCommentsEditor))

	requests.URL("https://example.com/comment/edit").
		Method(http.MethodPost).
		ParamInt("id", id).
		Param("name", "Edited name").
		Param("comment", "Edited comment").
		Param("website", "").
		Client(handlerClient).
		Fetch(context.Background())

	comments, err = app.db.getComments(&commentsRequestConfig{id: id})
	require.NoError(t, err)
	require.Len(t, comments, 1)

	comment = comments[0]

	assert.Equal(t, "/abc", comment.Target)
	assert.Equal(t, "Edited comment", comment.Comment)
	assert.Equal(t, "Edited name", comment.Name)
	assert.Equal(t, "", comment.Website)

}

func Test_commentsEditorNormalizesInput(t *testing.T) {
	app := &goBlog{
		cfg: createDefaultTestConfig(t),
	}
	app.cfg.Server.PublicAddress = "https://example.com"
	require.NoError(t, app.initConfig(false))
	require.NoError(t, app.initTemplateStrings())

	bc := app.cfg.Blogs[app.cfg.DefaultBlog]
	addr, _, err := app.createComment(bc, "https://example.com/abc", "Test", "Name", "", "")
	require.NoError(t, err)
	splitAddr := strings.Split(addr, "/")
	id := cast.ToInt(splitAddr[len(splitAddr)-1])

	form := url.Values{}
	form.Add("id", strconv.Itoa(id))
	form.Add("name", "<i>Edited name</i>")
	form.Add("website", "javascript:alert(1)")
	form.Add("comment", "<b>bold</b> &lt;img src=x onerror=alert(1)&gt;\r\nsecond line")
	post := func(t *testing.T) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, commentPath+commentEditSubPath, strings.NewReader(form.Encode()))
		req.Header.Add(contentType, contenttype.WWWForm)
		rec := httptest.NewRecorder()
		app.serveCommentsEditor(rec, req)
		return rec
	}
	require.Equal(t, http.StatusFound, post(t).Code)

	// Fields are stored as entered (plain text), unsafe websites are dropped
	comments, err := app.db.getComments(&commentsRequestConfig{id: id})
	require.NoError(t, err)
	require.Len(t, comments, 1)
	const storedComment = "<b>bold</b> &lt;img src=x onerror=alert(1)&gt;\nsecond line"
	assert.Equal(t, storedComment, comments[0].Comment)
	assert.Equal(t, "<i>Edited name</i>", comments[0].Name)
	assert.Equal(t, "", comments[0].Website)

	// Edit form renders the stored plain text into the textarea
	mux := chi.NewMux()
	mux.Use(middleware.WithValue(blogKey, app.cfg.DefaultBlog))
	mux.Get(commentPath+commentEditSubPath, app.serveCommentsEditor)
	mux.Get("/comment/{id}", app.serveComment)
	req := httptest.NewRequest(http.MethodGet, "/comment/edit?id="+strconv.Itoa(id), nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	assert.NotContains(t, body, "<b>bold")
	assert.Contains(t, body, "&lt;b&gt;bold&lt;/b&gt; &amp;lt;img src=x onerror=alert(1)&amp;gt;\nsecond line")

	// Public comment page escapes comment and name
	req = httptest.NewRequest(http.MethodGet, "/comment/"+strconv.Itoa(id), nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	body = rec.Body.String()
	assert.NotContains(t, body, "<b>bold")
	assert.NotContains(t, body, "<i>Edited name")
	assert.Contains(t, body, "&lt;i>Edited name&lt;/i>")

	// Edit form renders the stored name as an escaped input value
	req = httptest.NewRequest(http.MethodGet, "/comment/edit?id="+strconv.Itoa(id), nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	doc, err := html.Parse(rec.Body)
	require.NoError(t, err)
	var nameValue string
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "input" {
			var fieldName, fieldValue string
			for _, attr := range n.Attr {
				switch attr.Key {
				case "name":
					fieldName = attr.Val
				case "value":
					fieldValue = attr.Val
				}
			}
			if fieldName == "name" {
				nameValue = fieldValue
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	assert.Equal(t, "<i>Edited name</i>", nameValue)

	// Empty comments are rejected and keep the stored comment
	form.Set("comment", " \r\n ")
	assert.Equal(t, http.StatusBadRequest, post(t).Code)
	comments, err = app.db.getComments(&commentsRequestConfig{id: id})
	require.NoError(t, err)
	require.Len(t, comments, 1)
	assert.Equal(t, storedComment, comments[0].Comment)

	// Missing names fall back to Anonymous
	form.Set("comment", storedComment)
	form.Set("name", "")
	require.Equal(t, http.StatusFound, post(t).Code)
	comments, err = app.db.getComments(&commentsRequestConfig{id: id})
	require.NoError(t, err)
	require.Len(t, comments, 1)
	assert.Equal(t, "Anonymous", comments[0].Name)
}

func Test_apCreateReplyComment(t *testing.T) {
	app := &goBlog{
		cfg: createDefaultTestConfig(t),
	}
	app.cfg.Server.PublicAddress = "https://example.com"
	require.NoError(t, app.initConfig(false))

	bc := app.cfg.Blogs[app.cfg.DefaultBlog]
	add := func(t *testing.T, content, actorName, uri string) *comment {
		t.Helper()
		app.createAPReplyComment(bc, "https://example.com/abc", content, actorName, "https://example.org/", uri)
		comments, err := app.db.getComments(&commentsRequestConfig{})
		require.NoError(t, err)
		for _, c := range comments {
			if c.Original == uri {
				return c
			}
		}
		t.Fatalf("comment with original %s not found", uri)
		return nil
	}

	// HTML content is converted to plain text, the plain text author name is kept
	comment := add(t, `<p>Hi <a href="https://example.org/">@me</a> &amp; friends</p>`, " Alice ", "https://example.org/note/1")
	assert.Equal(t, "Hi @me & friends", comment.Comment)
	assert.Equal(t, "Alice", comment.Name)
	assert.Equal(t, "https://example.org/", comment.Website)

	// Code blocks are kept in comments
	comment = add(t, `<p>My config:</p><pre><code>port: 8080</code></pre>`, "Bob", "https://example.org/note/2")
	assert.Equal(t, "My config:\n\nport: 8080", comment.Comment)

	// Replies that only contain a code block are stored as well
	comment = add(t, `<pre><code>func main() {}</code></pre>`, "Carol", "https://example.org/note/3")
	assert.Equal(t, "func main() {}", comment.Comment)

	// Author names are plain text and not cleaned as HTML
	comment = add(t, `<p>Hi</p>`, "A &copy=1", "https://example.org/note/4")
	assert.Equal(t, "A &copy=1", comment.Name)
}
