package main

import (
	"bytes"
	"compress/gzip"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
	"github.com/stretchr/testify/require"
)

const (
	compressionTestPostPath   = "/compression-test-post"
	compressionTestPostMarker = "This post is served with a pre-encoded variant"
)

// newHTTP2TestServer starts GoBlog's production handler with a published post and
// a TLS/HTTP/2 test server.
func newHTTP2TestServer(t *testing.T) (*goBlog, *httptest.Server) {
	t.Helper()
	app := &goBlog{cfg: createDefaultTestConfig(t)}
	app.cfg.DefaultBlog = "en"
	app.cfg.Blogs = map[string]*configBlog{
		"en": {Lang: "en", Sections: map[string]*configSection{"posts": {}}},
	}
	require.NoError(t, app.initConfig(false))
	require.NoError(t, app.initTemplateAssets())
	require.NoError(t, app.initTemplateStrings())
	app.reloadRouter()
	require.NoError(t, app.createPost(&post{
		Path:       compressionTestPostPath,
		Blog:       app.cfg.DefaultBlog,
		Section:    "posts",
		Published:  "2020-10-15T10:00:00Z",
		Status:     statusPublished,
		Visibility: visibilityPublic,
		Content: compressionTestPostMarker + "\n\n" +
			strings.Repeat("A paragraph with **emphasis** and a [link](/).\n\n", 30),
	}))
	server := httptest.NewUnstartedServer(app.serverHandler())
	server.EnableHTTP2 = true
	// Closing the test server can interrupt a background dial; keep that noise out
	// of the test output.
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.StartTLS()
	t.Cleanup(server.Close)
	return app, server
}

func fetchCompressed(client *http.Client, url, encoding string, headers map[string]string) (*http.Response, []byte, error) {
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return nil, nil, err
	}
	if encoding != "" {
		req.Header.Set("Accept-Encoding", encoding)
	}
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, nil, err
	}
	return res, body, nil
}

func decodeBody(encoding string, body []byte) ([]byte, error) {
	switch encoding {
	case "gzip":
		reader, err := gzip.NewReader(bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		defer reader.Close()
		return io.ReadAll(reader)
	case "zstd":
		reader, err := zstd.NewReader(bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		defer reader.Close()
		return io.ReadAll(reader)
	default:
		return body, nil
	}
}

// TestCompressedResponseVariants verifies that cached pages and compiled assets
// serve pre-encoded gzip/zstd bodies that decode to the identity body, with a
// matching Content-Length and a weak ETag, and that conditional and range
// requests still behave.
func TestCompressedResponseVariants(t *testing.T) {
	app, server := newHTTP2TestServer(t)
	client := server.Client()

	assetPath := app.assetFileName("css/styles.css")
	require.NotEmpty(t, assetPath)

	for _, tc := range []struct{ name, path, marker string }{
		{name: "cached_post", path: compressionTestPostPath, marker: compressionTestPostMarker},
		{name: "compiled_asset", path: assetPath},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plainRes, plainBody, err := fetchCompressed(client, server.URL+tc.path, "identity", nil)
			require.NoError(t, err)
			require.Equal(t, http.StatusOK, plainRes.StatusCode)
			require.Empty(t, plainRes.Header.Get("Content-Encoding"))
			if tc.marker != "" {
				require.Contains(t, string(plainBody), tc.marker)
			}

			for _, encoding := range []string{"gzip", "zstd"} {
				res, body, err := fetchCompressed(client, server.URL+tc.path, encoding, nil)
				require.NoError(t, err)
				require.Equal(t, http.StatusOK, res.StatusCode)
				require.Equal(t, encoding, res.Header.Get("Content-Encoding"))
				require.Equal(t, strconv.Itoa(len(body)), res.Header.Get("Content-Length"))
				require.True(t, strings.HasPrefix(res.Header.Get("ETag"), "W/"), "expected weak ETag for %s", encoding)
				decoded, err := decodeBody(encoding, body)
				require.NoError(t, err)
				require.Equal(t, string(plainBody), string(decoded))

				notModified, notModifiedBody, err := fetchCompressed(client, server.URL+tc.path, encoding,
					map[string]string{"If-None-Match": res.Header.Get("ETag")})
				require.NoError(t, err)
				require.Equal(t, http.StatusNotModified, notModified.StatusCode)
				require.Empty(t, notModifiedBody)
				require.Equal(t, res.Header.Get("ETag"), notModified.Header.Get("ETag"))
				require.Empty(t, notModified.Header.Get("Content-Length"))

				rangeRes, rangeBody, err := fetchCompressed(client, server.URL+tc.path, encoding,
					map[string]string{"Range": "bytes=0-9"})
				require.NoError(t, err)
				require.Empty(t, rangeRes.Header.Get("Content-Encoding"))
				require.NotEmpty(t, rangeBody)
			}
		})
	}
}

// TestConcurrentRequests serves 1024 simultaneous requests over HTTP/2, mixing
// the cached post and the compiled asset with identity, gzip and zstd clients,
// and checks every response.
func TestConcurrentRequests(t *testing.T) {
	const concurrentRequests = 1024

	app, server := newHTTP2TestServer(t)
	client := server.Client()
	client.Timeout = 30 * time.Second
	transport := client.Transport.(*http.Transport)
	transport.MaxIdleConns = concurrentRequests
	transport.MaxIdleConnsPerHost = concurrentRequests

	assetPath := app.assetFileName("css/styles.css")
	require.NotEmpty(t, assetPath)

	targets := []struct{ path, marker string }{
		{compressionTestPostPath, compressionTestPostMarker},
		{assetPath, ""},
	}
	encodings := []string{"identity", "gzip", "zstd"}

	start := make(chan struct{})
	var workers sync.WaitGroup
	for i := range concurrentRequests {
		workers.Go(func() {
			<-start
			encoding := encodings[i%len(encodings)]
			target := targets[i%len(targets)]
			res, body, err := fetchCompressed(client, server.URL+target.path, encoding, nil)
			if err != nil {
				t.Errorf("request %d (%s, %s) failed: %v", i, target.path, encoding, err)
				return
			}
			if res.StatusCode != http.StatusOK {
				t.Errorf("request %d (%s, %s): status %d", i, target.path, encoding, res.StatusCode)
				return
			}
			wantEncoding := encoding
			if wantEncoding == "identity" {
				wantEncoding = ""
			}
			if got := res.Header.Get("Content-Encoding"); got != wantEncoding {
				t.Errorf("request %d (%s): Content-Encoding %q, want %q", i, target.path, got, wantEncoding)
			}
			if got := res.Header.Get("Content-Length"); got != strconv.Itoa(len(body)) {
				t.Errorf("request %d (%s, %s): Content-Length %q, body length %d", i, target.path, encoding, got, len(body))
			}
			decoded, err := decodeBody(encoding, body)
			if err != nil {
				t.Errorf("request %d (%s, %s): decode failed: %v", i, target.path, encoding, err)
				return
			}
			if target.marker != "" && !bytes.Contains(decoded, []byte(target.marker)) {
				t.Errorf("request %d (%s): decoded body misses the marker", i, target.path)
			}
		})
	}
	close(start)
	workers.Wait()
}
