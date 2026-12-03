package main

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestRouteLookupTracksPostChanges(t *testing.T) {
	app := &goBlog{cfg: createDefaultTestConfig(t)}
	require.NoError(t, app.initConfig(false))
	lookup := newRouteLookup(app.db)
	find := func(path string) routeMatch {
		t.Helper()
		result, err := lookup(t.Context(), path)
		require.NoError(t, err)
		return result
	}
	p := &post{Path: "/hello", Section: "posts", Published: "2020-10-15T10:00:00Z", Status: statusPublished, Visibility: visibilityPublic, Content: "Test"}
	require.Empty(t, find(p.Path).kind)
	require.NoError(t, app.createPost(p))
	require.Equal(t, string(visibilityPublic), find(p.Path).visibility)
	p.Visibility = visibilityPrivate
	require.NoError(t, app.replacePost(p, p.Path, statusPublished, visibilityPublic, false))
	require.Equal(t, string(visibilityPrivate), find(p.Path).visibility)
	require.Empty(t, find("/alias").kind)
	require.NoError(t, app.db.replacePostParam(p.Path, "aliases", []string{"/alias"}))
	require.Equal(t, p.Path, find("/alias").value)
	require.NoError(t, app.deletePost(p.Path))
	require.Equal(t, string(statusPublishedDeleted), find(p.Path).value)
	require.NoError(t, app.undeletePost(p.Path))
	require.Equal(t, string(statusPublished), find(p.Path).value)
	require.NoError(t, app.deletePost(p.Path))
	require.NoError(t, app.deletePost(p.Path))
	require.Equal(t, "deleted", find(p.Path).kind)
	require.Empty(t, find("/alias").kind)
}

func TestRouteLookupSkipsSQLiteOnHit(t *testing.T) {
	app := &goBlog{cfg: createDefaultTestConfig(t)}
	require.NoError(t, app.initConfig(false))
	lookup := newRouteLookup(app.db)
	_, err := lookup(t.Context(), "/s/1")
	require.NoError(t, err)
	path, err := app.db.shortenPath("/target")
	require.NoError(t, err)
	require.Equal(t, "/s/1", path)
	// With the only reader checked out, only a cache hit can succeed.
	for _, path := range []string{path, "/missing"} {
		want, err := lookup(t.Context(), path)
		require.NoError(t, err)
		if path == "/s/1" {
			require.Equal(t, "/target", want.value)
		} else {
			require.Empty(t, want.kind)
		}
		app.db.readDb.SetMaxOpenConns(1)
		conn, err := app.db.readDb.Conn(t.Context())
		require.NoError(t, err)
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		got, err := lookup(ctx, path)
		cancel()
		require.NoError(t, conn.Close())
		require.NoError(t, err)
		require.Equal(t, want, got)
	}
}
