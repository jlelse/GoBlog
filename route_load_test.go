package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

func BenchmarkPublicRoutes(b *testing.B) {
	app := &goBlog{cfg: createDefaultTestConfig(b)}
	app.cfg.Server.PublicAddress = "https://blog.example"
	app.cfg.Server.AltAddresses = []string{"https://old.example"}
	app.cfg.PathRedirects = []*configRegexRedirect{{From: "^/old/(.*)$", To: "/new/$1"}}
	require.NoError(b, app.initConfig(false))
	require.NoError(b, app.initTemplateAssets())
	require.NoError(b, app.initTemplateStrings())
	require.NoError(b, app.initRegexRedirects())
	_, err := app.db.Exec(`with recursive ids(i) as (
		select 1 union all select i+1 from ids where i < 10000
	) insert into shortpath(id,path) select i+10000, '/target/' || i from ids`)
	require.NoError(b, err)
	server := httptest.NewServer(app.buildRouter())
	defer server.Close()
	client := loadTestClient(server)
	asset := app.assetFileName("css/styles.css")
	for _, tc := range []struct {
		name, path, host string
		status           int
		header, value    string
	}{
		{"asset", asset, "", 200, "Cache-Control", "public,max-age=31536000,immutable"},
		{"short", "/s/4e20", "", 301, "Location", "/target/10000"},
		{"redirect", "/old/page?q=1", "", 302, "Location", "/new/page?q=1"},
		{"altRedirect", "/old/page?q=1", "old.example", 308, "Location", "https://blog.example/old/page?q=1"},
		{"altAsset", asset, "old.example", 200, "Cache-Control", "public,max-age=31536000,immutable"},
		{"profile", "/profile.png?s=96", "", 200, "Content-Type", "image/png"},
	} {
		req, err := http.NewRequest(http.MethodGet, server.URL+tc.path, nil)
		require.NoError(b, err)
		if tc.host != "" {
			req.Host = tc.host
		}
		res, err := client.Do(req)
		require.NoError(b, err)
		_, err = io.Copy(io.Discard, res.Body)
		res.Body.Close()
		require.NoError(b, err)
		require.Equal(b, tc.status, res.StatusCode)
		require.Equal(b, tc.value, res.Header.Get(tc.header))
		benchmarkRequests(b, tc.name, client, req, tc.status)
	}
}
