package main

import (
	"context"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/pquerna/otp/totp"
	"github.com/samber/lo"
	"go.goblog.app/app/pkgs/builderpool"
	"go.goblog.app/app/pkgs/htmlbuilder"
)

const settingsPath = "/settings"

const settingsConnectedAppsPath = "/connected-apps"
const settingsRevokeAppPath = settingsConnectedAppsPath + "/revoke"

func (a *goBlog) serveConnectedApps(w http.ResponseWriter, r *http.Request) {
	apps, err := a.db.connectedApps(r.Context())
	if err != nil {
		a.serveError(w, r, "Failed to load connected apps", http.StatusInternalServerError)
		return
	}
	a.render(w, r, a.renderConnectedApps, &renderData{Data: apps})
}

func (a *goBlog) settingsRevokeApp(w http.ResponseWriter, r *http.Request) {
	clientID := r.PostFormValue("client_id")
	if clientID == "" {
		a.serveError(w, r, "Missing client ID", http.StatusBadRequest)
		return
	}
	if err := a.db.oauthRevokeClientTokens(r.Context(), clientID); err != nil {
		a.serveError(w, r, "Failed to revoke app access", http.StatusInternalServerError)
		return
	}
	_, bc := a.getBlog(r)
	http.Redirect(w, r, bc.getRelativePath(settingsPath+settingsConnectedAppsPath), http.StatusSeeOther)
}

func (a *goBlog) serveSettings(w http.ResponseWriter, r *http.Request) {
	blog, bc := a.getBlog(r)
	if client := a.getOIDCClientForRequest(r); client != nil {
		a.allowFormRedirects(w, client.config.Endpoint.AuthURL)
	}

	sections := lo.Values(bc.Sections)
	sort.Slice(sections, func(i, j int) bool { return sections[i].Name < sections[j].Name })

	// Get passkeys
	passkeys, _ := a.getPasskeys()

	// Get app passwords
	appPasswords, _ := a.getAppPasswords()

	// Check if TOTP is enabled
	hasTOTP := a.totpEnabled()

	// If TOTP is not enabled, generate a new secret for display
	var newTotpSecret string
	if !hasTOTP {
		key, _ := totp.Generate(totp.GenerateOpts{
			Issuer:      a.cfg.Server.PublicAddress,
			AccountName: a.cfg.User.Nick,
		})
		newTotpSecret = key.Secret()
	}

	// Check if password is set in database
	hasDBPassword, _ := a.hasPassword()

	// Read global webmention settings from memory
	wm := a.cfg.Webmention
	blocklist, _ := a.getWebmentionBlocklist()

	// OIDC state
	oidcSubject, _ := a.getOIDCSubject()
	oidcIssuer, _ := a.getSettingValue(oidcIssuerSettingsKey)

	a.render(w, r, a.renderSettings, &renderData{
		Data: &settingsRenderData{
			blog:                        blog,
			sections:                    sections,
			defaultSection:              bc.DefaultSection,
			hideOldContentWarning:       bc.hideOldContentWarning,
			hideShareButton:             bc.hideShareButton,
			hideTranslateButton:         bc.hideTranslateButton,
			hideSpeakButton:             bc.hideSpeakButton,
			addReplyTitle:               bc.addReplyTitle,
			addReplyContext:             bc.addReplyContext,
			addLikeTitle:                bc.addLikeTitle,
			addLikeContext:              bc.addLikeContext,
			userNick:                    a.cfg.User.Nick,
			userName:                    a.cfg.User.Name,
			userEmail:                   a.cfg.User.Email,
			showProfileImageInHeader:    a.cfg.User.showProfileImageInHeader,
			passkeys:                    passkeys,
			appPasswords:                appPasswords,
			hasTOTP:                     hasTOTP,
			hasDBPassword:               hasDBPassword,
			newTotpSecret:               newTotpSecret,
			altAddresses:                a.cfg.Server.AltAddresses,
			disableSendingWebmentions:   wm.DisableSending,
			disableReceivingWebmentions: wm.DisableReceiving,
			disableInterGoblogMentions:  wm.DisableInterGoblogMentions,
			webmentionBlocklist:         blocklist,
			oidcEnabled:                 a.oidcEnabled(),
			oidcLinked:                  oidcSubject != "",
			oidcSubject:                 oidcSubject,
			oidcIssuer:                  oidcIssuer,
		},
	})
}

// verifyTOTPCode verifies a TOTP code against a secret
func (a *goBlog) verifyTOTPCode(secret, code string) bool {
	return totp.Validate(code, secret)
}

func (a *goBlog) booleanBlogSettingHandler(settingName string, apply func(*configBlog, bool)) http.HandlerFunc {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		blog, bc := a.getBlog(r)
		settingValue := r.FormValue(settingName) == "on" //nolint:gosec
		if err := a.saveBooleanSettingValue(settingNameWithBlog(blog, settingName), settingValue); err != nil {
			a.serveError(w, r, "Failed to update setting", http.StatusInternalServerError)
			return
		}
		apply(bc, settingValue)
		http.Redirect(w, r, bc.getRelativePath(settingsPath), http.StatusFound)
	})
}

func (a *goBlog) globalBooleanSettingHandler(settingName string, apply func(bool)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		_, bc := a.getBlog(r)
		value := r.FormValue(settingName) == "on" //nolint:gosec
		if err := a.saveBooleanSettingValue(settingName, value); err != nil {
			a.serveError(w, r, "Failed to update setting", http.StatusInternalServerError)
			return
		}
		apply(value)
		http.Redirect(w, r, bc.getRelativePath(settingsPath), http.StatusFound)
	}
}

func (a *goBlog) getBooleanSettingHandler(settingName string) http.HandlerFunc {
	var apply func(*configBlog, bool)
	switch settingName {
	case hideOldContentWarningSetting:
		apply = func(cb *configBlog, b bool) { cb.hideOldContentWarning = b; a.purgeCache() }
	case hideShareButtonSetting:
		apply = func(cb *configBlog, b bool) { cb.hideShareButton = b; a.purgeCache() }
	case hideTranslateButtonSetting:
		apply = func(cb *configBlog, b bool) { cb.hideTranslateButton = b; a.purgeCache() }
	case hideSpeakButtonSetting:
		apply = func(cb *configBlog, b bool) { cb.hideSpeakButton = b; a.purgeCache() }
	case addReplyTitleSetting:
		apply = func(cb *configBlog, b bool) { cb.addReplyTitle = b }
	case addReplyContextSetting:
		apply = func(cb *configBlog, b bool) { cb.addReplyContext = b }
	case addLikeTitleSetting:
		apply = func(cb *configBlog, b bool) { cb.addLikeTitle = b }
	case addLikeContextSetting:
		apply = func(cb *configBlog, b bool) { cb.addLikeContext = b }
	case reactionsEnabledSetting:
		apply = func(cb *configBlog, b bool) { cb.reactionsEnabled.Store(b); a.purgeCache() }
	}
	return a.booleanBlogSettingHandler(settingName, apply)
}

const settingsUpdateReactionsEnabledPath = "/reactionsenabled"

func (a *goBlog) settingsUpdateReactionsEnabled() http.HandlerFunc {
	return a.getBooleanSettingHandler(reactionsEnabledSetting)
}

const settingsUpdateReactionsPath = "/reactions"

func (a *goBlog) settingsUpdateReactions(w http.ResponseWriter, r *http.Request) {
	blog, bc := a.getBlog(r)
	// Read values
	reactions := r.FormValue("reactions") //nolint:gosec
	// Update database
	err := a.saveAllowedReactions(blog, reactions)
	if err != nil {
		a.serveError(w, r, "Failed to update reactions in database", http.StatusInternalServerError)
		return
	}
	a.purgeCache()
	http.Redirect(w, r, bc.getRelativePath(settingsPath), http.StatusFound)
}

const settingsUpdateMenuPath = "/menu"

var menuNames = []string{"main", "footer"}

func (a *goBlog) prepareMenu(menu *configMenu) {
	links := builderpool.Get()
	defer builderpool.Put(links)
	hb := htmlbuilder.NewHTMLBuilder(links)
	menu.links = make([]configMenuItem, len(menu.Items))
	for i, item := range menu.Items {
		menu.links[i] = configMenuItem{Title: a.renderMdTitle(item.Title), Link: item.Link}
		renderMenuLink(hb, item.Link, menu.links[i].Title)
	}
	menu.linksHTML = links.String()
}

func (a *goBlog) settingsUpdateMenu(w http.ResponseWriter, r *http.Request) {
	blog, bc := a.getBlog(r)
	if err := r.ParseForm(); err != nil {
		a.serveError(w, r, "Invalid form", http.StatusBadRequest)
		return
	}
	form := r.PostForm
	name := strings.TrimSpace(form.Get("menu"))
	titles, links := form["title"], form["link"]
	if !slices.Contains(menuNames, name) || len(titles) == 0 || len(titles) != len(links) {
		a.serveError(w, r, "Invalid menu", http.StatusBadRequest)
		return
	}
	items := make([]*configMenuItem, 0, len(titles))
	for i := range titles {
		title, link := strings.TrimSpace(titles[i]), strings.TrimSpace(links[i])
		if i == len(titles)-1 && title == "" && link == "" {
			break
		}
		items = append(items, &configMenuItem{Title: title, Link: link})
	}
	if action := form.Get("action"); action != "" {
		op, index, _ := strings.Cut(action, ":")
		i, err := strconv.Atoi(index)
		if err != nil || i < 0 || i >= len(items) {
			a.serveError(w, r, "Invalid menu item", http.StatusBadRequest)
			return
		}
		switch {
		case op == "delete":
			items = slices.Delete(items, i, i+1)
		case op == "up" && i > 0:
			items[i-1], items[i] = items[i], items[i-1]
		case op == "down" && i+1 < len(items):
			items[i+1], items[i] = items[i], items[i+1]
		default:
			a.serveError(w, r, "Invalid menu action", http.StatusBadRequest)
			return
		}
	}
	for _, item := range items {
		if item.Title == "" || item.Link == "" || strings.ContainsAny(item.Title, "\r\n") {
			a.serveError(w, r, "Invalid menu title or link", http.StatusBadRequest)
			return
		}
	}
	changed, err := a.updateMenu(r.Context(), blog, bc, name, items)
	if err != nil {
		a.serveError(w, r, "Failed to save menu", http.StatusInternalServerError)
		return
	}
	if changed {
		a.purgeCache()
	}
	http.Redirect(w, r, bc.getRelativePath(settingsPath)+"#menu-"+name, http.StatusFound)
}

func (a *goBlog) updateMenu(ctx context.Context, blog string, bc *configBlog, name string, items []*configMenuItem) (bool, error) {
	bc.menusMu.Lock()
	defer bc.menusMu.Unlock()
	current := bc.menus()
	changed, err := a.saveMenu(ctx, blog, name, current[name], items)
	if err != nil || !changed {
		return false, err
	}
	menus := maps.Clone(current)
	if len(items) == 0 {
		delete(menus, name)
	} else {
		menus[name] = &configMenu{Items: items}
		a.prepareMenu(menus[name])
	}
	bc.activeMenus.Store(&menus)
	return true, nil
}

const settingsDeleteSectionPath = "/deletesection"

func (a *goBlog) settingsDeleteSection(w http.ResponseWriter, r *http.Request) {
	blog, bc := a.getBlog(r)
	section := r.FormValue("sectionname") //nolint:gosec
	// Check if any post uses this section
	count, err := a.db.countPosts(&postsRequestConfig{
		blogs:    []string{blog},
		sections: []string{section},
	})
	if err != nil {
		a.serveError(w, r, "Failed to check if section is still used", http.StatusInternalServerError)
		return
	}
	if count > 0 {
		a.serveError(w, r, "Section is still used", http.StatusBadRequest)
		return
	}
	// Delete section
	err = a.deleteSection(blog, section)
	if err != nil {
		a.serveError(w, r, "Failed to delete section from the database", http.StatusInternalServerError)
		return
	}
	// Reload sections
	err = a.loadSections()
	if err != nil {
		a.serveError(w, r, "Failed to reload section configuration from the database", http.StatusInternalServerError)
		return
	}
	a.reloadRouter()
	a.purgeCache()
	http.Redirect(w, r, bc.getRelativePath(settingsPath), http.StatusFound)
}

const settingsUpdateSectionPath = "/updatesection"

func (a *goBlog) settingsUpdateSection(w http.ResponseWriter, r *http.Request) {
	blog, bc := a.getBlog(r)
	// Read values
	sectionName := r.FormValue("sectionname")   //nolint:gosec
	sectionTitle := r.FormValue("sectiontitle") //nolint:gosec
	if sectionName == "" || sectionTitle == "" {
		a.serveError(w, r, "Missing values for name or title", http.StatusBadRequest)
		return
	}
	sectionDescription := r.FormValue("sectiondescription")         //nolint:gosec
	sectionPathTemplate := r.FormValue("sectionpathtemplate")       //nolint:gosec
	sectionShowFull := r.FormValue("sectionshowfull") == "on"       //nolint:gosec
	sectionHideOnStart := r.FormValue("sectionhideonstart") == "on" //nolint:gosec
	// Create section
	section := &configSection{
		Name:         sectionName,
		Title:        sectionTitle,
		Description:  sectionDescription,
		PathTemplate: sectionPathTemplate,
		ShowFull:     sectionShowFull,
		HideOnStart:  sectionHideOnStart,
	}
	err := a.saveSection(blog, section)
	if err != nil {
		a.serveError(w, r, "Failed to update section in database", http.StatusInternalServerError)
		return
	}
	// Reload sections
	err = a.loadSections()
	if err != nil {
		a.serveError(w, r, "Failed to reload section configuration from the database", http.StatusInternalServerError)
		return
	}
	a.reloadRouter()
	a.purgeCache()
	http.Redirect(w, r, bc.getRelativePath(settingsPath), http.StatusFound)
}

const settingsUpdateDefaultSectionPath = "/updatedefaultsection"

func (a *goBlog) settingsUpdateDefaultSection(w http.ResponseWriter, r *http.Request) {
	blog, bc := a.getBlog(r)
	// Read values
	newDefaultSection := r.FormValue("defaultsection") //nolint:gosec
	// Check plausibility
	if _, ok := bc.Sections[newDefaultSection]; !ok {
		a.serveError(w, r, "Section unknown", http.StatusBadRequest)
		return
	}
	// Update
	err := a.saveSettingValue(settingNameWithBlog(blog, defaultSectionSetting), newDefaultSection)
	if err != nil {
		a.serveError(w, r, "Failed to update default section in database", http.StatusInternalServerError)
		return
	}
	bc.DefaultSection = newDefaultSection
	http.Redirect(w, r, bc.getRelativePath(settingsPath), http.StatusFound)
}

const settingsHideOldContentWarningPath = "/oldcontentwarning"

func (a *goBlog) settingsHideOldContentWarning() http.HandlerFunc {
	return a.getBooleanSettingHandler(hideOldContentWarningSetting)
}

const settingsHideShareButtonPath = "/sharebutton"

func (a *goBlog) settingsHideShareButton() http.HandlerFunc {
	return a.getBooleanSettingHandler(hideShareButtonSetting)
}

const settingsHideTranslateButtonPath = "/translatebutton"

func (a *goBlog) settingsHideTranslateButton() http.HandlerFunc {
	return a.getBooleanSettingHandler(hideTranslateButtonSetting)
}

const settingsHideSpeakButtonPath = "/speakbutton"

func (a *goBlog) settingsHideSpeakButton() http.HandlerFunc {
	return a.getBooleanSettingHandler(hideSpeakButtonSetting)
}

const settingsAddReplyTitlePath = "/replytitle"

func (a *goBlog) settingsAddReplyTitle() http.HandlerFunc {
	return a.getBooleanSettingHandler(addReplyTitleSetting)
}

const settingsAddReplyContextPath = "/replycontext"

func (a *goBlog) settingsAddReplyContext() http.HandlerFunc {
	return a.getBooleanSettingHandler(addReplyContextSetting)
}

const settingsAddLikeTitlePath = "/liketitle"

func (a *goBlog) settingsAddLikeTitle() http.HandlerFunc {
	return a.getBooleanSettingHandler(addLikeTitleSetting)
}

const settingsAddLikeContextPath = "/likecontext"

func (a *goBlog) settingsAddLikeContext() http.HandlerFunc {
	return a.getBooleanSettingHandler(addLikeContextSetting)
}

const settingsShowProfileImageInHeaderPath = "/showprofileimageinheader"

func (a *goBlog) settingsShowProfileImageInHeader() http.HandlerFunc {
	return a.globalBooleanSettingHandler(showProfileImageInHeaderSetting, func(value bool) {
		a.cfg.User.showProfileImageInHeader = value
		a.purgeCache()
	})
}

const settingsUpdateUserPath = "/user"

func (a *goBlog) settingsUpdateUser(w http.ResponseWriter, r *http.Request) {
	_, bc := a.getBlog(r)
	// Read values
	userNick := r.FormValue(userNickSetting)   //nolint:gosec
	userName := r.FormValue(userNameSetting)   //nolint:gosec
	userEmail := r.FormValue(userEmailSetting) //nolint:gosec
	if userNick == "" || userName == "" {
		a.serveError(w, r, "Values must not be empty", http.StatusInternalServerError)
		return
	}
	// Update
	err := a.saveSettingValue(userNickSetting, userNick)
	if err != nil {
		a.serveError(w, r, "Failed to update user nick in database", http.StatusInternalServerError)
		return
	}
	err = a.saveSettingValue(userNameSetting, userName)
	if err != nil {
		a.serveError(w, r, "Failed to update user name in database", http.StatusInternalServerError)
		return
	}
	err = a.saveSettingValue(userEmailSetting, userEmail)
	if err != nil {
		a.serveError(w, r, "Failed to update user email in database", http.StatusInternalServerError)
		return
	}
	a.cfg.User.Nick = userNick
	a.cfg.User.Name = userName
	a.cfg.User.Email = userEmail
	a.purgeCache()
	http.Redirect(w, r, bc.getRelativePath(settingsPath), http.StatusFound)
}

// Blog settings

const settingsUpdateBlogPath = "/blog"

type blogSettings struct {
	title, description, longDescription string
	renderedTitle                       string
	announcement                        renderedText
}

func (bc *configBlog) blogSettings() *blogSettings {
	if settings := bc.activeSettings.Load(); settings != nil {
		return settings
	}
	// A blog used before database initialization only has its config defaults.
	settings := bc.configBlogSettings()
	bc.activeSettings.CompareAndSwap(nil, &settings)
	return bc.activeSettings.Load()
}

func (bc *configBlog) configBlogSettings() blogSettings {
	return blogSettings{title: bc.Title, renderedTitle: bc.Title, description: bc.Description, longDescription: bc.LongDescription}
}

func (a *goBlog) publishBlogSettings(bc *configBlog, settings blogSettings) {
	settings.renderedTitle = a.renderMdTitle(settings.title)
	settings.announcement.text = ""
	if settings.announcement.source != "" {
		settings.announcement.text = a.renderAnnouncement(settings.announcement.source)
	}
	bc.activeSettings.Store(&settings)
}

func (a *goBlog) settingsUpdateBlog(w http.ResponseWriter, r *http.Request) {
	blog, bc := a.getBlog(r)
	settings := blogSettings{
		title:           r.FormValue(blogTitleSetting),           //nolint:gosec
		description:     r.FormValue(blogDescriptionSetting),     //nolint:gosec
		longDescription: r.FormValue(blogLongDescriptionSetting), //nolint:gosec
	}
	if settings.title == "" {
		a.serveError(w, r, "Blog title must not be empty", http.StatusBadRequest)
		return
	}
	if text := r.PostForm.Get(blogAnnouncementSetting); strings.TrimSpace(text) != "" {
		settings.announcement.source = text
	}
	if err := a.saveBlogSettings(r.Context(), blog, settings, r.PostForm.Has(blogAnnouncementSetting)); err != nil {
		a.serveError(w, r, "Failed to update blog settings in database", http.StatusInternalServerError)
		return
	}
	a.purgeCache()
	http.Redirect(w, r, bc.getRelativePath(settingsPath), http.StatusFound)
}

// Password settings

const (
	settingsUpdatePasswordPath = "/password"
	settingsDeletePasswordPath = "/deletepassword"
)

func (a *goBlog) settingsUpdatePassword(w http.ResponseWriter, r *http.Request) {
	_, bc := a.getBlog(r)
	newPassword := r.FormValue("newpassword")         //nolint:gosec
	confirmPassword := r.FormValue("confirmpassword") //nolint:gosec

	// Validate new password
	if newPassword == "" {
		a.serveError(w, r, "New password cannot be empty", http.StatusBadRequest)
		return
	}
	if newPassword != confirmPassword {
		a.serveError(w, r, "Passwords do not match", http.StatusBadRequest)
		return
	}

	// Set new password
	if err := a.setPassword(newPassword); err != nil {
		a.serveError(w, r, "Failed to update password", http.StatusInternalServerError)
		return
	}

	http.Redirect(w, r, bc.getRelativePath(settingsPath), http.StatusFound)
}

func (a *goBlog) settingsDeletePassword(w http.ResponseWriter, r *http.Request) {
	_, bc := a.getBlog(r)

	// Check if user has passkeys - required for passkeys-only login
	hasPasskeys, err := a.hasPasskeys()
	if err != nil || !hasPasskeys {
		a.serveError(w, r, "Cannot remove password without registered passkeys", http.StatusBadRequest)
		return
	}

	// Delete password from database
	if err := a.setPasswordHash(""); err != nil {
		a.serveError(w, r, "Failed to delete password", http.StatusInternalServerError)
		return
	}

	http.Redirect(w, r, bc.getRelativePath(settingsPath), http.StatusFound)
}

// TOTP settings

const (
	settingsSetupTOTPPath  = "/setuptotp"
	settingsDeleteTOTPPath = "/deletetotp"
)

func (a *goBlog) settingsSetupTOTP(w http.ResponseWriter, r *http.Request) {
	_, bc := a.getBlog(r)
	totpSecret := r.FormValue("totpsecret") //nolint:gosec
	totpCode := r.FormValue("totpcode")     //nolint:gosec

	if totpSecret == "" || totpCode == "" {
		a.serveError(w, r, "Missing TOTP secret or code", http.StatusBadRequest)
		return
	}

	// Verify the TOTP code
	if !a.verifyTOTPCode(totpSecret, totpCode) {
		a.serveError(w, r, "Invalid TOTP code", http.StatusBadRequest)
		return
	}

	// Save the TOTP secret
	if err := a.setTOTPSecret(totpSecret); err != nil {
		a.serveError(w, r, "Failed to save TOTP secret", http.StatusInternalServerError)
		return
	}

	http.Redirect(w, r, bc.getRelativePath(settingsPath), http.StatusFound)
}

func (a *goBlog) settingsDeleteTOTP(w http.ResponseWriter, r *http.Request) {
	_, bc := a.getBlog(r)

	if err := a.deleteTOTP(); err != nil {
		a.serveError(w, r, "Failed to delete TOTP", http.StatusInternalServerError)
		return
	}

	http.Redirect(w, r, bc.getRelativePath(settingsPath), http.StatusFound)
}

// App password settings

const (
	settingsCreateAppPasswordPath = "/createapppassword"
	settingsDeleteAppPasswordPath = "/deleteapppassword"
)

func (a *goBlog) settingsCreateAppPassword(w http.ResponseWriter, r *http.Request) {
	name := r.FormValue("apppasswordname") //nolint:gosec

	if name == "" {
		a.serveError(w, r, "App password name is required", http.StatusBadRequest)
		return
	}

	_, token, err := a.createAppPassword(name)
	if err != nil {
		a.serveError(w, r, "Failed to create app password", http.StatusInternalServerError)
		return
	}

	// Show the token to the user (only shown once)
	a.render(w, r, a.renderAppPasswordCreated, &renderData{
		Data: &appPasswordCreatedRenderData{
			name:  name,
			token: token,
		},
	})
}

func (a *goBlog) settingsDeleteAppPassword(w http.ResponseWriter, r *http.Request) {
	_, bc := a.getBlog(r)
	id := r.FormValue("apppasswordid") //nolint:gosec

	if id == "" {
		a.serveError(w, r, "App password ID is required", http.StatusBadRequest)
		return
	}

	if err := a.deleteAppPassword(id); err != nil {
		a.serveError(w, r, "Failed to delete app password", http.StatusInternalServerError)
		return
	}

	http.Redirect(w, r, bc.getRelativePath(settingsPath), http.StatusFound)
}

const (
	settingsWebmentionDisableSendingPath     = "/webmentiondisablesending"
	settingsWebmentionDisableReceivingPath   = "/webmentiondisablereceiving"
	settingsWebmentionDisableInterGoblogPath = "/webmentiondisableintergoblog"
	settingsWebmentionBlocklistAddPath       = "/webmentionblocklistadd"
	settingsWebmentionBlocklistRemovePath    = "/webmentionblocklistremove"
)

func (a *goBlog) settingsWebmentionDisableSending() http.HandlerFunc {
	return a.globalBooleanSettingHandler(webmentionDisableSendingSetting, func(value bool) {
		a.cfg.Webmention.DisableSending = value
	})
}

func (a *goBlog) settingsWebmentionDisableReceiving() http.HandlerFunc {
	return a.globalBooleanSettingHandler(webmentionDisableReceivingSetting, func(value bool) {
		a.cfg.Webmention.DisableReceiving = value
		a.reloadRouter()
		a.purgeCache()
	})
}

func (a *goBlog) settingsWebmentionDisableInterGoblog() http.HandlerFunc {
	return a.globalBooleanSettingHandler(webmentionDisableInterGoblogSetting, func(value bool) {
		a.cfg.Webmention.DisableInterGoblogMentions = value
	})
}

func (a *goBlog) settingsWebmentionBlocklistAdd(w http.ResponseWriter, r *http.Request) {
	host := r.FormValue("blocklisthost")                 //nolint:gosec
	incoming := r.FormValue("blocklistincoming") == "on" //nolint:gosec
	outgoing := r.FormValue("blocklistoutgoing") == "on" //nolint:gosec

	if parsed, err := url.Parse(host); err == nil && parsed.Host != "" {
		host = parsed.Hostname()
	}
	host = strings.ToLower(strings.TrimSpace(host))
	if host != "" {
		_ = a.addWebmentionBlocklistEntry(host, incoming, outgoing)
	}

	_, bc := a.getBlog(r)
	http.Redirect(w, r, bc.getRelativePath(settingsPath), http.StatusFound)
}

func (a *goBlog) settingsWebmentionBlocklistRemove(w http.ResponseWriter, r *http.Request) {
	host := r.FormValue("blocklisthost") //nolint:gosec
	_ = a.removeWebmentionBlocklistEntry(host)

	_, bc := a.getBlog(r)
	http.Redirect(w, r, bc.getRelativePath(settingsPath), http.StatusFound)
}
