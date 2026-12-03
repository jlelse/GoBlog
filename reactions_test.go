package main

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_reactionsLowLevel(t *testing.T) {
	app := &goBlog{
		cfg: createDefaultTestConfig(t),
	}
	app.cfg.Blogs = map[string]*configBlog{
		"default": createDefaultBlog(),
	}
	app.cfg.Blogs["default"].reactionsEnabled.Store(true)

	_ = app.initConfig(false)

	p := &post{
		Path:    "/testpost",
		Content: "test",
		Status:  statusPublished,
		Blog:    "default",
	}

	_, err := app.addReaction(t.Context(), p.Path, "🖕")
	assert.ErrorContains(t, err, "not allowed")

	_, err = app.addReaction(t.Context(), p.Path, "❤️")
	assert.ErrorContains(t, err, "not allowed")

	// Create a post
	err = app.createPost(p)
	require.NoError(t, err)

	// Create 4 reactions
	for range 4 {
		_, err = app.addReaction(t.Context(), p.Path, "❤️")
		assert.NoError(t, err)
	}

	// Check if reaction count is 4
	reacts, err := app.reactionLookup().lookup(t.Context(), p.Path)
	require.NoError(t, err)
	assert.Equal(t, "{\"❤️\":4}", string(reacts))

	// Change post path
	pNew := &post{
		Path:    "/newpost",
		Content: "test",
		Status:  statusPublished,
		Blog:    "default",
	}
	err = app.replacePost(pNew, "/testpost", statusPublished, visibilityPublic, false)
	require.NoError(t, err)
	_, err = app.reactionLookup().lookup(t.Context(), p.Path)
	require.ErrorIs(t, err, sql.ErrNoRows)

	// Check if reaction count is 4
	reacts, err = app.reactionLookup().lookup(t.Context(), pNew.Path)
	require.NoError(t, err)
	assert.Equal(t, "{\"❤️\":4}", string(reacts))

	// Delete post
	err = app.deletePost("/newpost")
	require.NoError(t, err)
	err = app.deletePost("/newpost")
	require.NoError(t, err)

	_, err = app.reactionLookup().lookup(t.Context(), pNew.Path)
	require.ErrorIs(t, err, sql.ErrNoRows)

	// Create a post with disabled reactions
	p2 := &post{
		Path:    "/testpost2",
		Content: "test",
		Status:  statusPublished,
		Blog:    "default",
		Parameters: map[string][]string{
			"reactions": {"false"},
		},
	}
	err = app.createPost(p2)
	require.NoError(t, err)

	// Reactions are rejected while disabled for the post
	_, err = app.addReaction(t.Context(), p2.Path, "❤️")
	require.ErrorIs(t, err, errReactionNotAllowed)

	// Check if reaction count is 0
	reacts, err = app.reactionLookup().lookup(t.Context(), p2.Path)
	require.NoError(t, err)
	assert.Equal(t, "{}", string(reacts))

	// Re-enable reactions and add one
	require.NoError(t, app.db.replacePostParam(p2.Path, reactionsPostParam, nil))
	_, err = app.addReaction(t.Context(), p2.Path, "❤️")
	require.NoError(t, err)
	reacts, err = app.reactionLookup().lookup(t.Context(), p2.Path)
	require.NoError(t, err)
	assert.JSONEq(t, `{"❤️":1}`, string(reacts))
}

func TestReactionBurst(t *testing.T) {
	app := &goBlog{cfg: createDefaultTestConfig(t)}
	app.cfg.Reactions = &configReactions{Enabled: true}
	require.NoError(t, app.initConfig(false))
	const path = "/burst"
	require.NoError(t, app.createPost(&post{Path: path, Blog: app.cfg.DefaultBlog, Content: "Test"}))

	cache := app.reactionLookup()
	var reads atomic.Int64
	cache.query = func(ctx context.Context, path string) (reactionCounts, error) {
		reads.Add(1)
		return app.queryReactionCounts(ctx, path)
	}
	var workers sync.WaitGroup
	for range 32 {
		workers.Go(func() {
			got, err := cache.lookup(t.Context(), path)
			assert.NoError(t, err)
			assert.Equal(t, reactionCounts("{}"), got)
		})
	}
	workers.Wait()
	require.EqualValues(t, 1, reads.Load())

	for range 32 {
		workers.Go(func() {
			_, err := app.addReaction(t.Context(), path, "🎉")
			assert.NoError(t, err)
			_, err = cache.lookup(t.Context(), path)
			assert.NoError(t, err)
		})
	}
	workers.Wait()
	got, err := cache.lookup(t.Context(), path)
	require.NoError(t, err)
	require.JSONEq(t, `{"🎉":32}`, string(got))
}

func TestReactionRejectedWhenDisabled(t *testing.T) {
	app := &goBlog{cfg: createDefaultTestConfig(t)}
	app.cfg.Blogs = map[string]*configBlog{
		"default": createDefaultBlog(),
	}
	app.cfg.Blogs["default"].reactionsEnabled.Store(true)
	require.NoError(t, app.initConfig(false))
	const path = "/disabled"
	require.NoError(t, app.createPost(&post{Path: path, Blog: "default", Content: "Test"}))

	// Reactions are rejected while disabled for the blog.
	app.cfg.Blogs["default"].reactionsEnabled.Store(false)
	_, err := app.addReaction(t.Context(), path, "❤️")
	require.ErrorIs(t, err, errReactionNotAllowed)
	counts, err := app.reactionLookup().lookup(t.Context(), path)
	require.NoError(t, err)
	require.Equal(t, reactionCounts("{}"), counts)

	// Re-enabling restores them.
	app.cfg.Blogs["default"].reactionsEnabled.Store(true)
	_, err = app.addReaction(t.Context(), path, "❤️")
	require.NoError(t, err)
	counts, err = app.reactionLookup().lookup(t.Context(), path)
	require.NoError(t, err)
	require.JSONEq(t, `{"❤️":1}`, string(counts))
}

func TestReactionFillDuringInvalidation(t *testing.T) {
	for _, invalidation := range []string{"path", "settings"} {
		t.Run(invalidation, func(t *testing.T) {
			app := &goBlog{}
			cache := app.reactionLookup()
			started, resume := make(chan struct{}), make(chan struct{})
			var reads int
			cache.query = func(context.Context, string) (reactionCounts, error) {
				reads++
				if reads == 1 {
					close(started)
					<-resume
					return "old", nil
				}
				return "new", nil
			}
			var reader sync.WaitGroup
			reader.Go(func() {
				_, err := cache.lookup(t.Context(), "/test")
				assert.NoError(t, err)
			})
			<-started
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			_, err := cache.lookup(ctx, "/test")
			assert.ErrorIs(t, err, context.Canceled)
			if invalidation == "path" {
				app.deleteReactionsCache("/test")
			} else {
				app.purgeReactionsCache()
			}
			close(resume)
			reader.Wait()
			got, err := cache.lookup(t.Context(), "/test")
			require.NoError(t, err)
			require.Equal(t, reactionCounts("new"), got)
		})
	}
}

func Test_reactionsConfigurable(t *testing.T) {
	app := &goBlog{
		cfg: createDefaultTestConfig(t),
	}
	app.cfg.Blogs = map[string]*configBlog{
		"default": createDefaultBlog(),
	}

	_ = app.initConfig(false)

	// Test disabling reactions via setting
	err := app.saveBooleanSettingValue(settingNameWithBlog("default", reactionsEnabledSetting), false)
	require.NoError(t, err)
	app.cfg.Blogs["default"].reactionsEnabled.Store(false) // Sync config
	assert.False(t, app.reactionsEnabled("default"))

	// Re-enable
	err = app.saveBooleanSettingValue(settingNameWithBlog("default", reactionsEnabledSetting), true)
	require.NoError(t, err)
	app.cfg.Blogs["default"].reactionsEnabled.Store(true) // Sync config
	assert.True(t, app.reactionsEnabled("default"))

	// Create a post
	p := &post{
		Path:    "/testpost",
		Content: "test",
		Status:  statusPublished,
		Blog:    "default",
	}
	err = app.createPost(p)
	require.NoError(t, err)

	// Default reactions: ❤️, 👍, 🎉, 😂, 😱
	// Test adding a custom reaction via setting with spaces and empty entries
	err = app.saveAllowedReactions("default", " 🔥 , 🚀 ,, ")
	require.NoError(t, err)

	// Old default reaction should now fail
	_, err = app.addReaction(t.Context(), p.Path, "❤️")
	assert.ErrorContains(t, err, "not allowed")

	// New custom reactions should work
	_, err = app.addReaction(t.Context(), p.Path, "🔥")
	assert.NoError(t, err)
	_, err = app.addReaction(t.Context(), p.Path, "🚀")
	assert.NoError(t, err)

	// Check if reaction counts are correct
	reacts, err := app.reactionLookup().lookup(t.Context(), p.Path)
	require.NoError(t, err)
	assert.Contains(t, string(reacts), "\"🔥\":1")
	assert.Contains(t, string(reacts), "\"🚀\":1")

	// Test reordering/removing
	err = app.saveAllowedReactions("default", "🔥🔥,🚀")
	require.NoError(t, err)

	// A stored reaction that is a substring of an allowed one must be filtered out.
	_, err = app.addReaction(t.Context(), p.Path, "🔥")
	assert.ErrorContains(t, err, "not allowed")

	// Only 🚀 should be returned
	reacts, err = app.reactionLookup().lookup(t.Context(), p.Path)
	require.NoError(t, err)
	assert.Equal(t, "{\"🚀\":1}", string(reacts))
}

func Test_reactionsHighLevel(t *testing.T) {
	app := &goBlog{
		cfg: createDefaultTestConfig(t),
	}
	app.cfg.Blogs = map[string]*configBlog{
		"default": createDefaultBlog(),
	}
	app.cfg.Blogs["default"].reactionsEnabled.Store(true)

	_ = app.initConfig(false)

	// Send unsuccessful reaction
	form := url.Values{
		"reaction": {"❤️"},
		"path":     {"/testpost"},
	}
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	app.postReaction(rec, req)
	assert.Equal(t, http.StatusBadRequest, rec.Code)

	// Create a post
	p := &post{
		Path:    "/testpost",
		Content: "test",
		Blog:    "default",
	}
	err := app.createPost(p)
	require.NoError(t, err)

	// Send successful reaction
	form = url.Values{
		"reaction": {"❤️"},
		"path":     {"/testpost"},
	}
	req = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = httptest.NewRecorder()
	app.postReaction(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.JSONEq(t, `{"❤️":1}`, rec.Body.String())
	assert.Equal(t, "no-store", rec.Header().Get(cacheControl))

	// Check if reaction count is 1
	req = httptest.NewRequest(http.MethodGet, "/?path=/testpost", nil)
	rec = httptest.NewRecorder()
	app.getReactions(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "{\"❤️\":1}", rec.Body.String())

	// Get reactions for a non-existing post
	req = httptest.NewRequest(http.MethodGet, "/?path=/non-existing-post", nil)
	rec = httptest.NewRecorder()
	app.getReactions(rec, req)
	assert.Equal(t, http.StatusBadRequest, rec.Code) // Should fail because post not found

	// A missing path is a bad request
	rec = httptest.NewRecorder()
	app.getReactions(rec, httptest.NewRequest(http.MethodGet, "/reactions", nil))
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}
