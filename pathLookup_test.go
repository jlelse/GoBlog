package main

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type testLookupValue string

func (v testLookupValue) cacheSize() int { return len(v) }

func TestPathLookupHitAndInvalidate(t *testing.T) {
	var generation atomic.Uint64
	var queries atomic.Int64
	lookup := newPathLookup(8, time.Minute, &generation, func(context.Context, string) (testLookupValue, error) {
		queries.Add(1)
		return "value", nil
	})

	got, err := lookup.lookup(t.Context(), "/a")
	require.NoError(t, err)
	assert.Equal(t, testLookupValue("value"), got)

	// Second lookup is served from the cache
	got, err = lookup.lookup(t.Context(), "/a")
	require.NoError(t, err)
	assert.Equal(t, testLookupValue("value"), got)
	assert.EqualValues(t, 1, queries.Load())

	// Path invalidation forces a new query
	lookup.invalidate("/a")
	_, err = lookup.lookup(t.Context(), "/a")
	require.NoError(t, err)
	assert.EqualValues(t, 2, queries.Load())

	// Generation invalidation also forces a new query
	generation.Add(1)
	_, err = lookup.lookup(t.Context(), "/a")
	require.NoError(t, err)
	assert.EqualValues(t, 3, queries.Load())
}

func TestPathLookupUpdate(t *testing.T) {
	var generation atomic.Uint64
	var writes atomic.Int64
	lookup := newPathLookup(8, time.Minute, &generation, func(context.Context, string) (testLookupValue, error) {
		return "query", nil
	})
	update := func(value testLookupValue) func() (testLookupValue, bool, error) {
		return func() (testLookupValue, bool, error) {
			writes.Add(1)
			return value, true, nil
		}
	}

	got, err := lookup.load(t.Context(), "/a", update("write"))
	require.NoError(t, err)
	assert.Equal(t, testLookupValue("write"), got)
	assert.EqualValues(t, 1, writes.Load())

	// The update result is cached for subsequent lookups
	got, err = lookup.lookup(t.Context(), "/a")
	require.NoError(t, err)
	assert.Equal(t, testLookupValue("write"), got)

	// Updates bypass the cache and replace the entry
	got, err = lookup.load(t.Context(), "/a", update("write2"))
	require.NoError(t, err)
	assert.Equal(t, testLookupValue("write2"), got)
	assert.EqualValues(t, 2, writes.Load())

	got, err = lookup.lookup(t.Context(), "/a")
	require.NoError(t, err)
	assert.Equal(t, testLookupValue("write2"), got)
}

func TestPathLookupFailedUpdateKeepsCache(t *testing.T) {
	var generation atomic.Uint64
	var queries atomic.Int64
	lookup := newPathLookup(8, time.Minute, &generation, func(context.Context, string) (testLookupValue, error) {
		queries.Add(1)
		return "cached", nil
	})

	got, err := lookup.lookup(t.Context(), "/a")
	require.NoError(t, err)
	require.Equal(t, testLookupValue("cached"), got)

	// An update that did not write must leave the cached value intact.
	_, err = lookup.load(t.Context(), "/a", func() (testLookupValue, bool, error) {
		return "", false, errors.New("rejected")
	})
	require.Error(t, err)

	got, err = lookup.lookup(t.Context(), "/a")
	require.NoError(t, err)
	require.Equal(t, testLookupValue("cached"), got)
	require.EqualValues(t, 1, queries.Load())
}

func TestPathLookupCommittedUpdateClearsCache(t *testing.T) {
	var generation atomic.Uint64
	var queries atomic.Int64
	lookup := newPathLookup(8, time.Minute, &generation, func(context.Context, string) (testLookupValue, error) {
		queries.Add(1)
		return "fresh", nil
	})

	got, err := lookup.lookup(t.Context(), "/a")
	require.NoError(t, err)
	require.Equal(t, testLookupValue("fresh"), got)

	// A committed write whose response failed must drop the old entry.
	_, err = lookup.load(t.Context(), "/a", func() (testLookupValue, bool, error) {
		return "", true, errors.New("read failed")
	})
	require.Error(t, err)

	got, err = lookup.lookup(t.Context(), "/a")
	require.NoError(t, err)
	require.Equal(t, testLookupValue("fresh"), got)
	require.EqualValues(t, 2, queries.Load())
}

func TestPathLookupUpdateDuringInvalidation(t *testing.T) {
	for _, invalidation := range []string{"path", "generation"} {
		t.Run(invalidation, func(t *testing.T) {
			var generation atomic.Uint64
			var queries atomic.Int64
			lookup := newPathLookup(8, time.Minute, &generation, func(context.Context, string) (testLookupValue, error) {
				queries.Add(1)
				return "query", nil
			})
			started, resume := make(chan struct{}), make(chan struct{})
			var writer sync.WaitGroup
			writer.Go(func() {
				got, err := lookup.load(t.Context(), "/a", func() (testLookupValue, bool, error) {
					close(started)
					<-resume
					return "write", true, nil
				})
				assert.NoError(t, err)
				assert.Equal(t, testLookupValue("write"), got)
			})
			<-started
			if invalidation == "path" {
				lookup.invalidate("/a")
			} else {
				generation.Add(1)
			}
			close(resume)
			writer.Wait()

			// The value written under the old marker/generation must not be served.
			got, err := lookup.lookup(t.Context(), "/a")
			require.NoError(t, err)
			assert.Equal(t, testLookupValue("query"), got)
			assert.EqualValues(t, 1, queries.Load())
		})
	}
}

func TestPathLookupWithoutGeneration(t *testing.T) {
	var queries atomic.Int64
	lookup := newPathLookup(8, time.Minute, nil, func(context.Context, string) (testLookupValue, error) {
		queries.Add(1)
		return "value", nil
	})

	got, err := lookup.lookup(t.Context(), "/a")
	require.NoError(t, err)
	assert.Equal(t, testLookupValue("value"), got)

	// Without a generation, the cached value stays until it expires or is invalidated
	_, err = lookup.lookup(t.Context(), "/a")
	require.NoError(t, err)
	assert.EqualValues(t, 1, queries.Load())

	lookup.invalidate("/a")
	_, err = lookup.lookup(t.Context(), "/a")
	require.NoError(t, err)
	assert.EqualValues(t, 2, queries.Load())
}

func TestPathLookupErrorNotCached(t *testing.T) {
	var generation atomic.Uint64
	var queries atomic.Int64
	lookup := newPathLookup(8, time.Minute, &generation, func(context.Context, string) (testLookupValue, error) {
		if queries.Add(1) == 1 {
			return "", errors.New("boom")
		}
		return "value", nil
	})

	_, err := lookup.lookup(t.Context(), "/a")
	require.Error(t, err)

	got, err := lookup.lookup(t.Context(), "/a")
	require.NoError(t, err)
	assert.Equal(t, testLookupValue("value"), got)
}

func TestPathLookupSizeLimit(t *testing.T) {
	var generation atomic.Uint64
	var queries atomic.Int64
	lookup := newPathLookup(8, time.Minute, &generation, func(context.Context, string) (testLookupValue, error) {
		queries.Add(1)
		return testLookupValue(strings.Repeat("x", 4096)), nil
	})

	// Too large to cache, so every lookup queries again
	for range 2 {
		_, err := lookup.lookup(t.Context(), "/a")
		require.NoError(t, err)
	}
	assert.EqualValues(t, 2, queries.Load())
}

func TestPathLookupContextCanceled(t *testing.T) {
	var generation atomic.Uint64
	started, release := make(chan struct{}), make(chan struct{})
	lookup := newPathLookup(8, time.Minute, &generation, func(context.Context, string) (testLookupValue, error) {
		close(started)
		<-release
		return "value", nil
	})

	var reader sync.WaitGroup
	reader.Go(func() {
		_, err := lookup.lookup(t.Context(), "/a")
		assert.NoError(t, err)
	})
	<-started

	// The gate is held by the first lookup, so a canceled context returns early
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := lookup.lookup(ctx, "/a")
	assert.ErrorIs(t, err, context.Canceled)

	close(release)
	reader.Wait()
}
