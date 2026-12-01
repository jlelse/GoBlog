package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_purgeCache_runsCacheClearHooks(t *testing.T) {
	dir := t.TempDir()
	first := filepath.Join(dir, "first")
	second := filepath.Join(dir, "second")

	app := &goBlog{cfg: &config{Hooks: &configHooks{
		Shell: "/bin/sh",
		CacheClear: []string{
			"printf first > " + first,
			"printf second > " + second,
		},
	}}}

	app.purgeCache()

	require.Eventually(t, func() bool {
		firstContent, firstErr := os.ReadFile(first)
		secondContent, secondErr := os.ReadFile(second)
		return firstErr == nil && secondErr == nil &&
			string(firstContent) == "first" && string(secondContent) == "second"
	}, 5*time.Second, 10*time.Millisecond)
}

func Test_purgeCache_doesNotBlockOnSlowCacheClearHook(t *testing.T) {
	app := &goBlog{cfg: &config{Hooks: &configHooks{
		Shell:      "/bin/sh",
		CacheClear: []string{"sleep 2"},
	}}}

	start := time.Now()
	app.purgeCache()
	assert.Less(t, time.Since(start), 500*time.Millisecond)
}

func Test_cacheClearHooks_failingCommandDoesNotStopOthers(t *testing.T) {
	file := filepath.Join(t.TempDir(), "ran")

	app := &goBlog{cfg: &config{Hooks: &configHooks{
		Shell: "/bin/sh",
		CacheClear: []string{
			"exit 1",
			"printf ran > " + file,
		},
	}}}

	app.purgeCache()

	require.Eventually(t, func() bool {
		content, err := os.ReadFile(file)
		return err == nil && string(content) == "ran"
	}, 5*time.Second, 10*time.Millisecond)
}

func Test_purgeCache_withoutCacheClearHooks(t *testing.T) {
	app := &goBlog{cfg: &config{}}
	require.NotPanics(t, func() {
		app.purgeCache()
	})
}
