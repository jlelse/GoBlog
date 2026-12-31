package main

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/spf13/cast"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.goblog.app/app/pkgs/contenttype"
	"go.goblog.app/app/pkgs/htmlbuilder"
)

func Test_comments(t *testing.T) {
	app := &goBlog{
		cfg: createDefaultTestConfig(t),
	}
	app.cfg.Blogs = map[string]*configBlog{
		"en": {
			Lang: "en",
			Comments: &configComments{
				Enabled: true,
			},
		},
	}
	app.cfg.DefaultBlog = "en"

	err := app.initConfig(false)
	require.NoError(t, err)
	_ = app.initTemplateStrings()

	t.Run("Successful comment", func(t *testing.T) {

		// Create comment

		data := url.Values{}
		data.Add("target", "http://localhost:8080/test")
		data.Add("comment", "This is just a test")
		data.Add("name", "Test name")
		data.Add("website", "https://goblog.app")

		req := httptest.NewRequest(http.MethodPost, commentPath, strings.NewReader(data.Encode()))
		req.Header.Add(contentType, contenttype.WWWForm)
		rec := httptest.NewRecorder()

		app.createCommentFromRequest(rec, req.WithContext(context.WithValue(req.Context(), blogKey, "en")))

		res := rec.Result()
		assert.Equal(t, http.StatusFound, res.StatusCode)
		assert.Equal(t, "/comment/1", res.Header.Get("Location"))
		_ = res.Body.Close()

		// View comment

		mux := chi.NewMux()
		mux.Use(middleware.WithValue(blogKey, "en"))
		mux.Get("/comment/{id}", app.serveComment)

		req = httptest.NewRequest(http.MethodGet, "/comment/1", nil)
		rec = httptest.NewRecorder()

		mux.ServeHTTP(rec, req)

		resBodyStr := rec.Body.String()

		assert.Equal(t, http.StatusOK, rec.Code)
		assert.Contains(t, resBodyStr, "https://goblog.app")
		assert.Contains(t, resBodyStr, "Test name")
		assert.Contains(t, resBodyStr, "This is just a test")
		assert.Contains(t, resBodyStr, "/test")

		// Count comments

		cc, err := app.db.countComments(&commentsRequestConfig{
			limit:  100,
			offset: 0,
		})
		require.NoError(t, err)
		assert.Equal(t, 1, cc)

		// Get comment

		comments, err := app.db.getComments(&commentsRequestConfig{})
		require.NoError(t, err)
		if assert.Len(t, comments, 1) {
			comment := comments[0]
			assert.Equal(t, "https://goblog.app", comment.Website)
			assert.Equal(t, "Test name", comment.Name)
			assert.Equal(t, "This is just a test", comment.Comment)
			assert.Equal(t, "/test", comment.Target)
		}

		// Delete comment

		err = app.db.deleteComment(1)
		require.NoError(t, err)
		cc, err = app.db.countComments(&commentsRequestConfig{})
		require.NoError(t, err)
		assert.Equal(t, 0, cc)

	})

	t.Run("Anonymous comment", func(t *testing.T) {

		// Create comment

		data := url.Values{}
		data.Add("target", "http://localhost:8080/test")
		data.Add("comment", "This is just a test")

		req := httptest.NewRequest(http.MethodPost, commentPath, strings.NewReader(data.Encode()))
		req.Header.Add(contentType, contenttype.WWWForm)
		rec := httptest.NewRecorder()

		app.createCommentFromRequest(rec, req.WithContext(context.WithValue(req.Context(), blogKey, "en")))

		res := rec.Result()
		assert.Equal(t, http.StatusFound, res.StatusCode)
		assert.Equal(t, "/comment/2", res.Header.Get("Location"))
		_ = res.Body.Close()

		// Get comment

		comments, err := app.db.getComments(&commentsRequestConfig{})
		require.NoError(t, err)
		if assert.Len(t, comments, 1) {
			comment := comments[0]
			assert.Equal(t, "/test", comment.Target)
			assert.Equal(t, "This is just a test", comment.Comment)
			assert.Equal(t, "Anonymous", comment.Name)
			assert.Equal(t, "", comment.Website)
		}

		// Delete comment

		err = app.db.deleteComment(2)
		require.NoError(t, err)

	})

	t.Run("Empty comment", func(t *testing.T) {

		data := url.Values{}
		data.Add("target", "http://localhost:8080/test")
		data.Add("comment", "")

		req := httptest.NewRequest(http.MethodPost, commentPath, strings.NewReader(data.Encode()))
		req.Header.Add(contentType, contenttype.WWWForm)
		rec := httptest.NewRecorder()

		app.createCommentFromRequest(rec, req.WithContext(context.WithValue(req.Context(), blogKey, "en")))

		assert.Equal(t, http.StatusBadRequest, rec.Code)

		cc, err := app.db.countComments(&commentsRequestConfig{})
		require.NoError(t, err)
		assert.Equal(t, 0, cc)

	})

}

func Test_commentsMarkupIsEscaped(t *testing.T) {
	app := &goBlog{cfg: createDefaultTestConfig(t)}
	app.cfg.Server.PublicAddress = "https://example.com"
	app.cfg.Blogs = map[string]*configBlog{
		"en": {
			Lang:     "en",
			Comments: &configComments{Enabled: true},
		},
	}
	app.cfg.DefaultBlog = "en"
	require.NoError(t, app.initConfig(false))
	require.NoError(t, app.initTemplateStrings())

	// Submit entity-encoded and literal markup through the comment form
	const commentInput = "a &lt;script&gt;alert(1)&lt;/script&gt;\nb < c & d\n&lt;img src=x onerror=alert(1)&gt;\n<i>italic</i>\r\nend"
	data := url.Values{}
	data.Add("target", "https://example.com/test")
	data.Add("comment", commentInput)
	req := httptest.NewRequest(http.MethodPost, commentPath, strings.NewReader(data.Encode()))
	req.Header.Add(contentType, contenttype.WWWForm)
	rec := httptest.NewRecorder()
	app.createCommentFromRequest(rec, req.WithContext(context.WithValue(req.Context(), blogKey, "en")))
	require.Equal(t, http.StatusFound, rec.Code)

	// Comments are stored as entered, with normalized line endings
	comments, err := app.db.getComments(&commentsRequestConfig{})
	require.NoError(t, err)
	require.Len(t, comments, 1)
	const storedComment = "a &lt;script&gt;alert(1)&lt;/script&gt;\nb < c & d\n&lt;img src=x onerror=alert(1)&gt;\n<i>italic</i>\nend"
	assert.Equal(t, storedComment, comments[0].Comment)
	assert.Equal(t, "Anonymous", comments[0].Name)

	checkEscaped := func(t *testing.T, body string) {
		t.Helper()
		assert.NotContains(t, body, "<script")
		assert.NotContains(t, body, "<img")
		assert.NotContains(t, body, "<i>italic")
		assert.Contains(t, body, "a &amp;lt;script&amp;gt;alert(1)&amp;lt;/script&amp;gt;<br>b &lt; c & d<br>&amp;lt;img src=x onerror=alert(1)&amp;gt;<br>&lt;i>italic&lt;/i><br>end")
	}

	// Public comment page
	mux := chi.NewMux()
	mux.Use(middleware.WithValue(blogKey, "en"))
	mux.Get("/comment/{id}", app.serveComment)
	req = httptest.NewRequest(http.MethodGet, "/comment/1", nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	checkEscaped(t, rec.Body.String())

	// Owner's comment list
	req = httptest.NewRequest(http.MethodGet, commentPath, nil)
	rec = httptest.NewRecorder()
	app.commentsAdmin(rec, req.WithContext(context.WithValue(req.Context(), pathKey, commentPath)))
	require.Equal(t, http.StatusOK, rec.Code)
	checkEscaped(t, rec.Body.String())
}

func Test_commentsEnabled(t *testing.T) {
	app := &goBlog{
		cfg: createDefaultTestConfig(t),
	}
	err := app.initConfig(false)
	require.NoError(t, err)

	assert.False(t, app.commentsEnabledForPost(&post{
		Blog: app.cfg.DefaultBlog,
	}))

	app.cfg.Blogs[app.cfg.DefaultBlog].Comments = &configComments{
		Enabled: true,
	}

	assert.True(t, app.commentsEnabledForPost(&post{
		Blog: app.cfg.DefaultBlog,
	}))
	assert.True(t, app.commentsEnabledForPost(&post{
		Blog: app.cfg.DefaultBlog,
		Parameters: map[string][]string{
			"comments": {"true"},
		},
	}))
	assert.False(t, app.commentsEnabledForPost(&post{
		Blog: app.cfg.DefaultBlog,
		Parameters: map[string][]string{
			"comments": {"false"},
		},
	}))

}

func Test_commentsUpdateByOriginal(t *testing.T) {

	app := &goBlog{
		cfg: createDefaultTestConfig(t),
	}
	app.cfg.Server.PublicAddress = "https://example.com"

	err := app.initConfig(false)
	require.NoError(t, err)
	require.NoError(t, err)

	bc := app.cfg.Blogs[app.cfg.DefaultBlog]

	addr, _, err := app.createComment(bc, "https://example.com/abc", "Test", "Name", "https://example.org", "https://example.org/1")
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
	assert.Equal(t, "https://example.org/1", comment.Original)

	_, _, err = app.createComment(bc, "https://example.com/abc", "Edited comment", "Edited name", "", "https://example.org/1")
	require.NoError(t, err)

	comments, err = app.db.getComments(&commentsRequestConfig{id: id})
	require.NoError(t, err)
	require.Len(t, comments, 1)

	comment = comments[0]

	assert.Equal(t, "/abc", comment.Target)
	assert.Equal(t, "Edited comment", comment.Comment)
	assert.Equal(t, "Edited name", comment.Name)
	assert.Equal(t, "", comment.Website)

}

func Test_commentsURLSanitization(t *testing.T) {
	app := &goBlog{
		cfg: createDefaultTestConfig(t),
	}
	app.cfg.Server.PublicAddress = "https://example.com"

	err := app.initConfig(false)
	require.NoError(t, err)

	bc := app.cfg.Blogs[app.cfg.DefaultBlog]

	_, _, err = app.createComment(bc, "https://example.com/abc", "Test", "Name", "javascript:alert(1)", "javascript:alert(1)")
	require.NoError(t, err)

	comments, err := app.db.getComments(&commentsRequestConfig{})
	require.NoError(t, err)
	require.Len(t, comments, 1)
	assert.Empty(t, comments[0].Website)
	assert.Empty(t, comments[0].Original)

	// Dangerous values stored by older versions are sanitized when reading.
	_, err = app.db.Exec(
		"insert into comments (target, comment, name, website, original) values (@target, @comment, @name, @website, @original)",
		sql.Named("target", "/legacy"),
		sql.Named("comment", "Legacy"),
		sql.Named("name", "Name"),
		sql.Named("website", "data:text/html,<script>alert(1)</script>"),
		sql.Named("original", "javascript:alert(1)"),
	)
	require.NoError(t, err)

	comments, err = app.db.getComments(&commentsRequestConfig{target: "/legacy"})
	require.NoError(t, err)
	require.Len(t, comments, 1)
	assert.Empty(t, comments[0].Website)
	assert.Empty(t, comments[0].Original)
}

func Test_normalizeCommentFields(t *testing.T) {
	tests := []struct {
		name                               string
		comment, userName, website         string
		wantComment, wantName, wantWebsite string
		wantErr                            bool
	}{
		{name: "Plain", comment: " hello ", userName: " Alice ", website: "https://example.org/ ", wantComment: "hello", wantName: "Alice", wantWebsite: "https://example.org/"},
		{name: "Line endings", comment: "a\r\nb\rc\n", wantComment: "a\nb\nc", wantName: "Anonymous"},
		{name: "Markup is kept", comment: "<b>bold</b> &lt;i&gt;", wantComment: "<b>bold</b> &lt;i&gt;", wantName: "Anonymous"},
		{name: "Invalid website", comment: "hi", userName: "Alice", website: "javascript:alert(1)", wantComment: "hi", wantName: "Alice"},
		{name: "Empty comment", comment: " \r\n ", wantErr: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			comment, name, website, err := normalizeCommentFields(test.comment, test.userName, test.website)
			if test.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, test.wantComment, comment)
			assert.Equal(t, test.wantName, name)
			assert.Equal(t, test.wantWebsite, website)
		})
	}
}

func Test_commentsLegacyMarkupRenderedEscaped(t *testing.T) {
	app := &goBlog{cfg: createDefaultTestConfig(t)}
	app.cfg.Server.PublicAddress = "https://example.com"
	require.NoError(t, app.initConfig(false))
	require.NoError(t, app.initTemplateStrings())

	// Comments stored before the fix can contain literal markup and CRLF line endings
	_, err := app.db.Exec(
		"insert into comments (target, comment, name, website, original) values (?, ?, ?, ?, ?)",
		"/legacy", "Hello\r\n<img src=x onerror=alert(1)>\r\n<b>bold</b>", "<i>Mallory</i>", "", "",
	)
	require.NoError(t, err)
	comments, err := app.db.getComments(&commentsRequestConfig{target: "/legacy"})
	require.NoError(t, err)
	require.Len(t, comments, 1)

	mux := chi.NewMux()
	mux.Use(middleware.WithValue(blogKey, app.cfg.DefaultBlog))
	mux.Get("/comment/{id}", app.serveComment)
	req := httptest.NewRequest(http.MethodGet, "/comment/"+strconv.Itoa(comments[0].ID), nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	assert.NotContains(t, body, "<img")
	assert.NotContains(t, body, "<b>bold")
	assert.NotContains(t, body, "<i>Mallory")
	assert.Contains(t, body, "Hello<br>&lt;img src=x onerror=alert(1)><br>&lt;b>bold&lt;/b>")
	assert.Contains(t, body, "&lt;i>Mallory&lt;/i>")
}

func Test_writeCommentText(t *testing.T) {
	tests := []struct {
		name string
		text string
		want string
	}{
		{"Empty", "", ""},
		{"Single line", "a", "a"},
		{"Multiple lines", "a\nb", "a<br>b"},
		{"CRLF", "a\r\nb", "a<br>b"},
		{"CR", "a\rb", "a<br>b"},
		{"Trailing newline", "a\n", "a<br>"},
		{"Only newline", "\n", "<br>"},
		{"Escaped", "<b>&\"'", "&lt;b&gt;&amp;&#34;&#39;"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			b := &strings.Builder{}
			hb := htmlbuilder.NewHTMLBuilder(b)
			writeCommentText(hb, test.text)
			assert.Equal(t, test.want, b.String())
		})
	}
}
