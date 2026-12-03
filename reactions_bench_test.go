package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"go.goblog.app/app/pkgs/htmlbuilder"
)

func BenchmarkReactions(b *testing.B) {
	app := &goBlog{cfg: createDefaultTestConfig(b)}
	app.cfg.Reactions = &configReactions{Enabled: true}
	require.NoError(b, app.initConfig(false))
	b.Cleanup(app.shutdown.ShutdownAndWait)
	require.NoError(b, app.initTemplateAssets())
	path := createLoadTestPost(b, app)
	p, err := app.getPost(path)
	require.NoError(b, err)
	require.True(b, app.reactionsEnabledForPost(p))
	b.Run("render-widget", func(b *testing.B) {
		hb := htmlbuilder.NewHTMLBuilder(io.Discard)
		b.ReportAllocs()
		for b.Loop() {
			app.renderPostReactions(hb, p)
		}
	})

	const endpoint = "/-/reactions"
	target := endpoint + "?path=" + url.QueryEscape(path)
	form := url.Values{"path": {path}, "reaction": {"❤️"}}.Encode()
	request := func(b *testing.B, write bool) {
		rec := httptest.NewRecorder()
		if write {
			req := httptest.NewRequest(http.MethodPost, endpoint, strings.NewReader(form))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			app.postReaction(rec, req)
		} else {
			app.getReactions(rec, httptest.NewRequest(http.MethodGet, target, nil))
		}
		if rec.Code != http.StatusOK {
			b.Errorf("unexpected status: %d", rec.Code)
		}
	}
	request(b, true)
	for _, scenario := range []string{"GET-hit", "GET-miss", "POST"} {
		b.Run(scenario, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if scenario == "GET-miss" {
					app.deleteReactionsCache(path)
				}
				request(b, scenario == "POST")
			}
		})
	}
	for _, scenario := range []string{"GET-hit-parallel", "mixed-parallel"} {
		b.Run(scenario, func(b *testing.B) {
			before := app.db.readDb.Stats().WaitCount
			b.SetParallelism(8)
			b.ReportAllocs()
			b.ResetTimer()
			b.RunParallel(func(pb *testing.PB) {
				for i := 1; pb.Next(); i++ {
					request(b, scenario == "mixed-parallel" && i%10 == 0)
				}
			})
			b.ReportMetric(float64(app.db.readDb.Stats().WaitCount-before)/float64(b.N), "read-pool-waits/op")
		})
	}
}
