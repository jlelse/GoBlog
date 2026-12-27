package main

import (
	"context"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_shortenPath(t *testing.T) {
	app := &goBlog{
		cfg: createDefaultTestConfig(t),
	}
	_ = app.initConfig(false)

	db := app.db

	res1, err := db.shortenPath("/a")
	require.NoError(t, err)
	assert.Equal(t, "/s/1", res1)

	res2, err := db.shortenPath("/a")
	require.NoError(t, err)
	assert.Equal(t, "/s/1", res2)

	res3, err := db.shortenPath("/b")
	require.NoError(t, err)
	assert.Equal(t, "/s/2", res3)

	res4, err := db.shortenPath("/a")
	require.NoError(t, err)
	assert.Equal(t, "/s/1", res4)

	res5, err := db.shortenPath("/c")
	require.NoError(t, err)
	assert.Equal(t, "/s/3", res5)

	_, err = db.Exec("delete from shortpath where id = 2")
	require.NoError(t, err)

	res6, err := db.shortenPath("/d")
	require.NoError(t, err)
	assert.Equal(t, "/s/2", res6)

	_, err = db.Exec("delete from shortpath where id = 1")
	require.NoError(t, err)

	res7, err := db.shortenPath("/e")
	require.NoError(t, err)
	assert.Equal(t, "/s/1", res7)
}

func Test_shortPathCache(t *testing.T) {
	app := &goBlog{
		cfg: createDefaultTestConfig(t),
	}
	_ = app.initConfig(false)

	db := app.db
	queries := 0
	origQuery := db.shortPaths.query
	db.shortPaths.query = func(ctx context.Context, p string) (shortPath, error) {
		queries++
		return origQuery(ctx, p)
	}

	// Miss: path is not shortened yet, so it's created and queried afterwards
	res, err := db.shortenPath("/a")
	require.NoError(t, err)
	assert.Equal(t, "/s/1", res)
	assert.Equal(t, 3, queries)

	// Hit: repeated lookups are served from memory without querying the database
	res, err = db.shortenPath("/a")
	require.NoError(t, err)
	assert.Equal(t, "/s/1", res)
	assert.Equal(t, 3, queries)

	// Creating another short path doesn't invalidate the immutable mapping
	res, err = db.shortenPath("/b")
	require.NoError(t, err)
	assert.Equal(t, "/s/2", res)
	assert.Equal(t, 6, queries)

	// Cached entries stay valid across new short paths
	res, err = db.shortenPath("/a")
	require.NoError(t, err)
	assert.Equal(t, "/s/1", res)
	assert.Equal(t, 6, queries)

	// Explicit invalidation forces a new query, which is cached again
	db.shortPaths.invalidate("/a")
	res, err = db.shortenPath("/a")
	require.NoError(t, err)
	assert.Equal(t, "/s/1", res)
	assert.Equal(t, 7, queries)

	res, err = db.shortenPath("/a")
	require.NoError(t, err)
	assert.Equal(t, "/s/1", res)
	assert.Equal(t, 7, queries)
}

func Test_shortenPathConcurrent(t *testing.T) {
	app := &goBlog{
		cfg: createDefaultTestConfig(t),
	}
	_ = app.initConfig(false)

	db := app.db
	const workers = 16
	results := make([]string, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := range workers {
		wg.Go(func() {
			results[i], errs[i] = db.shortenPath("/parallel")
		})
	}
	wg.Wait()
	for i := range workers {
		require.NoError(t, errs[i])
		assert.Equal(t, "/s/1", results[i])
	}
}

func BenchmarkShortenPath(b *testing.B) {
	app := &goBlog{
		cfg: createDefaultTestConfig(b),
	}
	_ = app.initConfig(false)

	db := app.db

	b.Run("hit", func(b *testing.B) {
		_, err := db.shortenPath("/hit")
		require.NoError(b, err)
		b.ReportAllocs()
		for b.Loop() {
			_, _ = db.shortenPath("/hit")
		}
	})

	b.Run("miss", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			// Drop the cached entry so the lookup has to query the database
			db.shortPaths.invalidate("/hit")
			_, _ = db.shortenPath("/hit")
		}
	})
}

func BenchmarkShortPostURL(b *testing.B) {
	app := &goBlog{
		cfg: createDefaultTestConfig(b),
	}
	_ = app.initConfig(false)

	p := &post{Path: "/note"}
	_ = app.shortPostURL(p)

	b.ReportAllocs()
	for b.Loop() {
		_ = app.shortPostURL(p)
	}
}
