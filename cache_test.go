package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.goblog.app/app/pkgs/bodylimit"
	cpkg "go.goblog.app/app/pkgs/cache"
)

func Benchmark_cacheItem_cost(b *testing.B) {
	ci := &cacheItem{
		eTag: "abc",
		code: 200,
		header: http.Header{
			"Content-Type": []string{"text/html"},
		},
		body: []byte("<html>abcdefghijklmnopqrstuvwxyz</html>"),
	}
	b.RunParallel(func(p *testing.PB) {
		for p.Next() {
			ci.cost()
		}
	})
}

func Test_cacheItem_cost(t *testing.T) {
	ci := &cacheItem{
		header: http.Header{
			"Content-Type": []string{"text/html"},
		},
		body: []byte("<html>abcdefghijklmnopqrstuvwxyz</html>"),
		eTag: "abc",
	}
	bodyLen := int64(len(ci.body))
	assert.Equal(t, int64(39), bodyLen)
	eTagLen := int64(len(ci.eTag))
	assert.Equal(t, int64(3), eTagLen)
	assert.Greater(t, ci.cost(), bodyLen+eTagLen)
}

func Benchmark_cacheKey(b *testing.B) {
	req := httptest.NewRequest(http.MethodGet, "/abc?abc=def&hij=klm", nil)
	b.RunParallel(func(p *testing.PB) {
		for p.Next() {
			generateCacheKey(req)
		}
	})
}

func Benchmark_cacheKey_noQuery(b *testing.B) {
	req := httptest.NewRequest(http.MethodGet, "/posts/hello-world", nil)
	b.RunParallel(func(p *testing.PB) {
		for p.Next() {
			generateCacheKey(req)
		}
	})
}

func Test_isCacheable(t *testing.T) {
	assert.True(t, isCacheable(httptest.NewRequest(http.MethodGet, "/post", nil)))
	assert.True(t, isCacheable(httptest.NewRequest(http.MethodHead, "/post?foo=bar", nil)))
	assert.False(t, isCacheable(httptest.NewRequest(http.MethodPost, "/post", nil)))
	assert.False(t, isCacheable(httptest.NewRequest(http.MethodGet, "/post?cache=0", nil)))
	assert.False(t, isCacheable(httptest.NewRequest(http.MethodGet, "/post?cache=false", nil)))
	assert.False(t, isCacheable(httptest.NewRequest(http.MethodGet, "/post?%63ache=0", nil)))
}

func Test_isCacheable_queryPreCheck(t *testing.T) {
	// isCacheable skips parsing the query string when it cannot contain the
	// cache parameter. Ensure the fast path always agrees with parsing.
	queries := []string{
		"", "foo=bar", "cache", "cache=", "cache=0", "cache=false", "cache=1",
		"%63ache=0", "c%61che=false", "ca%63he=0", "%63%61%63%68%65=0",
		"cache=%30", "cache=%66alse", "x=1&cache=0", "cache=0&x=1",
		"x=%63&cache=0", "cache=0;x=1", "cache=%zz", "CACHE=0",
		"ncache=0", "cachex=0", "x=cache=0",
	}
	for _, q := range queries {
		r := httptest.NewRequest(http.MethodGet, "/post?"+q, nil)
		cacheParam := r.URL.Query().Get("cache")
		want := cacheParam != "0" && cacheParam != "false"
		assert.Equal(t, want, isCacheable(r), "query %q", q)
	}
}

func Benchmark_cache_getCache(b *testing.B) {
	c := &cache{}
	c.c = cpkg.New[string, *cacheItem](time.Minute, 10*bodylimit.MB)
	req := httptest.NewRequest(http.MethodGet, "/abc?abc=def&hij=klm", nil)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "abcdefghijklmnopqrstuvwxyz")
		_, _ = w.Write([]byte("abcdefghijklmnopqrstuvwxyz"))
	})
	baseWriter := httptest.NewRecorder()
	for i := 0; b.Loop(); i++ {
		c.getOrCreateCache(c.generation.Load(), strconv.Itoa(i), baseWriter, handler, req)
	}
}

type cacheTestUnwrapWriter struct {
	http.ResponseWriter
}

func (w *cacheTestUnwrapWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func TestCacheMiddlewareNestedSameKeyDoesNotDeadlock(t *testing.T) {
	for _, tc := range []struct {
		name    string
		wrapped bool
	}{
		{name: "direct"},
		{name: "wrapped writer", wrapped: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := &goBlog{cfg: createDefaultTestConfig(t)}
			inner := app.CacheMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(w, "ok")
			}))
			var next http.Handler = inner
			if tc.wrapped {
				next = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					inner.ServeHTTP(&cacheTestUnwrapWriter{ResponseWriter: w}, r)
				})
			}
			handler := app.CacheMiddleware(publicCache(next))
			t.Cleanup(func() { app.cache.c.Close() })

			serve := func() string {
				rec := httptest.NewRecorder()
				done := make(chan struct{})
				go func() {
					handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/page", nil))
					close(done)
				}()
				select {
				case <-done:
				case <-time.After(2 * time.Second):
					t.Fatal("nested CacheMiddleware deadlocked on the same cache key")
				}
				return rec.Body.String()
			}

			assert.Equal(t, "ok", serve())
			assert.Equal(t, "ok", serve())
		})
	}
}

func TestCachePurgeDuringRender(t *testing.T) {
	app := &goBlog{cfg: createDefaultTestConfig(t)}
	started, resume := make(chan struct{}), make(chan struct{})
	handler := app.CacheMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Version") == "old" {
			close(started)
			<-resume
		}
		_, _ = io.WriteString(w, r.Header.Get("Version"))
	}))
	defer app.cache.c.Close()
	get := func(version string) string {
		req := httptest.NewRequest(http.MethodGet, "/page", nil)
		req.Header.Set("Version", version)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec.Body.String()
	}
	old := make(chan string, 1)
	go func() { old <- get("old") }()
	<-started
	app.purgeCache()
	fresh := make(chan string, 1)
	go func() { fresh <- get("fresh") }()
	select {
	case result := <-fresh:
		assert.Equal(t, "fresh", result)
	case <-time.After(5 * time.Second):
		t.Error("new request blocked on pre-purge render")
	}
	close(resume)
	require.Equal(t, "old", <-old)
	require.Equal(t, "fresh", get("unexpected miss"))
}

func Test_cache_purge_nil(t *testing.T) {
	var c *cache = nil
	c.purge()

	c = &cache{c: nil}
	c.purge()
}

func TestPurgeCacheRunsConfiguredHookWithCacheDisabled(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "cache-cleared")
	t.Setenv("GOBLOG_TEST_CACHE_HOOK_MARKER", marker)
	configPath := filepath.Join(dir, "config.yml")
	require.NoError(t, os.WriteFile(configPath, []byte(`
cache:
  enable: false
hooks:
  shell: /bin/sh
  clearcache:
    - 'printf cleared > "$GOBLOG_TEST_CACHE_HOOK_MARKER"'
`), 0600))

	app := &goBlog{}
	require.NoError(t, app.loadConfigFile(configPath))
	app.purgeCache()

	assert.Nil(t, app.cache)
	require.Eventually(t, func() bool {
		data, err := os.ReadFile(marker)
		return err == nil && string(data) == "cleared"
	}, 5*time.Second, 10*time.Millisecond)
}

func Test_etagMatches(t *testing.T) {
	const eTag = `"abc123"`
	for _, tc := range []struct {
		name        string
		ifNoneMatch []string
		want        bool
	}{
		{name: "none", ifNoneMatch: nil, want: false},
		{name: "empty", ifNoneMatch: []string{""}, want: false},
		{name: "single", ifNoneMatch: []string{eTag}, want: true},
		{name: "weak", ifNoneMatch: []string{"W/" + eTag}, want: true},
		{name: "different", ifNoneMatch: []string{`"xyz789"`}, want: false},
		{name: "list", ifNoneMatch: []string{`"xyz789", "abc123"`}, want: true},
		{name: "multiple headers", ifNoneMatch: []string{`"xyz789"`, eTag}, want: true},
		{name: "star", ifNoneMatch: []string{"*"}, want: true},
		{name: "whitespace", ifNoneMatch: []string{" " + eTag + " "}, want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, etagMatches(tc.ifNoneMatch, eTag))
		})
	}
}

func TestCachedResponsePreservesCacheRestrictions(t *testing.T) {
	app := &goBlog{}
	req := httptest.NewRequest(http.MethodGet, "/public", nil)
	req = req.WithContext(context.WithValue(req.Context(), publicCacheKey, true))
	for _, tc := range []struct {
		name   string
		header http.Header
	}{
		{name: "private", header: http.Header{cacheControl: {"private, max-age=0"}}},
		{name: "no-store", header: http.Header{cacheControl: {"max-age=0", "No-Store"}}},
		{name: "cookie", header: http.Header{"Set-Cookie": {"session=probe"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.header.Set(contentType, "text/html")
			assert.False(t, canStoreResponse(tc.header))
			res := httptest.NewRecorder()
			app.serveCachedResponse(res, req, &cacheItem{code: http.StatusOK, header: tc.header})
			assert.Equal(t, tc.header.Values(cacheControl), res.Header().Values(cacheControl))
			assert.Empty(t, res.Header().Get(cdnCacheableHeader))
			assert.Equal(t, tc.header.Values("Set-Cookie"), res.Header().Values("Set-Cookie"))
		})
	}
}
