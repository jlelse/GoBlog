package main

import (
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRouterCanBeReloadedWhileReading(t *testing.T) {
	app := &goBlog{cfg: createDefaultTestConfig(t)}
	require.NoError(t, app.initConfig(false))
	require.NoError(t, app.initTemplateAssets())
	require.NoError(t, app.initTemplateStrings())
	app.reloadRouter()

	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 100 {
				app.getRouter()
			}
		})
	}
	for range 4 {
		wg.Go(func() {
			for range 10 {
				app.reloadRouter()
			}
		})
	}
	wg.Wait()
	require.NotNil(t, app.getRouter())
}
