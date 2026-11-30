package main

import (
	"testing"

	"github.com/nicholas-fedor/shoutrrr/pkg/services/chat/matrix"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMatrixNotificationURL(t *testing.T) {
	legacy := &configMatrix{Enabled: true, HomeServer: "matrix.example.org:8448", Username: "@bot:example.org", Password: "p@ss:word", Room: "#test:example.org"}
	u, err := legacy.notificationURL()
	require.NoError(t, err)
	var cfg matrix.Config
	require.NoError(t, cfg.SetURL(u))
	assert.Equal(t, legacy.HomeServer, cfg.Host)
	assert.Equal(t, legacy.Username, cfg.User)
	assert.Equal(t, legacy.Password, cfg.Password)
	assert.Equal(t, []string{legacy.Room}, cfg.Rooms)
	assert.False(t, cfg.DisableTLS)
}

func TestMatrixRejectsUnsupportedNotificationURLs(t *testing.T) {
	cfg := &configMatrix{Enabled: true, HomeServer: "https://matrix.example.org/proxy/", Username: "bot", Password: "password", Room: "#test:example.org"}
	_, err := cfg.notificationURL()
	require.ErrorContains(t, err, "without a base path")

	cfg.HomeServer = "https://matrix.example.org"
	cfg.Room = "#test,alerts:example.org"
	_, err = cfg.notificationURL()
	require.ErrorContains(t, err, "use its room ID instead")
}
