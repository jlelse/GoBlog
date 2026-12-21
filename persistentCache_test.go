package main

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPersistentCacheDelete(t *testing.T) {
	app := &goBlog{cfg: createDefaultTestConfig(t)}
	require.NoError(t, app.initConfig(false))
	ctx := context.Background()

	require.NoError(t, app.db.cachePersistently("exact_key", []byte("one")))
	require.NoError(t, app.db.cachePersistently("exact-key", []byte("two")))
	require.NoError(t, app.db.cachePersistently("exact_key_extra", []byte("three")))

	require.NoError(t, app.db.deletePersistentCache("exact_key"))

	data, err := app.db.retrievePersistentCacheContext(ctx, "exact_key")
	require.NoError(t, err)
	assert.Empty(t, data)
	data, err = app.db.retrievePersistentCacheContext(ctx, "exact-key")
	require.NoError(t, err)
	assert.Equal(t, "two", string(data))
	data, err = app.db.retrievePersistentCacheContext(ctx, "exact_key_extra")
	require.NoError(t, err)
	assert.Equal(t, "three", string(data))
}
