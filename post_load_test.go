package main

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func BenchmarkPostLoad(b *testing.B) {
	benchmarkPostLoad(b, false)
}

func BenchmarkPostLoadWithPlugins(b *testing.B) {
	benchmarkPostLoad(b, true)
}

func BenchmarkNetworkCompression(b *testing.B) {
	app := &goBlog{cfg: createDefaultTestConfig(b)}
	require.NoError(b, app.initConfig(false))
	require.NoError(b, app.initTemplateAssets())
	require.NoError(b, app.initTemplateStrings())
	app.reloadRouter()
	server := httptest.NewUnstartedServer(app.serverHandler())
	server.EnableHTTP2 = true
	server.StartTLS()
	defer server.Close()
	client := loadTestClient(server)
	postPath := createLoadTestPost(b, app)
	for _, resource := range []struct{ name, path string }{
		{"asset", app.assetFileName("css/styles.css")}, {"post", postPath},
	} {
		b.Run(resource.name, func(b *testing.B) {
			benchmarkNetworkEncodings(b, client, server.URL+resource.path)
		})
	}
}

func benchmarkNetworkEncodings(b *testing.B, client *http.Client, url string) {
	for _, enc := range []string{"identity", "gzip", "zstd"} {
		req, err := http.NewRequest(http.MethodGet, url, nil)
		require.NoError(b, err)
		req.Header.Set("Accept-Encoding", enc)
		res, err := client.Do(req)
		require.NoError(b, err)
		n, err := io.Copy(io.Discard, res.Body)
		res.Body.Close()
		require.NoError(b, err)
		require.Equal(b, http.StatusOK, res.StatusCode)
		require.Equal(b, 2, res.ProtoMajor)
		if enc == "identity" {
			require.Empty(b, res.Header.Get("Content-Encoding"))
		} else {
			require.Equal(b, enc, res.Header.Get("Content-Encoding"))
			require.NotEmpty(b, res.Header.Get("Content-Length"))
			require.True(b, strings.HasPrefix(res.Header.Get("ETag"), "W/"))
		}
		b.Logf("%s: %d body bytes", enc, n)
		benchmarkRequests(b, enc, client, req, http.StatusOK)
	}
}

const loadTestPostMarker = "A frequently shared post"

func createLoadTestPost(b *testing.B, app *goBlog) string {
	const path = "/viral-post"
	require.NoError(b, app.createPost(&post{
		Path: path, Blog: app.cfg.DefaultBlog, Section: "posts", Published: "2020-10-15T10:00:00Z",
		Status: statusPublished, Visibility: visibilityPublic,
		Content: loadTestPostMarker + "\n\n" + strings.Repeat("A paragraph with **emphasis** and a [link](/).\n\n", 30),
	}))
	return path
}

func benchmarkPostLoad(b *testing.B, withPlugins bool) {
	app := &goBlog{cfg: createDefaultTestConfig(b)}
	app.cfg.DefaultBlog = "en"
	app.cfg.Blogs = map[string]*configBlog{
		"en": {Lang: "en", Sections: map[string]*configSection{"posts": {}}},
	}
	require.NoError(b, app.initConfig(false))
	require.NoError(b, app.initTemplateAssets())
	require.NoError(b, app.initTemplateStrings())
	if withPlugins {
		app.cfg.Plugins = []*configPlugin{{Path: "embedded:demo", Import: "demo"}}
		require.NoError(b, app.initPlugins())
		app.pluginWG.Wait()
	}
	server := httptest.NewServer(app.wrapPluginMiddlewares(app.buildRouter()))
	defer server.Close()

	path := createLoadTestPost(b, app)
	client := loadTestClient(server)

	for _, scenario := range []struct{ name, query string }{{"cached", ""}, {"bypass", "?cache=0"}} {
		url := server.URL + path + scenario.query
		res, err := client.Get(url)
		require.NoError(b, err)
		body, err := io.ReadAll(res.Body)
		res.Body.Close()
		require.NoError(b, err)
		require.Equal(b, http.StatusOK, res.StatusCode)
		require.Contains(b, string(body), loadTestPostMarker)
		if withPlugins {
			require.Equal(b, "This is from the demo middleware with prio 100", res.Header.Get("X-Demo"))
			require.Contains(b, string(body), "Second end of post content")
			require.Contains(b, string(body), "End of post content")
		}
		req, err := http.NewRequest(http.MethodGet, url, nil)
		require.NoError(b, err)
		benchmarkRequests(b, scenario.name, client, req, http.StatusOK)
	}
}

const maxClients = 512

func loadTestClient(server *httptest.Server) *http.Client {
	client := server.Client()
	client.Timeout = 10 * time.Second
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	client.Transport.(*http.Transport).MaxIdleConnsPerHost = maxClients
	client.Transport.(*http.Transport).MaxIdleConns = maxClients

	return client
}

func benchmarkRequests(b *testing.B, name string, client *http.Client, req *http.Request, status int) {
	for _, clients := range []int{1, 16, 64, 128, 256, maxClients} {
		b.Run(fmt.Sprintf("%s/clients=%d", name, clients), func(b *testing.B) {
			times := make([]time.Duration, b.N)
			var workers sync.WaitGroup
			b.ResetTimer()
			for worker := range min(clients, b.N) {
				workers.Go(func() {
					for i := worker; i < b.N; i += clients {
						start := time.Now()
						res, err := client.Do(req.Clone(req.Context()))
						if err != nil {
							b.Error(err)
							return
						}
						_, err = io.Copy(io.Discard, res.Body)
						res.Body.Close()
						if err != nil || res.StatusCode != status {
							b.Errorf("GET %s: %s, body read error: %v", req.URL, res.Status, err)
							return
						}
						times[i] = time.Since(start)
					}
				})
			}
			workers.Wait()
			b.StopTimer()
			slices.Sort(times)
			b.ReportMetric(float64(b.N)/b.Elapsed().Seconds(), "req/s")
			b.ReportMetric(times[(95*b.N-1)/100].Seconds()*1000, "ms/p95")
			b.ReportMetric(times[(99*b.N-1)/100].Seconds()*1000, "ms/p99")
		})
	}
}
