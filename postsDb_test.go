package main

import (
	"testing"
	"time"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_postsPublishedDateRangeTimezone(t *testing.T) {
	oldLocal := time.Local
	time.Local = time.FixedZone("UTC+2", 2*60*60)
	t.Cleanup(func() { time.Local = oldLocal })

	app := &goBlog{cfg: createDefaultTestConfig(t)}
	require.NoError(t, app.initConfig(false))

	for path, published := range map[string]string{
		"/a": "2020-12-31T21:59:59Z", // 2020-12-31 23:59:59 local
		"/b": "2020-12-31T22:00:00Z", // 2021-01-01 00:00:00 local
		"/c": "2021-01-31T22:00:00Z", // 2021-02-01 00:00:00 local
		"/d": "2021-02-28T22:00:00Z", // 2021-03-01 00:00:00 local
		"/e": "",                     // no date
	} {
		err := app.db.savePost(&post{
			Path:       path,
			Content:    "Date filter test",
			Published:  published,
			Blog:       app.cfg.DefaultBlog,
			Section:    "test",
			Status:     statusPublished,
			Visibility: visibilityPublic,
		}, &postCreationOptions{isNew: true})
		require.NoError(t, err)
	}

	count := func(cfg *postsRequestConfig) int {
		t.Helper()
		n, err := app.db.countPosts(cfg)
		require.NoError(t, err)
		return n
	}

	cfg := func(year, month, day int, before time.Time) *postsRequestConfig {
		return &postsRequestConfig{
			blogs:           []string{app.cfg.DefaultBlog},
			status:          []postStatus{statusPublished},
			visibility:      []postVisibility{visibilityPublic},
			publishedYear:   year,
			publishedMonth:  month,
			publishedDay:    day,
			publishedBefore: before,
		}
	}

	assert.Equal(t, 1, count(cfg(2020, 0, 0, time.Time{})))
	assert.Equal(t, 3, count(cfg(2021, 0, 0, time.Time{})))
	assert.Equal(t, 1, count(cfg(2021, 1, 0, time.Time{})))
	assert.Equal(t, 1, count(cfg(2021, 2, 0, time.Time{})))
	assert.Equal(t, 1, count(cfg(2021, 3, 0, time.Time{})))
	assert.Equal(t, 1, count(cfg(2021, 1, 1, time.Time{})))
	assert.Equal(t, 1, count(cfg(2020, 12, 31, time.Time{})))
	assert.Equal(t, 1, count(cfg(0, 2, 0, time.Time{})))
	assert.Equal(t, 3, count(cfg(0, 0, 1, time.Time{})))
	assert.Equal(t, 3, count(cfg(2021, 0, 1, time.Time{})))
	assert.Equal(t, 0, count(cfg(2021, 13, 0, time.Time{})))
	assert.Equal(t, 0, count(cfg(2021, 5, 32, time.Time{})))
	assert.Equal(t, 0, count(cfg(2021, 0, 32, time.Time{})))
	assert.Equal(t, 0, count(cfg(10000, 0, 0, time.Time{})))
	assert.Equal(t, 0, count(cfg(-1, 0, 0, time.Time{})))
	// Empty published dates must not match publishedBefore.
	before := time.Date(2020, 12, 31, 22, 0, 0, 0, time.UTC)
	assert.Equal(t, 1, count(cfg(0, 0, 0, before)))

	// Same stored timestamps, different local timezone.
	time.Local = time.UTC
	assert.Equal(t, 2, count(cfg(2020, 0, 0, time.Time{})))
	assert.Equal(t, 2, count(cfg(2021, 0, 0, time.Time{})))
	assert.Equal(t, 1, count(cfg(2021, 1, 0, time.Time{})))
	assert.Equal(t, 1, count(cfg(2021, 2, 0, time.Time{})))
	assert.Equal(t, 0, count(cfg(2021, 0, 1, time.Time{})))
	assert.Equal(t, 1, count(cfg(0, 0, 0, before)))
}

func Test_postsPublishedDateRangeDST(t *testing.T) {
	tests := []struct {
		location string
		year     int
		month    int
		posts    map[string]string
		expected []struct {
			day  int
			want int
		}
	}{
		{
			location: "America/Santiago",
			year:     2024,
			month:    9,
			posts: map[string]string{
				"/before": "2024-09-08T03:30:00Z", // 2024-09-07 23:30 -04
				"/start":  "2024-09-08T04:00:00Z", // 2024-09-08 01:00 -03 (midnight skipped)
				"/end":    "2024-09-09T02:59:59Z", // 2024-09-08 23:59:59 -03
				"/next":   "2024-09-09T03:00:00Z", // 2024-09-09 00:00 -03
			},
			expected: []struct {
				day  int
				want int
			}{
				{7, 1},
				{8, 2},
				{9, 1},
			},
		},
		{
			location: "Asia/Amman",
			year:     2015,
			month:    10,
			posts: map[string]string{
				"/a": "2015-10-29T20:30:00Z", // 2015-10-29 23:30 +03
				"/b": "2015-10-29T21:30:00Z", // 2015-10-30 00:30 +03 (first midnight)
				"/c": "2015-10-29T22:30:00Z", // 2015-10-30 00:30 +02 (second midnight)
				"/d": "2015-10-30T21:00:00Z", // 2015-10-30 23:00 +02
				"/e": "2015-10-30T22:00:00Z", // 2015-10-31 00:00 +02
			},
			expected: []struct {
				day  int
				want int
			}{
				{29, 1},
				{30, 3},
				{31, 1},
			},
		},
		{
			location: "Pacific/Apia",
			year:     2011,
			month:    12,
			posts: map[string]string{
				"/a": "2011-12-29T10:30:00Z", // 2011-12-29 00:30 -10
				"/b": "2011-12-30T09:30:00Z", // 2011-12-29 23:30 -10
				"/c": "2011-12-30T10:30:00Z", // 2011-12-31 00:30 +14 (Dec 30 skipped)
			},
			expected: []struct {
				day  int
				want int
			}{
				{29, 2},
				{30, 0},
				{31, 1},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.location, func(t *testing.T) {
			loc, err := time.LoadLocation(tt.location)
			if err != nil {
				t.Skipf("timezone data not available: %v", err)
			}
			oldLocal := time.Local
			time.Local = loc
			t.Cleanup(func() { time.Local = oldLocal })

			app := &goBlog{cfg: createDefaultTestConfig(t)}
			require.NoError(t, app.initConfig(false))

			for path, published := range tt.posts {
				err := app.db.savePost(&post{
					Path:       path,
					Content:    "DST filter test",
					Published:  published,
					Blog:       app.cfg.DefaultBlog,
					Section:    "test",
					Status:     statusPublished,
					Visibility: visibilityPublic,
				}, &postCreationOptions{isNew: true})
				require.NoError(t, err)
			}

			count := func(year, month, day int) int {
				t.Helper()
				n, err := app.db.countPosts(&postsRequestConfig{
					blogs:          []string{app.cfg.DefaultBlog},
					status:         []postStatus{statusPublished},
					visibility:     []postVisibility{visibilityPublic},
					publishedYear:  year,
					publishedMonth: month,
					publishedDay:   day,
				})
				require.NoError(t, err)
				return n
			}

			for _, expected := range tt.expected {
				assert.Equal(t, expected.want, count(tt.year, tt.month, expected.day), "day %d", expected.day)
			}
			assert.Equal(t, len(tt.posts), count(tt.year, tt.month, 0), "month")
			assert.Equal(t, len(tt.posts), count(tt.year, 0, 0), "year")
		})
	}
}

func Test_postsArchiveQueryUsesPublishedIndex(t *testing.T) {
	app := &goBlog{cfg: createDefaultTestConfig(t)}
	require.NoError(t, app.initConfig(false))
	cfg := &postsRequestConfig{
		blogs:          []string{app.cfg.DefaultBlog},
		status:         []postStatus{statusPublished},
		visibility:     []postVisibility{visibilityPublic},
		publishedYear:  2021,
		publishedMonth: 6,
		publishedDay:   15,
	}
	q, args, err := buildPostsQueryWithOrder(cfg, "1", false)
	require.NoError(t, err)
	rows, err := app.db.Query("explain query plan select count(*) from ("+q+")", args...)
	require.NoError(t, err)
	defer rows.Close()
	var plan string
	for rows.Next() {
		var a, b, c int
		var detail string
		require.NoError(t, rows.Scan(&a, &b, &c, &detail))
		plan += detail + "\n"
	}
	require.NoError(t, rows.Err())
	assert.Contains(t, plan, "index_posts_published_filter")
}

func BenchmarkArchiveFilter(b *testing.B) {
	app := &goBlog{cfg: createDefaultTestConfig(b)}
	require.NoError(b, app.initConfig(false))
	_, err := app.db.Exec(`with recursive ids(i) as (
		select 1 union all select i+1 from ids where i < 10000
	) insert into posts(path, blog, section, status, visibility, published, content)
	select '/post/' || i, ?, 'posts', 'published', 'public',
		strftime('%Y-%m-%dT%H:%M:%SZ', '2020-01-01', '+' || (i * 2) || ' hours'), 'post' from ids`, app.cfg.DefaultBlog)
	require.NoError(b, err)
	cfg := &postsRequestConfig{
		blogs:          []string{app.cfg.DefaultBlog},
		status:         []postStatus{statusPublished},
		visibility:     []postVisibility{visibilityPublic},
		publishedYear:  2021,
		publishedMonth: 6,
		publishedDay:   15,
	}
	b.Run("count", func(b *testing.B) {
		for b.Loop() {
			n, err := app.db.countPosts(cfg)
			if err != nil || n == 0 {
				b.Fatalf("count = %d, err = %v", n, err)
			}
		}
	})
	b.Run("firstPage", func(b *testing.B) {
		page := *cfg
		page.limit = 10
		for b.Loop() {
			posts, err := app.getPosts(&page)
			if err != nil || len(posts) != 10 {
				b.Fatalf("unexpected page: %v, err = %v", posts, err)
			}
		}
	})
}

func BenchmarkIndexPagination(b *testing.B) {
	app := &goBlog{cfg: createDefaultTestConfig(b)}
	require.NoError(b, app.initConfig(false))
	_, err := app.db.Exec(`with recursive ids(i) as (
		select 1 union all select i+1 from ids where i < 10000
	) insert into posts(path, blog, section, status, visibility, published, content)
	select '/post/' || i, ?, case i%2 when 0 then 'posts' else 'notes' end,
		'published', 'public', strftime('%Y-%m-%dT%H:%M:%SZ', '2020-01-01', '+' || i || ' hours'), 'post' from ids`, app.cfg.DefaultBlog)
	require.NoError(b, err)
	cfg := &postsRequestConfig{
		blogs: []string{app.cfg.DefaultBlog}, sections: []string{"posts", "notes"},
		status: []postStatus{statusPublished}, visibility: []postVisibility{visibilityPublic}, priorityOrder: true,
	}
	b.Run("count", func(b *testing.B) {
		for b.Loop() {
			n, err := app.db.countPosts(cfg)
			if err != nil || n != 10000 {
				b.Fatalf("count = %d, err = %v", n, err)
			}
		}
	})
	b.Run("firstPage", func(b *testing.B) {
		page := *cfg
		page.limit = 10
		for b.Loop() {
			posts, err := app.getPosts(&page)
			if err != nil || len(posts) != 10 || posts[0].Path != "/post/10000" {
				b.Fatalf("unexpected page: %v, err = %v", posts, err)
			}
		}
	})
}

func Test_taxonomyCounts(t *testing.T) {
	app := &goBlog{cfg: createDefaultTestConfig(t)}
	require.NoError(t, app.initConfig(false))
	save := func(path, blog string, status postStatus, visibility postVisibility, tags ...string) {
		t.Helper()
		require.NoError(t, app.db.savePost(&post{
			Path: path, Blog: blog, Status: status, Visibility: visibility,
			Parameters: map[string][]string{"tags": tags, "series": {"Other"}},
		}, &postCreationOptions{isNew: true}))
	}
	save("/a", "default", statusPublished, visibilityPublic, "Bike", "Bike", "apples", "")
	save("/b", "default", statusPublished, visibilityPublic, "bike", "Zebra")
	save("/c", "default", statusDraft, visibilityPublic, "Draft")
	save("/d", "default", statusPublished, visibilityUnlisted, "Unlisted")
	save("/e", "other", statusPublished, visibilityPublic, "Other blog")

	counts, err := app.db.taxonomyCounts("default", "tags")
	require.NoError(t, err)
	require.Equal(t, []taxonomyCount{{"Bike", 2}, {"apples", 1}, {"Zebra", 1}}, counts)
}

func TestPostSearch(t *testing.T) {
	app := &goBlog{cfg: createDefaultTestConfig(t)}
	require.NoError(t, app.initConfig(false))
	for path, content := range map[string]string{
		"/name":  "Jan-Lukas writes about SQLite",
		"/other": "Jan writes with Lukas",
	} {
		require.NoError(t, app.db.savePost(&post{
			Path: path, Blog: "default", Status: statusPublished, Visibility: visibilityPublic, Content: content,
		}, &postCreationOptions{isNew: true}))
	}

	for _, tc := range []struct {
		search string
		paths  []string
	}{
		{"Jan-Lukas", []string{"/name"}},
		{"SQLite Jan-Lukas", []string{"/name"}},
		{`Jan-Lukas"`, []string{"/name"}},
		{"Jan-Missing", nil},
		{"!!!", nil},
		{"Jan Lukas", []string{"/name", "/other"}},
		{`"Jan Lukas" OR wit*`, []string{"/name", "/other"}},
	} {
		t.Run(tc.search, func(t *testing.T) {
			cfg := &postsRequestConfig{search: tc.search}
			count, err := app.db.countPosts(cfg)
			require.NoError(t, err)
			require.Equal(t, len(tc.paths), count)
			posts, err := app.getPosts(cfg)
			require.NoError(t, err)
			var paths []string
			for _, p := range posts {
				paths = append(paths, p.Path)
			}
			require.ElementsMatch(t, tc.paths, paths)
		})
	}
}

func Test_postsDb(t *testing.T) {
	is := assert.New(t)
	must := require.New(t)

	app := &goBlog{
		cfg: createDefaultTestConfig(t),
	}
	app.cfg.Blogs = map[string]*configBlog{
		"en": {
			Sections: map[string]*configSection{
				"test":  {},
				"micro": {},
			},
		},
	}

	_ = app.initConfig(false)

	now := toLocalSafe(time.Now().String())
	nowPlus1Hour := toLocalSafe(time.Now().Add(1 * time.Hour).String())

	// Save post
	err := app.db.savePost(&post{
		Path:       "/test/abc",
		Content:    "ABC",
		Published:  now,
		Updated:    nowPlus1Hour,
		Blog:       "en",
		Section:    "test",
		Status:     statusDraft,
		Visibility: visibilityPublic,
		Parameters: map[string][]string{
			"title": {"Title"},
			"tags":  {"C", "A", "B"},
			"empty": {},
		},
	}, &postCreationOptions{isNew: true})
	must.NoError(err)

	// Check post
	p, err := app.getPost("/test/abc")
	must.NoError(err)
	is.Equal("/test/abc", p.Path)
	is.Equal("ABC", p.Content)
	is.Equal(now, p.Published)
	is.Equal(nowPlus1Hour, p.Updated)
	is.Equal("en", p.Blog)
	is.Equal("test", p.Section)
	is.Equal(statusDraft, p.Status)
	is.Equal("Title", p.Title())
	is.Equal([]string{"C", "A", "B"}, p.Parameters["tags"])

	// Check drafts
	drafts, _ := app.getPosts(&postsRequestConfig{
		blogs:  []string{"en"},
		status: []postStatus{statusDraft},
	})
	is.Len(drafts, 1)

	// Check by parameter
	count, err := app.db.countPosts(&postsRequestConfig{parameter: "tags"})
	must.NoError(err)
	is.Equal(1, count)
	count, err = app.db.countPosts(&postsRequestConfig{parameter: "empty"})
	must.NoError(err)
	is.Equal(0, count)

	// Check by multiple parameters
	count, err = app.db.countPosts(&postsRequestConfig{anyParams: []string{"tags", "title"}})
	must.NoError(err)
	is.Equal(1, count)

	// Check by taxonomy
	count, err = app.db.countPosts(&postsRequestConfig{taxonomy: &configTaxonomy{Name: "tags"}})
	must.NoError(err)
	is.Equal(1, count)

	// Check by taxonomy value
	count, err = app.db.countPosts(&postsRequestConfig{taxonomy: &configTaxonomy{Name: "tags"}, taxonomyValue: "A"})
	must.NoError(err)
	is.Equal(1, count)

	// Delete post
	err = app.deletePost("/test/abc")
	must.NoError(err)

	// Check if post is marked as deleted
	count, err = app.db.countPosts(&postsRequestConfig{status: []postStatus{statusDraft}})
	must.NoError(err)
	is.Equal(0, count)
	count, err = app.db.countPosts(&postsRequestConfig{status: []postStatus{statusDraftDeleted}})
	must.NoError(err)
	is.Equal(1, count)

	// Delete post again
	err = app.deletePost("/test/abc")
	must.NoError(err)

	// Check that there is no post
	count, err = app.db.countPosts(&postsRequestConfig{})
	must.NoError(err)
	is.Equal(0, count)

	// Save published post
	err = app.db.savePost(&post{
		Path:       "/test/abc",
		Content:    "ABC",
		Published:  "2021-06-10 10:00:00",
		Updated:    "2021-06-15 10:00:00",
		Blog:       "en",
		Section:    "test",
		Status:     statusPublished,
		Visibility: visibilityPublic,
		Parameters: map[string][]string{
			"tags": {"Test", "Blog", "A"},
		},
	}, &postCreationOptions{isNew: true})
	must.NoError(err)

	// Check that there is a new post
	count, err = app.db.countPosts(&postsRequestConfig{})
	must.NoError(err)
	is.Equal(1, count)

	// Check based on offset
	count, err = app.db.countPosts(&postsRequestConfig{limit: 10, offset: 1})
	must.NoError(err)
	is.Equal(0, count)

	// Check random post path
	rp, err := app.getRandomPostPath("en")
	if is.NoError(err) {
		is.Equal("/test/abc", rp)
	}

	// Check taxonomies
	tags, err := app.db.allTaxonomyValues("en", "tags")
	if is.NoError(err) {
		is.Len(tags, 3)
		is.Equal([]string{"A", "Blog", "Test"}, tags)
	}

	// Check based on date
	count, err = app.db.countPosts(&postsRequestConfig{
		publishedYear: 2020,
	})
	if is.NoError(err) {
		is.Equal(0, count)
	}

	count, err = app.db.countPosts(&postsRequestConfig{
		publishedYear: 2021,
	})
	if is.NoError(err) {
		is.Equal(1, count)
	}

	count, err = app.db.countPosts(&postsRequestConfig{
		publishedMonth: 5,
	})
	if is.NoError(err) {
		is.Equal(0, count)
	}

	count, err = app.db.countPosts(&postsRequestConfig{
		publishedMonth: 6,
	})
	if is.NoError(err) {
		is.Equal(1, count)
	}

	count, err = app.db.countPosts(&postsRequestConfig{
		publishedDay: 15,
	})
	if is.NoError(err) {
		is.Equal(0, count)
	}

	count, err = app.db.countPosts(&postsRequestConfig{
		publishedDay: 10,
	})
	if is.NoError(err) {
		is.Equal(1, count)
	}

	// Check based on tags
	count, err = app.db.countPosts(&postsRequestConfig{
		parameter:      "tags",
		parameterValue: "ABC",
	})
	if is.NoError(err) {
		is.Equal(0, count)
	}

	count, err = app.db.countPosts(&postsRequestConfig{
		parameter:      "tags",
		parameterValue: "Blog",
	})
	if is.NoError(err) {
		is.Equal(1, count)
	}

	// Check that post is already present
	err = app.db.savePost(&post{
		Path:      "/test/abc",
		Content:   "ABCD",
		Published: "2021-06-10 10:00:00",
		Updated:   "2021-06-15 10:00:00",
		Blog:      "en",
		Section:   "test",
		Status:    statusPublished,
	}, &postCreationOptions{isNew: true})
	must.Error(err)
}

func Test_ftsWithoutTitle(t *testing.T) {
	// Added because there was a bug where there were no search results without title

	app := &goBlog{
		cfg: createDefaultTestConfig(t),
	}
	_ = app.initConfig(false)

	err := app.db.savePost(&post{
		Path:      "/test/abc",
		Content:   "ABC",
		Published: toLocalSafe(time.Now().String()),
		Updated:   toLocalSafe(time.Now().Add(1 * time.Hour).String()),
		Blog:      "en",
		Section:   "test",
		Status:    statusDraft,
	}, &postCreationOptions{isNew: true})
	require.NoError(t, err)

	ps, err := app.getPosts(&postsRequestConfig{
		search: "ABC",
	})
	assert.NoError(t, err)
	assert.Len(t, ps, 1)
}

func Test_postsPriority(t *testing.T) {
	// Added because there was a bug where there were no search results without title

	app := &goBlog{
		cfg: createDefaultTestConfig(t),
	}
	_ = app.initConfig(false)

	err := app.db.savePost(&post{
		Path:      "/test/abc",
		Content:   "ABC",
		Published: toLocalSafe(time.Now().String()),
		Blog:      "en",
		Section:   "test",
		Status:    statusPublished,
	}, &postCreationOptions{isNew: true})
	require.NoError(t, err)

	err = app.db.savePost(&post{
		Path:      "/test/def",
		Content:   "DEF",
		Published: toLocalSafe(time.Now().String()),
		Blog:      "en",
		Section:   "test",
		Status:    statusPublished,
		Priority:  1,
	}, &postCreationOptions{isNew: true})
	require.NoError(t, err)

	ps, err := app.getPosts(&postsRequestConfig{
		priorityOrder: true,
	})
	require.NoError(t, err)

	if assert.Len(t, ps, 2) {
		post1 := ps[0]

		assert.Equal(t, "/test/def", post1.Path)
		assert.Equal(t, 1, post1.Priority)

		post2 := ps[1]

		assert.Equal(t, "/test/abc", post2.Path)
		assert.Equal(t, 0, post2.Priority)
	}
}

func Test_usesOfMediaFile(t *testing.T) {
	app := &goBlog{
		cfg: createDefaultTestConfig(t),
	}
	_ = app.initConfig(false)

	err := app.db.savePost(&post{
		Path:      "/test/abc",
		Content:   "ABC test.jpg DEF",
		Published: toLocalSafe(time.Now().Add(-1 * time.Hour).String()),
		Blog:      "en",
		Section:   "test",
		Status:    statusDraft,
	}, &postCreationOptions{isNew: true})
	require.NoError(t, err)

	err = app.db.savePost(&post{
		Path:      "/test/def",
		Content:   "ABCDEF",
		Published: toLocalSafe(time.Now().String()),
		Blog:      "en",
		Section:   "test",
		Status:    statusDraft,
		Parameters: map[string][]string{
			"test": {
				"https://example.com/test.jpg",
			},
		},
	}, &postCreationOptions{isNew: true})
	require.NoError(t, err)

	err = app.db.savePost(&post{
		Path:      "/test/hij",
		Content:   "ABCDEF",
		Published: toLocalSafe(time.Now().String()),
		Blog:      "en",
		Section:   "test",
		Status:    statusDraft,
	}, &postCreationOptions{isNew: true})
	require.NoError(t, err)

	results, err := app.getPosts(&postsRequestConfig{
		usesFile: "test.jpg",
	})
	require.NoError(t, err)
	if assert.Len(t, results, 2) {
		assert.Equal(t, "/test/def", results[0].Path)
		assert.Equal(t, "/test/abc", results[1].Path)
	}
}

func Test_replaceParams(t *testing.T) {
	app := &goBlog{
		cfg: createDefaultTestConfig(t),
	}
	_ = app.initConfig(false)

	err := app.db.savePost(&post{
		Path:    "/test/abc",
		Content: "ABC",
		Parameters: map[string][]string{
			"test": {
				"ABC", "DEF", "GHI",
			},
		},
	}, &postCreationOptions{isNew: true})
	require.NoError(t, err)

	err = app.db.replacePostParam("/test/abc", "test", []string{"DEF", "123", "456"})
	require.NoError(t, err)

	_, err = app.db.Exec(`create temp trigger reject_value before update on post_parameters
		when new.value = 'reject' begin select raise(abort, 'rejected value'); end`)
	require.NoError(t, err)
	err = app.db.replacePostParam("/test/abc", "test", []string{"partial", "reject", "456"})
	require.ErrorContains(t, err, "rejected value")
	require.NoError(t, app.db.replacePostParam("/test/abc", "other", []string{"retry"}))

	p, err := app.getPost("/test/abc")
	require.NoError(t, err)

	if assert.NotNil(t, p) {
		assert.Len(t, p.Parameters["test"], 3)
		union := lo.Union(p.Parameters["test"], []string{"DEF", "123", "456"})
		assert.Len(t, union, 3)
	}
}

func Test_postDeletesParams(t *testing.T) {
	app := &goBlog{
		cfg: createDefaultTestConfig(t),
	}

	_ = app.initConfig(false)

	err := app.createPost(&post{
		Path:    "/test/abc",
		Content: "ABC",
		Parameters: map[string][]string{
			"test": {
				"ABC", "DEF", "GHI",
			},
		},
	})
	require.NoError(t, err)

	// Delete the first time (mark as delete)
	err = app.deletePost("/test/abc")
	require.NoError(t, err)

	row, err := app.db.QueryRow("select count(*) from post_parameters where path = ? and parameter = ?", "/test/abc", "test")
	require.NoError(t, err)

	var count int
	err = row.Scan(&count)
	require.NoError(t, err)

	assert.Equal(t, 3, count)

	// Delete the second time (actually delete)
	err = app.deletePost("/test/abc")
	require.NoError(t, err)

	row, err = app.db.QueryRow("select count(*) from post_parameters where path = ? and parameter = ?", "/test/abc", "test")
	require.NoError(t, err)

	err = row.Scan(&count)
	require.NoError(t, err)

	assert.Equal(t, 0, count)
}

func Test_checkPost(t *testing.T) {
	app := &goBlog{
		cfg: createDefaultTestConfig(t),
	}
	_ = app.initConfig(false)

	t.Run("New post should get published date", func(t *testing.T) {
		p := &post{}
		app.checkPost(p, true, false)

		assert.NotEmpty(t, p.Published)
	})

	t.Run("New post with path should get no published date", func(t *testing.T) {
		p := &post{
			Path: "/abc",
		}
		app.checkPost(p, true, false)

		assert.Empty(t, p.Published)
	})

	t.Run("Updated post with past published date should get updated date", func(t *testing.T) {
		p := &post{
			Published: time.Now().Local().Add(-1 * time.Hour).Format(time.RFC3339),
		}
		app.checkPost(p, false, false)

		assert.NotEmpty(t, p.Updated)
	})

	t.Run("Updated post with future published date should get no updated date", func(t *testing.T) {
		p := &post{
			Published: time.Now().Local().Add(time.Hour).Format(time.RFC3339),
		}
		app.checkPost(p, false, false)

		assert.Empty(t, p.Updated)
	})

	t.Run("Updated post with updated date should get new updated date", func(t *testing.T) {
		oldUpdate := time.Now().Local().Add(-1 * time.Hour).Format(time.RFC3339)
		p := &post{
			Published: time.Now().Local().Add(-2 * time.Hour).Format(time.RFC3339),
			Updated:   oldUpdate,
		}
		app.checkPost(p, false, false)

		assert.NotEmpty(t, p.Updated)
		assert.NotEqual(t, oldUpdate, p.Updated)
	})

	t.Run("Updated post with just updated date should get new updated date", func(t *testing.T) {
		oldUpdate := time.Now().Local().Add(-1 * time.Hour).Format(time.RFC3339)
		p := &post{
			Updated: oldUpdate,
		}
		app.checkPost(p, false, false)

		assert.Empty(t, p.Published)
		assert.NotEmpty(t, p.Updated)
		assert.NotEqual(t, oldUpdate, p.Updated)
	})

	t.Run("Invalid status should throw error", func(t *testing.T) {
		p := &post{
			Status: "unlisted",
		}
		err := app.checkPost(p, true, false)

		assert.ErrorContains(t, err, "invalid post status")
	})

	t.Run("Invalid visibility should throw error", func(t *testing.T) {
		p := &post{
			Visibility: "published",
		}
		err := app.checkPost(p, true, false)

		assert.ErrorContains(t, err, "invalid post visibility")
	})

}

func Test_updatePostParameters(t *testing.T) {
	app := &goBlog{
		cfg: createDefaultTestConfig(t),
	}
	_ = app.initConfig(false)

	// Create initial post with parameters
	err := app.db.savePost(&post{
		Path:    "/test/params",
		Content: "Test",
		Blog:    "en",
		Section: "test",
		Status:  statusPublished,
		Parameters: map[string][]string{
			"tags":  {"A", "B", "C"},
			"title": {"Original Title"},
		},
	}, &postCreationOptions{isNew: true})
	require.NoError(t, err)

	t.Run("Unchanged parameters are preserved", func(t *testing.T) {
		err := app.db.savePost(&post{
			Path:    "/test/params",
			Content: "Updated content",
			Blog:    "en",
			Section: "test",
			Status:  statusPublished,
			Parameters: map[string][]string{
				"tags":  {"A", "B", "C"},
				"title": {"Original Title"},
			},
		}, &postCreationOptions{oldPath: "/test/params"})
		require.NoError(t, err)

		p, err := app.getPost("/test/params")
		require.NoError(t, err)
		assert.Equal(t, "Updated content", p.Content)
		assert.Equal(t, []string{"A", "B", "C"}, p.Parameters["tags"])
		assert.Equal(t, []string{"Original Title"}, p.Parameters["title"])
	})

	t.Run("Add new parameter", func(t *testing.T) {
		err := app.db.savePost(&post{
			Path:    "/test/params",
			Content: "Test",
			Blog:    "en",
			Section: "test",
			Status:  statusPublished,
			Parameters: map[string][]string{
				"tags":     {"A", "B", "C"},
				"title":    {"Original Title"},
				"subtitle": {"New Subtitle"},
			},
		}, &postCreationOptions{oldPath: "/test/params"})
		require.NoError(t, err)

		p, err := app.getPost("/test/params")
		require.NoError(t, err)
		assert.Equal(t, []string{"A", "B", "C"}, p.Parameters["tags"])
		assert.Equal(t, []string{"Original Title"}, p.Parameters["title"])
		assert.Equal(t, []string{"New Subtitle"}, p.Parameters["subtitle"])
	})

	t.Run("Remove a parameter", func(t *testing.T) {
		err := app.db.savePost(&post{
			Path:    "/test/params",
			Content: "Test",
			Blog:    "en",
			Section: "test",
			Status:  statusPublished,
			Parameters: map[string][]string{
				"tags":  {"A", "B", "C"},
				"title": {"Original Title"},
			},
		}, &postCreationOptions{oldPath: "/test/params"})
		require.NoError(t, err)

		p, err := app.getPost("/test/params")
		require.NoError(t, err)
		assert.Equal(t, []string{"A", "B", "C"}, p.Parameters["tags"])
		assert.Equal(t, []string{"Original Title"}, p.Parameters["title"])
		assert.Empty(t, p.Parameters["subtitle"])
	})

	t.Run("Change value order", func(t *testing.T) {
		err := app.db.savePost(&post{
			Path:    "/test/params",
			Content: "Test",
			Blog:    "en",
			Section: "test",
			Status:  statusPublished,
			Parameters: map[string][]string{
				"tags":  {"C", "A", "B"},
				"title": {"Original Title"},
			},
		}, &postCreationOptions{oldPath: "/test/params"})
		require.NoError(t, err)

		p, err := app.getPost("/test/params")
		require.NoError(t, err)
		assert.Equal(t, []string{"C", "A", "B"}, p.Parameters["tags"])
	})

	t.Run("Add and remove values", func(t *testing.T) {
		err := app.db.savePost(&post{
			Path:    "/test/params",
			Content: "Test",
			Blog:    "en",
			Section: "test",
			Status:  statusPublished,
			Parameters: map[string][]string{
				"tags":  {"C", "D", "E"},
				"title": {"New Title"},
			},
		}, &postCreationOptions{oldPath: "/test/params"})
		require.NoError(t, err)

		p, err := app.getPost("/test/params")
		require.NoError(t, err)
		assert.Equal(t, []string{"C", "D", "E"}, p.Parameters["tags"])
		assert.Equal(t, []string{"New Title"}, p.Parameters["title"])
	})

	t.Run("Remove all parameters", func(t *testing.T) {
		err := app.db.savePost(&post{
			Path:    "/test/params",
			Content: "Test",
			Blog:    "en",
			Section: "test",
			Status:  statusPublished,
		}, &postCreationOptions{oldPath: "/test/params"})
		require.NoError(t, err)

		p, err := app.getPost("/test/params")
		require.NoError(t, err)
		assert.Empty(t, p.Parameters)
	})

	t.Run("Add parameters from empty", func(t *testing.T) {
		err := app.db.savePost(&post{
			Path:    "/test/params",
			Content: "Test",
			Blog:    "en",
			Section: "test",
			Status:  statusPublished,
			Parameters: map[string][]string{
				"tags": {"X", "Y"},
			},
		}, &postCreationOptions{oldPath: "/test/params"})
		require.NoError(t, err)

		p, err := app.getPost("/test/params")
		require.NoError(t, err)
		assert.Equal(t, []string{"X", "Y"}, p.Parameters["tags"])
	})

	t.Run("Update with path change", func(t *testing.T) {
		err := app.db.savePost(&post{
			Path:    "/test/params-new",
			Content: "Test",
			Blog:    "en",
			Section: "test",
			Status:  statusPublished,
			Parameters: map[string][]string{
				"tags":  {"X", "Z"},
				"title": {"Moved Post"},
			},
		}, &postCreationOptions{oldPath: "/test/params"})
		require.NoError(t, err)

		_, err = app.getPost("/test/params")
		assert.Error(t, err)

		p, err := app.getPost("/test/params-new")
		require.NoError(t, err)
		assert.Equal(t, []string{"X", "Z"}, p.Parameters["tags"])
		assert.Equal(t, []string{"Moved Post"}, p.Parameters["title"])
	})

	t.Run("Empty values are filtered out", func(t *testing.T) {
		err := app.db.savePost(&post{
			Path:    "/test/params-new",
			Content: "Test",
			Blog:    "en",
			Section: "test",
			Status:  statusPublished,
			Parameters: map[string][]string{
				"tags": {"A", "", "B", ""},
			},
		}, &postCreationOptions{oldPath: "/test/params-new"})
		require.NoError(t, err)

		p, err := app.getPost("/test/params-new")
		require.NoError(t, err)
		assert.Equal(t, []string{"A", "B"}, p.Parameters["tags"])
	})
}

func Test_postsDb_anyParams(t *testing.T) {
	app := &goBlog{
		cfg: createDefaultTestConfig(t),
	}
	app.cfg.Blogs = map[string]*configBlog{
		"en": {
			Sections: map[string]*configSection{
				"test": {},
			},
		},
	}
	_ = app.initConfig(false)

	err := app.db.savePost(&post{
		Path:    "/test/post1",
		Content: "Post with tags and title",
		Blog:    "en",
		Section: "test",
		Status:  statusPublished,
		Parameters: map[string][]string{
			"tags":  {"go", "web"},
			"title": {"First Post"},
		},
	}, &postCreationOptions{isNew: true})
	require.NoError(t, err)

	err = app.db.savePost(&post{
		Path:    "/test/post2",
		Content: "Post with only tags",
		Blog:    "en",
		Section: "test",
		Status:  statusPublished,
		Parameters: map[string][]string{
			"tags": {"go"},
		},
	}, &postCreationOptions{isNew: true})
	require.NoError(t, err)

	err = app.db.savePost(&post{
		Path:    "/test/post3",
		Content: "Post with no params",
		Blog:    "en",
		Section: "test",
		Status:  statusPublished,
	}, &postCreationOptions{isNew: true})
	require.NoError(t, err)

	t.Run("getPosts with single anyParam", func(t *testing.T) {
		posts, err := app.getPosts(&postsRequestConfig{anyParams: []string{"title"}})
		require.NoError(t, err)
		assert.Len(t, posts, 1)
		assert.Equal(t, "/test/post1", posts[0].Path)
	})

	t.Run("getPosts with anyParam matching multiple posts", func(t *testing.T) {
		posts, err := app.getPosts(&postsRequestConfig{anyParams: []string{"tags"}})
		require.NoError(t, err)
		assert.Len(t, posts, 2)
	})

	t.Run("getPosts with multiple anyParams", func(t *testing.T) {
		posts, err := app.getPosts(&postsRequestConfig{anyParams: []string{"tags", "title"}})
		require.NoError(t, err)
		assert.Len(t, posts, 2)
	})

	t.Run("getPosts with nonexistent anyParam", func(t *testing.T) {
		posts, err := app.getPosts(&postsRequestConfig{anyParams: []string{"nonexistent"}})
		require.NoError(t, err)
		assert.Empty(t, posts)
	})

	t.Run("countPosts with anyParams", func(t *testing.T) {
		count, err := app.db.countPosts(&postsRequestConfig{anyParams: []string{"tags", "title"}})
		require.NoError(t, err)
		assert.Equal(t, 2, count)
	})
}

func Test_buildPostsQueryParameterMismatch(t *testing.T) {
	// allParams without matching allParamValues must return an error
	_, _, err := buildPostsQuery(&postsRequestConfig{
		allParams: []string{"a"},
	}, "path")
	assert.Error(t, err)

	// Fewer values than parameters must return an error
	_, _, err = buildPostsQuery(&postsRequestConfig{
		allParams:      []string{"a", "b"},
		allParamValues: [][]string{{"1"}},
	}, "path")
	assert.Error(t, err)

	// Matching parameters and values are valid
	_, _, err = buildPostsQuery(&postsRequestConfig{
		allParams:      []string{"a"},
		allParamValues: [][]string{{"1"}},
	}, "path")
	assert.NoError(t, err)

	// Values without parameters must return an error
	_, _, err = buildPostsQuery(&postsRequestConfig{
		allParamValues: [][]string{{"1"}},
	}, "path")
	assert.Error(t, err)

	// Additional single parameter and value are valid
	_, _, err = buildPostsQuery(&postsRequestConfig{
		allParams:      []string{"a"},
		allParamValues: [][]string{{"1"}},
		parameter:      "b",
		parameterValue: "2",
	}, "path")
	assert.NoError(t, err)
}
