package main

import (
	"context"
	"hash/maphash"
	"strings"
	"sync/atomic"
	"time"
)

type cachedPath[V any] struct {
	path       string
	value      V
	generation uint64
	expires    time.Time
}

func (entry *cachedPath[V]) matches(path string, generation uint64) bool {
	return entry != nil && entry.generation == generation && entry.path == path && time.Now().Before(entry.expires)
}

type pathLookup[V interface{ cacheSize() int }] struct {
	entries    []atomic.Pointer[cachedPath[V]]
	seed       maphash.Seed
	gates      []chan struct{}
	generation *atomic.Uint64
	ttl        time.Duration
	query      func(context.Context, string) (V, error)
}

// newPathLookup creates a lookup with a fixed number of slots. If generation is
// nil, cached values never change and are only expired by the TTL or invalidate.
func newPathLookup[V interface{ cacheSize() int }](slots int, ttl time.Duration, generation *atomic.Uint64, query func(context.Context, string) (V, error)) *pathLookup[V] {
	c := &pathLookup[V]{
		entries: make([]atomic.Pointer[cachedPath[V]], slots), seed: maphash.MakeSeed(),
		gates: make([]chan struct{}, readPoolLimit()), generation: generation, ttl: ttl, query: query,
	}
	for i := range c.gates {
		c.gates[i] = make(chan struct{}, 1)
	}
	return c
}

func (c *pathLookup[V]) invalidate(path string) {
	slot := &c.entries[maphash.String(c.seed, path)%uint64(len(c.entries))]
	// A fresh marker also invalidates a fill that started with an empty slot.
	slot.Store(&cachedPath[V]{})
}

// currentGeneration returns the invalidation generation, or 0 when the cached
// values don't change and are only expired by the TTL or invalidate.
func (c *pathLookup[V]) currentGeneration() uint64 {
	if c.generation == nil {
		return 0
	}
	return c.generation.Load()
}

func (c *pathLookup[V]) lookup(ctx context.Context, path string) (V, error) {
	return c.load(ctx, path, nil)
}

// load returns the cached value for path or fills it using update or query.
// update reports whether it wrote data, so a failed or uncacheable write
// clears the previous entry instead of leaving stale data behind.
func (c *pathLookup[V]) load(ctx context.Context, path string, update func() (V, bool, error)) (V, error) {
	hash := maphash.String(c.seed, path)
	slot := &c.entries[hash%uint64(len(c.entries))]
	if update == nil {
		if hit := slot.Load(); hit.matches(path, c.currentGeneration()) {
			return hit.value, nil
		}
	}
	gate := c.gates[hash%uint64(len(c.gates))]
	select {
	case gate <- struct{}{}:
		defer func() { <-gate }()
	case <-ctx.Done():
		var zero V
		return zero, ctx.Err()
	}
	generation := c.currentGeneration()
	prior := slot.Load()
	var value V
	var wrote bool
	var err error
	if update != nil {
		value, wrote, err = update()
	} else if prior.matches(path, generation) {
		return prior.value, nil
	} else {
		value, err = c.query(ctx, path)
	}
	if err == nil && len(path)+value.cacheSize() <= 4096 {
		slot.CompareAndSwap(prior, &cachedPath[V]{path: strings.Clone(path), value: value, generation: generation, expires: time.Now().Add(c.ttl)})
	} else if wrote {
		// The write committed even though its result could not be cached, so
		// drop the previous value instead of serving it.
		slot.CompareAndSwap(prior, nil)
	}
	return value, err
}
