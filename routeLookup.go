package main

import (
	"context"
	"database/sql"
	"errors"
	"hash/maphash"
	"strings"
	"sync/atomic"
	"time"
)

type routeMatch struct {
	kind, value, visibility, blog string
	status                        int
}

type cachedRoute struct {
	path       string
	generation uint64
	match      routeMatch
	expires    time.Time
}

func (entry *cachedRoute) matches(path string, generation uint64) bool {
	return entry != nil && entry.generation == generation && entry.path == path && time.Now().Before(entry.expires)
}

func newRouteLookup(db *database) func(context.Context, string) (routeMatch, error) {
	// Each path hashes to one slot. Collisions evict entries; hits require an exact path match.
	var entries [4096]atomic.Pointer[cachedRoute]
	seed := maphash.MakeSeed()
	// Serialize misses for the same path and bound concurrent routing queries.
	gates := make([]chan struct{}, readPoolLimit())
	for i := range gates {
		gates[i] = make(chan struct{}, 1)
	}
	return func(ctx context.Context, path string) (routeMatch, error) {
		if db == nil {
			return routeMatch{}, errors.New("database not initialized")
		}
		hash := maphash.String(seed, path)
		slot := &entries[hash%uint64(len(entries))]
		if hit := slot.Load(); hit.matches(path, db.routeGeneration.Load()) {
			return hit.match, nil
		}
		gate := gates[hash%uint64(len(gates))]
		select {
		case gate <- struct{}{}:
			defer func() { <-gate }()
		case <-ctx.Done():
			return routeMatch{}, ctx.Err()
		}
		// Another request may have filled the slot while we waited.
		// Keep the pre-query generation so a concurrent purge invalidates this result too.
		generation := db.routeGeneration.Load()
		if hit := slot.Load(); hit.matches(path, generation) {
			return hit.match, nil
		}
		match, err := db.queryRoute(ctx, path)
		if err != nil {
			return routeMatch{}, err
		}
		// Bound retained string data as well as entry count. Clone the path
		// because it can share the backing string of a much larger request URI.
		if len(path)+len(match.value)+len(match.visibility)+len(match.blog) <= 4096 {
			slot.Store(&cachedRoute{path: strings.Clone(path), generation: generation, match: match, expires: time.Now().Add(time.Minute)})
		}
		return match, nil
	}
}

func (db *database) queryRoute(ctx context.Context, path string) (routeMatch, error) {
	row, err := db.QueryRowContext(ctx, `
		select 'post', status, visibility, 200, blog from posts where path = @path
		union all
		select 'alias', path, '', 301, '' from shortpath where printf('/s/%x', id) = @path
		union all
		select 'alias', path, '', 302, '' from post_parameters where parameter = 'aliases' and value = @path
		union all
		select 'deleted', '', '', 410, '' from deleted where path = @path
		limit 1`, sql.Named("path", path))
	if err != nil {
		return routeMatch{}, err
	}
	var match routeMatch
	err = row.Scan(&match.kind, &match.value, &match.visibility, &match.status, &match.blog)
	if errors.Is(err, sql.ErrNoRows) {
		// Cache the absence of a database route; the router still checks redirects and assets.
		return routeMatch{}, nil
	}
	return match, err
}
