package main

import (
	"testing"

	"github.com/nicholas-fedor/shoutrrr/pkg/services/push/ntfy"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNtfyNotificationURL(t *testing.T) {
	for _, tc := range []struct {
		server, topic, host, path string
		disableTLS                bool
	}{
		{"", "topic", "ntfy.sh", "topic", false},
		{"http://ntfy.example.com/push/", "ntfy.sh/topic", "ntfy.example.com", "push/topic", true},
	} {
		legacy := &configNtfy{Enabled: true, Server: tc.server, Topic: tc.topic, User: "user", Pass: "p@ss", Email: "test@example.com"}
		u, err := legacy.notificationURL()
		require.NoError(t, err)
		var cfg ntfy.Config
		require.NoError(t, cfg.SetURL(u))
		assert.Equal(t, tc.host, cfg.Host)
		assert.Equal(t, tc.path, cfg.Topic)
		assert.Equal(t, tc.disableTLS, cfg.DisableTLS)
		assert.Equal(t, legacy.User, cfg.Username)
		assert.Equal(t, legacy.Pass, cfg.Password)
		assert.Equal(t, legacy.Email, cfg.Email)
	}
}

func Test_ntfyConfig(t *testing.T) {
	var cfg *configNtfy

	assert.False(t, cfg.enabled())

	cfg = &configNtfy{}

	assert.False(t, cfg.enabled())

	cfg.Enabled = true

	assert.False(t, cfg.enabled())

	cfg.Topic = "topic"

	assert.True(t, cfg.enabled())
}
