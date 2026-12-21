package main

import (
	"context"
	"database/sql"
	"errors"
)

func (db *database) cachePersistently(key string, data []byte) error {
	return db.cachePersistentlyContext(context.Background(), key, data)
}

func (db *database) cachePersistentlyContext(ctx context.Context, key string, data []byte) error {
	if db == nil {
		return errors.New("database is nil")
	}
	_, err := db.ExecContext(ctx, "insert or replace into persistent_cache(key, data, date) values(@key, @data, @date)", sql.Named("key", key), sql.Named("data", data), sql.Named("date", utcNowString()))
	return err
}

func (db *database) retrievePersistentCache(key string) (data []byte, err error) {
	return db.retrievePersistentCacheContext(context.Background(), key)
}

func (db *database) retrievePersistentCacheContext(c context.Context, key string) (data []byte, err error) {
	if db == nil {
		return nil, errors.New("database is nil")
	}
	d, err, _ := db.pc.Do(key, func() ([]byte, error) {
		row, err := db.QueryRowContext(c, "select data from persistent_cache where key = @key", sql.Named("key", key))
		if err != nil {
			return nil, err
		}
		err = row.Scan(&data)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return data, err
	})
	if err != nil {
		return nil, err
	}
	return d, nil
}

func (db *database) deletePersistentCache(key string) error {
	return db.deletePersistentCacheContext(context.Background(), key)
}

func (db *database) deletePersistentCacheContext(ctx context.Context, key string) error {
	if db == nil {
		return errors.New("database is nil")
	}
	_, err := db.ExecContext(ctx, "delete from persistent_cache where key = @key", sql.Named("key", key))
	return err
}
