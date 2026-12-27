package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

type shortPath string

func (s shortPath) cacheSize() int { return len(s) }

func (db *database) shortenPath(p string) (string, error) {
	if p == "" {
		return "", errors.New("empty path")
	}
	if sp, ok, err := db.lookupShortPath(p); ok || err != nil {
		return sp, err
	}
	result, err, _ := db.sp.Do(p, func() (string, error) {
		if sp, ok, err := db.lookupShortPath(p); ok || err != nil {
			return sp, err
		}
		// In case it wasn't shortened yet ...
		if err := db.createShortPath(p); err != nil {
			return "", err
		}
		// Query again
		sp, _, err := db.lookupShortPath(p)
		return sp, err
	})
	return result, err
}

// lookupShortPath returns the shortened path from the cache, or queries the
// database if it is missing. The bool reports whether a short path was found.
func (db *database) lookupShortPath(p string) (string, bool, error) {
	sp, err := db.shortPaths.lookup(context.Background(), p)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", false, err
	}
	return string(sp), sp != "", nil
}

func (db *database) queryShortPath(ctx context.Context, p string) (shortPath, error) {
	row, err := db.QueryRowContext(ctx, "select id from shortpath where path = @path", sql.Named("path", p))
	if err != nil {
		return "", err
	}
	var id int64
	if err := row.Scan(&id); err != nil {
		return "", err
	}
	return shortPath(fmt.Sprintf("/s/%x", id)), nil
}

func (db *database) createShortPath(p string) error {
	_, err := db.Exec(`
			WITH RECURSIVE ids(n) AS (
                SELECT 1
                UNION ALL
                SELECT n + 1 FROM ids
                WHERE n < (SELECT COALESCE(MAX(id), 0) + 1 FROM shortpath)
            )
            INSERT INTO shortpath (id, path)
            VALUES (
                (SELECT n FROM ids
                 LEFT JOIN shortpath s ON ids.n = s.id
                 WHERE s.id IS NULL
                 ORDER BY n
                 LIMIT 1),
                ?
            )`, p)
	if err == nil {
		db.routeGeneration.Add(1)
	}
	return err
}
