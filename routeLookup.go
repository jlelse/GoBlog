package main

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

type routeMatch struct {
	kind, value, visibility, blog string
	status                        int
}

func (m routeMatch) cacheSize() int { return len(m.value) + len(m.visibility) + len(m.blog) }

func newRouteLookup(db *database) func(context.Context, string) (routeMatch, error) {
	if db == nil {
		return func(context.Context, string) (routeMatch, error) {
			return routeMatch{}, errors.New("database not initialized")
		}
	}
	return newPathLookup(4096, time.Minute, &db.routeGeneration, db.queryRoute).lookup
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
