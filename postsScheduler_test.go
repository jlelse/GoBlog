package main

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_postsScheduler(t *testing.T) {

	var updateHook, postHook atomic.Int32

	app := &goBlog{
		cfg: createDefaultTestConfig(t),
	}
	app.cfg.Blogs = map[string]*configBlog{
		"en": {
			Sections: map[string]*configSection{
				"test": {},
			},
			Lang: "en",
		},
	}
	app.pPostHooks = append(app.pPostHooks, func(p *post) {
		postHook.Add(1)
	})
	app.pUpdateHooks = append(app.pUpdateHooks, func(p *post) {
		updateHook.Add(1)
	})

	_ = app.initConfig(false)

	err := app.db.savePost(&post{
		Path:       "/test/abc",
		Content:    "ABC",
		Published:  toLocalSafe(time.Now().Add(-1 * time.Hour).String()),
		Blog:       "en",
		Section:    "test",
		Status:     statusScheduled,
		Visibility: visibilityPublic,
	}, &postCreationOptions{isNew: true})
	require.NoError(t, err)

	count, err := app.db.countPosts(&postsRequestConfig{status: []postStatus{statusScheduled}})
	require.NoError(t, err)
	assert.Equal(t, 1, count)

	assert.Equal(t, int32(0), postHook.Load())
	assert.Equal(t, int32(0), updateHook.Load())

	app.checkScheduledPosts()

	count, err = app.db.countPosts(&postsRequestConfig{status: []postStatus{statusScheduled}})
	require.NoError(t, err)
	assert.Equal(t, 0, count)

	require.Eventually(t, func() bool {
		return postHook.Load() == 1
	}, 5*time.Second, 10*time.Millisecond)
	assert.Equal(t, int32(0), updateHook.Load())

	// Check that the published post has no updated date
	p, err := app.db.a.getPost("/test/abc")
	require.NoError(t, err)
	assert.NotEmpty(t, p.Published)
	assert.Empty(t, p.Updated)

}
