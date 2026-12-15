package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/samber/lo"
	"go.goblog.app/app/pkgs/builderpool"
)

func settingNameWithBlog(blog, name string) string {
	return fmt.Sprintf("%s---%s", blog, name)
}

const (
	defaultSectionSetting               = "defaultsection"
	hideOldContentWarningSetting        = "hideoldcontentwarning"
	hideShareButtonSetting              = "hidesharebutton"
	hideTranslateButtonSetting          = "hidetranslatebutton"
	hideSpeakButtonSetting              = "hidespeakbutton"
	userNickSetting                     = "usernick"
	userNameSetting                     = "username"
	userEmailSetting                    = "useremail"
	addReplyTitleSetting                = "addreplytitle"
	addReplyContextSetting              = "addreplycontext"
	addLikeTitleSetting                 = "addliketitle"
	addLikeContextSetting               = "addlikecontext"
	apMovedToSetting                    = "apmovedto" // ActivityPub movedTo target for account migration
	blogTitleSetting                    = "blogtitle"
	blogDescriptionSetting              = "blogdescription"
	blogLongDescriptionSetting          = "bloglongdescription"
	blogAnnouncementSetting             = "blogannouncement"
	menusMigratedSetting                = "menus_migrated"
	reactionsEnabledSetting             = "reactionsenabled"
	reactionsSetting                    = "reactions"
	webmentionDisableSendingSetting     = "webmentiondisablesending"
	webmentionDisableReceivingSetting   = "webmentiondisablereceiving"
	webmentionDisableInterGoblogSetting = "webmentiondisableintergoblog"
	showProfileImageInHeaderSetting     = "showprofileimageinheader"
)

func (a *goBlog) getSettingValue(name string) (string, error) {
	row, err := a.db.QueryRow("select value from settings where name = @name", sql.Named("name", name))
	if err != nil {
		return "",
			err
	}
	var value string
	err = row.Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	} else if err != nil {
		return "", err
	}
	return value, nil
}

func (a *goBlog) getBooleanSettingValue(name string, defaultValue bool) (bool, error) {
	stringValue, err := a.getSettingValue(name)
	if err != nil {
		return defaultValue, err
	}
	if stringValue == "" {
		return defaultValue, nil
	}
	return stringValue == "1", nil
}

func (a *goBlog) saveSettingValue(name, value string) error {
	_, err := a.db.Exec(
		"insert into settings (name, value) values (@name, @value) on conflict (name) do update set value = @value2",
		sql.Named("name", name),
		sql.Named("value", value),
		sql.Named("value2", value),
	)
	return err
}

func (a *goBlog) deleteSettingValue(name string) error {
	_, err := a.db.Exec(
		"delete from settings where name = @name",
		sql.Named("name", name),
	)
	return err
}

func (a *goBlog) saveBooleanSettingValue(name string, value bool) error {
	return a.saveSettingValue(name, lo.If(value, "1").Else("0"))
}

// getApMovedTo returns the movedTo target for a blog's ActivityPub account migration
func (a *goBlog) getApMovedTo(blog string) (string, error) {
	return a.getSettingValue(settingNameWithBlog(blog, apMovedToSetting))
}

// setApMovedTo saves the movedTo target for a blog's ActivityPub account migration
func (a *goBlog) setApMovedTo(blog, target string) error {
	return a.saveSettingValue(settingNameWithBlog(blog, apMovedToSetting), target)
}

// deleteApMovedTo removes the movedTo setting for a blog's ActivityPub account
func (a *goBlog) deleteApMovedTo(blog string) error {
	return a.deleteSettingValue(settingNameWithBlog(blog, apMovedToSetting))
}

func (a *goBlog) saveBlogSettings(ctx context.Context, blog string, settings blogSettings, updateAnnouncement bool) error {
	bc := a.cfg.Blogs[blog]
	bc.blogSettingsMu.Lock()
	defer bc.blogSettingsMu.Unlock()
	if !updateAnnouncement {
		settings.announcement = bc.blogSettings().announcement
	}
	err := a.db.execTransaction(ctx, `insert into settings (name, value) values
		(?, ?), (?, ?), (?, ?), (?, ?)
		on conflict (name) do update set value = excluded.value`,
		settingNameWithBlog(blog, blogTitleSetting), settings.title,
		settingNameWithBlog(blog, blogDescriptionSetting), settings.description,
		settingNameWithBlog(blog, blogLongDescriptionSetting), settings.longDescription,
		settingNameWithBlog(blog, blogAnnouncementSetting), settings.announcement.source)
	if err != nil {
		return err
	}
	a.publishBlogSettings(bc, settings)
	return nil
}

func (a *goBlog) loadBlogSettings(blog string, bc *configBlog) error {
	settings := bc.configBlogSettings()
	if err := a.migrateStringSetting(settingNameWithBlog(blog, blogTitleSetting), &settings.title); err != nil {
		return err
	}
	if err := a.migrateStringSetting(settingNameWithBlog(blog, blogDescriptionSetting), &settings.description); err != nil {
		return err
	}
	if err := a.migrateStringSetting(settingNameWithBlog(blog, blogLongDescriptionSetting), &settings.longDescription); err != nil {
		return err
	}
	key := settingNameWithBlog(blog, blogAnnouncementSetting)
	var initial string
	if bc.Announcement != nil {
		initial = bc.Announcement.Text
	}
	// An empty row also marks the migration complete, even after clearing the banner.
	if _, err := a.db.Exec("insert into settings (name, value) values (?, ?) on conflict (name) do nothing", key, initial); err != nil {
		return err
	}
	text, err := a.getSettingValue(key)
	if err != nil {
		return err
	}
	settings.announcement.source = text
	a.publishBlogSettings(bc, settings)
	return nil
}

func (a *goBlog) loadMenus(blog string, bc *configBlog) error {
	key := settingNameWithBlog(blog, menusMigratedSetting)
	migrated, err := a.getBooleanSettingValue(key, false)
	if err != nil {
		return err
	}
	if !migrated {
		query := builderpool.Get()
		defer builderpool.Put(query)
		query.WriteString("insert into settings (name, value) values (?, '1');")
		args := []any{key}
		for _, name := range menuNames {
			if menu := bc.Menus[name]; menu != nil {
				diffMenuSQL(query, &args, blog, name, nil, menu.Items)
			}
		}
		if err := a.db.execTransaction(context.Background(), query.String(), args...); err != nil {
			return err
		}
	}
	rows, err := a.db.Query("select menu, title, link from menuitems where blog = ? order by menu, position", blog)
	if err != nil {
		return err
	}
	defer rows.Close()
	menus := map[string]*configMenu{}
	for rows.Next() {
		var name string
		item := &configMenuItem{}
		if err := rows.Scan(&name, &item.Title, &item.Link); err != nil {
			return err
		}
		if menus[name] == nil {
			menus[name] = &configMenu{}
		}
		menus[name].Items = append(menus[name].Items, item)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, menu := range menus {
		a.prepareMenu(menu)
	}
	bc.Menus = nil
	bc.activeMenus.Store(&menus)
	return nil
}

func (a *goBlog) saveMenu(ctx context.Context, blog, name string, previous *configMenu, items []*configMenuItem) (bool, error) {
	query := builderpool.Get()
	defer builderpool.Put(query)
	var args []any
	var old []*configMenuItem
	if previous != nil {
		old = previous.Items
	}
	diffMenuSQL(query, &args, blog, name, old, items)
	if query.Len() == 0 {
		return false, nil
	}
	if err := a.db.execTransaction(ctx, query.String(), args...); err != nil {
		return false, err
	}
	return true, nil
}

func diffMenuSQL(query *strings.Builder, args *[]any, blog, name string, old, items []*configMenuItem) {
	position := 0
	for _, item := range items {
		if item == nil {
			continue
		}
		if position >= len(old) {
			query.WriteString("insert into menuitems (blog, menu, position, title, link) values (?, ?, ?, ?, ?);")
			*args = append(*args, blog, name, position, item.Title, item.Link)
		} else if *old[position] != *item {
			query.WriteString("update menuitems set title = ?, link = ? where blog = ? and menu = ? and position = ?;")
			*args = append(*args, item.Title, item.Link, blog, name, position)
		}
		position++
	}
	if position < len(old) {
		query.WriteString("delete from menuitems where blog = ? and menu = ? and position >= ?;")
		*args = append(*args, blog, name, position)
	}
}

// Published menu snapshots are immutable.
func (bc *configBlog) menus() map[string]*configMenu {
	if menus := bc.activeMenus.Load(); menus != nil {
		return *menus
	}
	return nil
}

func (a *goBlog) loadSections() error {
	for blog, bc := range a.cfg.Blogs {
		sections, err := a.getSections(blog)
		if err != nil {
			return err
		}
		bc.Sections = sections
	}
	return nil
}

func (a *goBlog) getSections(blog string) (map[string]*configSection, error) {
	rows, err := a.db.Query("select name, title, description, pathtemplate, showfull, hideonstart from sections where blog = @blog", sql.Named("blog", blog))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	sections := map[string]*configSection{}
	for rows.Next() {
		section := &configSection{}
		err = rows.Scan(&section.Name, &section.Title, &section.Description, &section.PathTemplate, &section.ShowFull, &section.HideOnStart)
		if err != nil {
			return nil, err
		}
		sections[section.Name] = section
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return sections, nil
}

func (a *goBlog) saveAllSections() error {
	for blog, bc := range a.cfg.Blogs {
		for k, s := range bc.Sections {
			s.Name = k
			if err := a.saveSection(blog, s); err != nil {
				return err
			}
		}
	}
	return nil
}

func (a *goBlog) saveSection(blog string, section *configSection) error {
	_, err := a.db.Exec(
		`
		insert into sections (blog, name, title, description, pathtemplate, showfull, hideonstart) values (@blog, @name, @title, @description, @pathtemplate, @showfull, @hideonstart)
		on conflict (blog, name) do update set title = @title2, description = @description2, pathtemplate = @pathtemplate2, showfull = @showfull2, hideonstart = @hideonstart2
		`,
		sql.Named("blog", blog),
		sql.Named("name", section.Name),
		sql.Named("title", section.Title),
		sql.Named("description", section.Description),
		sql.Named("pathtemplate", section.PathTemplate),
		sql.Named("showfull", section.ShowFull),
		sql.Named("hideonstart", section.HideOnStart),
		sql.Named("title2", section.Title),
		sql.Named("description2", section.Description),
		sql.Named("pathtemplate2", section.PathTemplate),
		sql.Named("showfull2", section.ShowFull),
		sql.Named("hideonstart2", section.HideOnStart),
	)
	return err
}

func (a *goBlog) deleteSection(blog string, name string) error {
	_, err := a.db.Exec("delete from sections where blog = @blog and name = @name", sql.Named("blog", blog), sql.Named("name", name))
	return err
}

// migrateBooleanSetting loads a setting from the database. If empty, it migrates the config value to the database.
// If found in the database, it applies the database value to the target.
func (a *goBlog) migrateBooleanSetting(name string, target *bool) error {
	value, err := a.getSettingValue(name)
	if err != nil {
		return err
	}
	if value == "" {
		if *target {
			return a.saveBooleanSettingValue(name, *target)
		}
	} else {
		*target = value == "1"
	}
	return nil
}

// migrateStringSetting loads a setting from the database. If empty, it migrates the config value to the database.
// If found in the database, it applies the database value to the target.
func (a *goBlog) migrateStringSetting(name string, target *string) error {
	value, err := a.getSettingValue(name)
	if err != nil {
		return err
	}
	if value == "" {
		if *target != "" {
			return a.saveSettingValue(name, *target)
		}
	} else {
		*target = value
	}
	return nil
}

//nolint:unused
func (a *goBlog) getBlogTitle(blog string) (string, error) {
	return a.getSettingValue(settingNameWithBlog(blog, blogTitleSetting))
}

// setBlogTitle saves the title for a blog to the database
func (a *goBlog) setBlogTitle(blog, title string) error {
	return a.saveSettingValue(settingNameWithBlog(blog, blogTitleSetting), title)
}

//nolint:unused
func (a *goBlog) getBlogDescription(blog string) (string, error) {
	return a.getSettingValue(settingNameWithBlog(blog, blogDescriptionSetting))
}

// setBlogDescription saves the description for a blog to the database
func (a *goBlog) setBlogDescription(blog, description string) error {
	return a.saveSettingValue(settingNameWithBlog(blog, blogDescriptionSetting), description)
}

// getBlogLongDescription returns the long description for a blog from the database
//
//nolint:unused
func (a *goBlog) getBlogLongDescription(blog string) (string, error) {
	return a.getSettingValue(settingNameWithBlog(blog, blogLongDescriptionSetting))
}

// hasDeprecatedBlogTitleDescriptionConfig checks if deprecated blog title/description config options are still present
func (a *goBlog) hasDeprecatedBlogTitleDescriptionConfig() bool {
	for _, bc := range a.cfg.Blogs {
		if bc.Title != "" || bc.Description != "" {
			return true
		}
	}
	return false
}
