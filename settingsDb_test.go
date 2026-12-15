package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/samber/lo"
	"github.com/stretchr/testify/require"
)

func (a *goBlog) setBlogTitle(blog, title string) error {
	return a.saveSettingValue(settingNameWithBlog(blog, blogTitleSetting), title)
}

func (a *goBlog) setBlogDescription(blog, description string) error {
	return a.saveSettingValue(settingNameWithBlog(blog, blogDescriptionSetting), description)
}

func Test_settingsDb_sections(t *testing.T) {
	app := &goBlog{
		cfg: createDefaultTestConfig(t),
	}
	_ = app.initConfig(false)

	require.Len(t, lo.Values(app.cfg.Blogs), 1)

	sections, err := app.getSections(app.cfg.DefaultBlog)
	require.NoError(t, err)
	require.Len(t, lo.Values(sections), 1)

	// Update
	section := lo.Values(sections)[0]
	section.Title = "New Title"
	err = app.saveSection(app.cfg.DefaultBlog, section)
	require.NoError(t, err)

	// Check update
	sections, err = app.getSections(app.cfg.DefaultBlog)
	require.NoError(t, err)
	require.Len(t, lo.Values(sections), 1)
	section = lo.Values(sections)[0]
	require.Equal(t, "New Title", section.Title)

	// New section
	section = &configSection{
		Name:  "new",
		Title: "New section",
	}
	err = app.saveSection(app.cfg.DefaultBlog, section)
	require.NoError(t, err)

	// Check new section count
	sections, err = app.getSections(app.cfg.DefaultBlog)
	require.NoError(t, err)
	require.Len(t, lo.Values(sections), 2)

	// Delete section
	err = app.deleteSection(app.cfg.DefaultBlog, "new")
	require.NoError(t, err)
	sections, err = app.getSections(app.cfg.DefaultBlog)
	require.NoError(t, err)
	require.Len(t, lo.Values(sections), 1)

}

func Test_settingsDb_blogTitleDescription(t *testing.T) {
	app := &goBlog{
		cfg: createDefaultTestConfig(t),
	}
	_ = app.initConfig(false)

	blog := app.cfg.DefaultBlog

	// After initConfig, the default config values are migrated to database
	// So we expect the default "My Blog" and "Welcome to my blog." values
	title, err := app.getBlogTitle(blog)
	require.NoError(t, err)
	require.Equal(t, "My Blog", title)

	description, err := app.getBlogDescription(blog)
	require.NoError(t, err)
	require.Equal(t, "Welcome to my blog.", description)

	// Update title and description
	err = app.setBlogTitle(blog, "Test Blog Title")
	require.NoError(t, err)

	err = app.setBlogDescription(blog, "Test Blog Description")
	require.NoError(t, err)

	// Read back
	title, err = app.getBlogTitle(blog)
	require.NoError(t, err)
	require.Equal(t, "Test Blog Title", title)

	description, err = app.getBlogDescription(blog)
	require.NoError(t, err)
	require.Equal(t, "Test Blog Description", description)

	// Update again
	err = app.setBlogTitle(blog, "Updated Title")
	require.NoError(t, err)

	err = app.setBlogDescription(blog, "Updated Description")
	require.NoError(t, err)

	// Read back updated values
	title, err = app.getBlogTitle(blog)
	require.NoError(t, err)
	require.Equal(t, "Updated Title", title)

	description, err = app.getBlogDescription(blog)
	require.NoError(t, err)
	require.Equal(t, "Updated Description", description)
}

func TestBlogSettingsYAMLMigration(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yml")
	require.NoError(t, os.WriteFile(path, []byte(`
blogs:
  default:
    title: Original title
    description: Original description
    announcement:
      text: Original announcement
`), 0600))
	start := func() *goBlog {
		t.Helper()
		app := &goBlog{}
		require.NoError(t, app.loadConfigFile(path))
		app.cfg.Db.File = filepath.Join(dir, "blog.db")
		app.cfg.Db.MigrationCache = filepath.Join(dir, "migration.json")
		require.NoError(t, app.initConfig(false))
		return app
	}
	app := start()
	for key, expected := range map[string]string{
		blogTitleSetting: "Original title", blogDescriptionSetting: "Original description",
		blogAnnouncementSetting: "Original announcement",
	} {
		value, err := app.getSettingValue(settingNameWithBlog("default", key))
		require.NoError(t, err)
		require.Equal(t, expected, value)
	}
	updated := blogSettings{title: "Updated title", description: "Updated description", longDescription: "Long description"}
	require.NoError(t, app.saveBlogSettings(t.Context(), "default", updated, true))
	require.NoError(t, app.db.close())

	app = start()
	defer app.db.close()
	settings := app.cfg.Blogs["default"].blogSettings()
	require.Equal(t, updated.title, settings.title)
	require.Equal(t, updated.description, settings.description)
	require.Equal(t, updated.longDescription, settings.longDescription)
	require.Empty(t, settings.announcement.source)
}

func Test_hasDeprecatedBlogTitleDescriptionConfig(t *testing.T) {
	app := &goBlog{
		cfg: createDefaultTestConfig(t),
	}

	require.NoError(t, app.initConfig(false))
	require.True(t, app.hasDeprecatedBlogTitleDescriptionConfig())

	bc := app.cfg.Blogs[app.cfg.DefaultBlog]
	bc.Title, bc.Description = "", ""
	require.NoError(t, app.loadBlogSettings(app.cfg.DefaultBlog, bc))
	settings := bc.blogSettings()
	require.Equal(t, "My Blog", settings.title)
	require.Equal(t, "Welcome to my blog.", settings.description)
	require.False(t, app.hasDeprecatedBlogTitleDescriptionConfig())

	bc.Title = "Old Title"
	require.True(t, app.hasDeprecatedBlogTitleDescriptionConfig())

	bc.Title, bc.Description = "", "Old Description"
	require.True(t, app.hasDeprecatedBlogTitleDescriptionConfig())
}
