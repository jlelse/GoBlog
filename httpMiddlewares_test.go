package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_noIndexHeader(t *testing.T) {
	h := noIndexHeader(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		// Do nothing
	}))

	req := httptest.NewRequest(http.MethodGet, "http://example.org", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	res := rec.Result()
	_ = res.Body.Close()
	assert.Equal(t, "noindex", res.Header.Get("X-Robots-Tag"))
}

func Test_vectorMapCSP(t *testing.T) {
	app := &goBlog{cfg: createDefaultTestConfig(t)}
	require.NoError(t, app.initConfig(false))
	app.cfg.MapTiles = &configMapTiles{Vector: true}

	csp := newCSPBuilder(app).policy().value
	assert.Contains(t, csp, "base-uri 'none';")
	assert.Contains(t, csp, "form-action 'self'")
	assert.Contains(t, csp, "worker-src 'self'")
	assert.Contains(t, csp, "img-src 'self' data: blob:")
	assert.Contains(t, csp, "'sha256-"+bundleHashes["maplibre/maplibre-gl.js"]+"'")
	assert.NotContains(t, csp, "unsafe-inline")
	assert.NotContains(t, csp, "unsafe-eval")
	assert.NotContains(t, csp, "style-src-attr")
}

func TestFormRedirectPolicy(t *testing.T) {
	app := &goBlog{cfg: createDefaultTestConfig(t)}
	handler := app.securityHeaders(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	policy := app.csp.policy().value
	for _, target := range []string{
		"https://*.example", "https://example.org;script-src", "https://a,b.example",
		"https://[invalid]/", "http://[fe80::1%25eth0]/", "https://dev_host.example",
		"javascript:alert(1)", "org.ex+ample:/callback",
	} {
		rec := httptest.NewRecorder()
		rec.Header().Set(cspHeader, policy)
		app.allowFormRedirects(rec, target)
		assert.Equal(t, policy, rec.Header().Get(cspHeader))
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	app.allowFormRedirects(rec, "https://client.example:8443/callback?query=1", "org.example.reader:/callback")
	assert.Equal(t, "form-action 'self' https://client.example:8443 org.example.reader:; "+app.csp.policy().base, rec.Header().Get(cspHeader))
	assert.Equal(t, policy, app.csp.policy().value)
	assert.Equal(t, "https://xn--bcher-kva.example:8443", formRedirectSource("https://bücher.example:8443/callback").String())
	loopback := formRedirectSource("http://[::1]:8080/callback")
	require.NotNil(t, loopback)
	assert.Equal(t, "http://[::1]:8080", loopback.String())

	rec.Header().Set(cspHeader, "form-action 'none'")
	app.allowFormRedirects(rec, "https://client.example")
	assert.Equal(t, "form-action 'none'", rec.Header().Get(cspHeader))
}

func TestBrowserFormProtection(t *testing.T) {
	blog := createDefaultBlog()
	blog.Comments = &configComments{Enabled: true}
	blog.Contact = &configContact{Enabled: true}
	blog.reactionsEnabled.Store(true)
	app := seoTestApp(t, map[string]*configBlog{"default": blog})
	for _, tc := range []struct{ path, body string }{
		{"/comment", "name=Sam"},
		{"/contact", "name=Sam"},
		{"/-/reactions", "path=/posts/test"},
		{"/editor", ""},
		{oidcLoginPath, ""},
		{"/", "loginaction=login"},
		{"/", "loginaction=restore"},
		{"/comment", "captchaaction=captcha"},
	} {
		for _, header := range []string{"Origin", "Sec-Fetch-Site"} {
			req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			if header == "Origin" {
				req.Header.Set(header, "https://other.example")
			} else {
				req.Header.Set(header, "cross-site")
			}
			rec := httptest.NewRecorder()
			app.d.ServeHTTP(rec, req)
			assert.Equal(t, http.StatusForbidden, rec.Code, "%s %s", tc.path, header)
		}
	}

	req := httptest.NewRequest(http.MethodPost, "https://blog.example/comment", nil)
	req.Header.Set("Origin", "https://blog.example")
	rec := httptest.NewRecorder()
	app.d.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusUnauthorized, rec.Code, "same-origin comments should reach the captcha")
}

func Test_fixHTTPHandler(t *testing.T) {

	var got *http.Request

	h := fixHTTPHandler(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		got = r
	}))

	rec := httptest.NewRecorder()

	req := httptest.NewRequest(http.MethodGet, "http://example.org/übung", nil)
	h.ServeHTTP(rec, req)

	assert.Equal(t, "/übung", got.URL.Path)
	assert.Equal(t, "", got.URL.RawPath)

	req = httptest.NewRequest(http.MethodGet, "http://example.org/%C3%BCbung", nil)
	h.ServeHTTP(rec, req)

	assert.Equal(t, "/übung", got.URL.Path)
	assert.Equal(t, "", got.URL.RawPath)

}

func Test_keepSelectedQueryParams(t *testing.T) {
	var got *http.Request

	h := keepSelectedQueryParams("size")(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		got = r
	}))

	rec := httptest.NewRecorder()

	req := httptest.NewRequest(http.MethodGet, "http://example.org/test?def=1234&size=123&abc=def", nil)
	h.ServeHTTP(rec, req)

	assert.Equal(t, "/test?size=123", got.URL.RequestURI())
}

// newCSPBenchmarkApp creates a goBlog with the given number of fake registered
// assets, backed by a default test configuration.
func newCSPBenchmarkApp(b *testing.B, numAssets int) *goBlog {
	b.Helper()
	app := &goBlog{
		cfg: createDefaultTestConfig(b),
	}
	require.NoError(b, app.initConfig(false))
	app.assetFileNames = make(map[string]string, numAssets)
	app.assetFiles = make(map[string]*assetFile, numAssets)
	for i := range numAssets {
		ext := ".css"
		if i%2 == 0 {
			ext = ".js"
		}
		name := fmt.Sprintf("asset%d%s", i, ext)
		compiledName := fmt.Sprintf("compiled%d%s", i, ext)
		app.assetFileNames[name] = compiledName
		app.assetFiles[compiledName] = &assetFile{contentType: "text/plain", sha256base64: "ZGVhZGJlZWY="}
	}
	return app
}

// cspBenchmarkWriter is a minimal ResponseWriter that only collects headers, so the
// benchmarks measure the middleware rather than recorder bookkeeping.
type cspBenchmarkWriter struct {
	header http.Header
}

func (w *cspBenchmarkWriter) Header() http.Header {
	if w.header == nil {
		w.header = make(http.Header)
	}
	return w.header
}

func (*cspBenchmarkWriter) Write(p []byte) (int, error) { return len(p), nil }

func (*cspBenchmarkWriter) WriteHeader(int) {}

// Benchmark_securityHeaders measures a request through the securityHeaders middleware
// with the CSP cache warm.
func Benchmark_securityHeaders(b *testing.B) {
	app := newCSPBenchmarkApp(b, 50)
	h := app.securityHeaders(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	req := httptest.NewRequest(http.MethodGet, "http://example.org/", nil)
	w := &cspBenchmarkWriter{}

	b.ReportAllocs()
	for b.Loop() {
		h.ServeHTTP(w, req)
	}
}

// Benchmark_securityHeaders_parallel measures concurrent requests through the
// securityHeaders middleware with the CSP cache warm.
func Benchmark_securityHeaders_parallel(b *testing.B) {
	app := newCSPBenchmarkApp(b, 50)
	h := app.securityHeaders(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	req := httptest.NewRequest(http.MethodGet, "http://example.org/", nil)

	b.ReportAllocs()
	// RunParallel doesn't reset the timer like B.Loop does, so exclude the setup.
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		w := &cspBenchmarkWriter{}
		for pb.Next() {
			h.ServeHTTP(w, req)
		}
	})
}

// Benchmark_securityHeaders_rebuild measures requests through the securityHeaders
// middleware when assets change on every request, forcing a CSP rebuild.
func Benchmark_securityHeaders_rebuild(b *testing.B) {
	app := newCSPBenchmarkApp(b, 50)
	h := app.securityHeaders(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	req := httptest.NewRequest(http.MethodGet, "http://example.org/", nil)
	w := &cspBenchmarkWriter{}

	b.ReportAllocs()
	for b.Loop() {
		app.assetVersion.Add(1)
		h.ServeHTTP(w, req)
	}
}
