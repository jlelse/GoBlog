package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestSearchFeedPath(t *testing.T) {
	blog := createDefaultBlog()
	blog.Search = &configSearch{Enabled: true}
	app := seoTestApp(t, map[string]*configBlog{"default": blog})
	for _, path := range []string{"/search/river%5C.atom", "/search/river", "/search/!!!.rss"} {
		rec := httptest.NewRecorder()
		app.d.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		assert.Equal(t, http.StatusBadRequest, rec.Code, path)
	}
	path := "/search/" + searchEncode("river")
	rec := httptest.NewRecorder()
	app.d.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/search?q=river", nil))
	assert.Equal(t, path, rec.Header().Get("Location"))
	rec = httptest.NewRecorder()
	app.d.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path+".atom", nil))
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), path)
}

func BenchmarkSearchQuery(b *testing.B) {
	encoded := searchEncode("walking along the river")
	b.ReportAllocs()
	for b.Loop() {
		searchQuery(encoded)
	}
}

func Test_searchEncoding(t *testing.T) {

	testString := "test"

	assert.Equal(t, testString, searchDecode(searchEncode(testString)))
	for _, encoded := range []string{"dGVzdA==", "dGVz\r\ndA==", searchEncode(" test ")} {
		canonical, query := searchQuery(encoded)
		assert.Equal(t, "dGVzdA==", canonical)
		assert.Equal(t, testString, query)
	}
	assert.Empty(t, searchDecode("dGVzdB=="))

	// HTML characters in queries are kept
	encoded := searchEncode("a<b")
	canonical, query := searchQuery(encoded)
	assert.Equal(t, encoded, canonical)
	assert.Equal(t, "a<b", query)
}
