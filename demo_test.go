package main

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDemo(t *testing.T) {
	app := &goBlog{}
	require.NoError(t, app.loadConfigFile("demo/config.yml"))
	require.NoError(t, app.validateConfig())
	require.NoError(t, app.seedDemo("demo"))
	defer app.shutdown.ShutdownAndWait()
	require.NoError(t, app.initConfig(false))
	require.Equal(t, "127.0.0.1", app.cfg.Server.listenHost)
	require.True(t, app.cfg.Blogs["default"].reactionsEnabled.Load())
	var file string
	require.NoError(t, app.db.writeDb.QueryRow("select file from pragma_database_list where name = 'main'").Scan(&file))
	require.Empty(t, file)
	var count int
	require.NoError(t, app.db.readDb.QueryRow("select count(*) from posts").Scan(&count))
	require.Equal(t, 20, count)
	require.NoError(t, app.db.readDb.QueryRow("select count(*) from post_parameters where parameter = 'gpx' and value like '%<trkseg>%'").Scan(&count))
	require.Equal(t, 2, count)
}

func TestDemoRejectsFileDatabase(t *testing.T) {
	app := &goBlog{cfg: createDefaultConfig()}
	require.Error(t, app.seedDemo("demo"))
	require.Nil(t, app.db)
}
