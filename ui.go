package main

import (
	"cmp"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/PuerkitoBio/goquery"
	"github.com/kaorimatz/go-opml"
	"github.com/mergestat/timediff"
	"github.com/samber/lo"
	"go.goblog.app/app/pkgs/builderpool"
	"go.goblog.app/app/pkgs/contenttype"
	"go.goblog.app/app/pkgs/htmlbuilder"
	"go.goblog.app/app/pkgs/plugintypes"
	"golang.org/x/text/language"
	"golang.org/x/text/message"
)

func (a *goBlog) renderEditorPreview(hb *htmlbuilder.HTMLBuilder, bc *configBlog, p *post) {
	a.renderPostTitle(hb, p, a.titleOrFallback(p))
	a.renderPostMeta(hb, p, bc, "preview")
	a.postHTMLToWriter(hb, &postHTMLOptions{p: p, absolute: true})
	a.renderPostTrack(hb, p, bc, true)
}

func (a *goBlog) renderBase(hb *htmlbuilder.HTMLBuilder, rd *renderData, title, main func(hb *htmlbuilder.HTMLBuilder)) {
	// Basic HTML things
	hb.WriteUnescaped("<!doctype html>")
	hb.WriteElementOpen("html", "lang", rd.Blog.Lang)
	hb.WriteElementOpen("meta", "charset", "utf-8")
	hb.WriteElementOpen("meta", "name", "viewport", "content", "width=device-width,initial-scale=1")
	// Meta description
	settings := rd.Blog.blogSettings()
	if form, ok := rd.Data.(*settingsRenderData); ok {
		form.settings = settings
	}
	if desc := rd.Description; desc != "" {
		if !rd.descriptionIsText {
			desc = a.renderTextSafe(desc)
		}
		hb.WriteElementOpen("meta", "name", "description", "content", desc)
	} else if raw := cmp.Or(settings.longDescription, settings.description); raw != "" {
		hb.WriteElementOpen("meta", "name", "description", "content", rd.Blog.renderCache.metaDescription.get(raw, a.renderTextSafe))
	}
	// CSS (inlined to eliminate render-blocking request; covered by CSP style-src hash)
	if af := a.namedAsset("css/styles.css"); af != nil {
		hb.WriteElementOpen("style")
		_, _ = hb.Write(af.body)
		hb.WriteElementClose("style")
	} else {
		hb.WriteElementOpen("link", "rel", "stylesheet", "href", a.assetFileName("css/styles.css"))
	}
	// Admin CSS (only for logged-in users)
	if rd.LoggedIn() {
		if af := a.namedAsset("css/admin.css"); af != nil {
			hb.WriteElementOpen("style")
			_, _ = hb.Write(af.body)
			hb.WriteElementClose("style")
		} else {
			hb.WriteElementOpen("link", "rel", "stylesheet", "href", a.assetFileName("css/admin.css"))
		}
	}
	// Canonical URL
	if rd.Canonical != "" {
		hb.WriteElementOpen("link", "rel", "canonical", "href", rd.Canonical)
	}
	// OpenGraph basics
	rd.renderedBlogTitle = settings.renderedTitle
	if rd.Canonical != "" {
		hb.WriteElementOpen("meta", "property", "og:url", "content", rd.Canonical)
	}
	hb.WriteElementOpen("meta", "property", "og:site_name", "content", rd.renderedBlogTitle)
	ogType := "website"
	if _, isPost := rd.Data.(*post); isPost && !rd.IsHome {
		ogType = "article"
	}
	hb.WriteElementOpen("meta", "property", "og:type", "content", ogType)
	// Title
	if title != nil {
		title(hb)
	} else {
		rd.renderTitleTag(hb, "")
	}
	a.renderHeadLinks(hb, rd)
	a.renderHeadPlugins(hb, rd)
	a.renderHeader(hb, rd, settings)
	if main != nil {
		main(hb)
	}
	a.renderFooter(hb, rd)
	if rd.EasterEgg {
		hb.WriteElementOpen("script", "src", a.assetFileName("js/easteregg.js"), "integrity", a.assetFileHash("js/easteregg.js"), "defer", "")
		hb.WriteElementClose("script")
	}
	hb.WriteElementClose("html")
}

func (a *goBlog) renderHeadLinks(out *htmlbuilder.HTMLBuilder, rd *renderData) {
	renderedBlogTitle := rd.renderedBlogTitle
	// Only the title and profile image can change after startup.
	hash := a.profileImageHash()
	if cached := rd.Blog.renderCache.headLinks.Load(); cached != nil && cached.title == renderedBlogTitle && cached.imageHash == hash {
		out.WriteUnescaped(cached.html)
		return
	}
	links := builderpool.Get()
	defer builderpool.Put(links)
	hb := htmlbuilder.NewHTMLBuilder(links)
	// Feeds
	hb.WriteElementOpen("link", "rel", "alternate", "type", "application/rss+xml", "title", fmt.Sprintf("RSS (%s)", renderedBlogTitle), "href", a.getFullAddress(rd.Blog.Path+".rss"))
	hb.WriteElementOpen("link", "rel", "alternate", "type", "application/atom+xml", "title", fmt.Sprintf("ATOM (%s)", renderedBlogTitle), "href", a.getFullAddress(rd.Blog.Path+".atom"))
	hb.WriteElementOpen("link", "rel", "alternate", "type", "application/feed+json", "title", fmt.Sprintf("JSON Feed (%s)", renderedBlogTitle), "href", a.getFullAddress(rd.Blog.Path+".json"))
	// Blogroll
	if brEnabled, brPath := rd.Blog.getBlogrollPath(); brEnabled {
		hb.WriteElementOpen("link", "rel", "blogroll", "type", "text/xml", "href", brPath+blogrollDownloadFile)
	}
	// Webmentions
	hb.WriteElementOpen("link", "rel", "webmention", "href", a.getFullAddress("/webmention"))
	// Micropub
	hb.WriteElementOpen("link", "rel", "micropub", "href", a.getFullAddress("/micropub"))
	// IndieAuth / Fediverse OAuth
	indieAuthAddress := cmp.Or(a.cfg.Server.IndieAuthAddress, a.cfg.Server.PublicAddress)
	hb.WriteElementOpen("link", "rel", "authorization_endpoint", "href", getFullAddressStatic(indieAuthAddress, oauthAuthorizePath))
	hb.WriteElementOpen("link", "rel", "token_endpoint", "href", getFullAddressStatic(indieAuthAddress, oauthTokenPath))
	hb.WriteElementOpen("link", "rel", "token_endpoint_auth_methods_supported", "href", getFullAddressStatic(indieAuthAddress, oauthTokenPath))
	hb.WriteElementOpen("link", "rel", "revocation_endpoint", "href", getFullAddressStatic(indieAuthAddress, oauthRevokePath))
	hb.WriteElementOpen("link", "rel", "app_registration_endpoint", "href", getFullAddressStatic(indieAuthAddress, oauthCreateAppPath))
	hb.WriteElementOpen("link", "rel", "issuer", "href", getFullAddressStatic(indieAuthAddress, ""))
	hb.WriteElementOpen("link", "rel", "indieauth-metadata", "href", getFullAddressStatic(indieAuthAddress, oauthMetadataPath))
	// Rel-Me
	user := a.cfg.User
	if user != nil {
		for _, i := range user.Identities {
			hb.WriteElementOpen("link", "rel", "me", "href", i)
		}
	}
	// Opensearch
	if os := openSearchURL(rd.Blog); os != "" {
		hb.WriteElementOpen("link", "rel", "search", "type", "application/opensearchdescription+xml", "href", os, "title", renderedBlogTitle)
	}
	// Favicons
	hb.WriteElementOpen("link", "rel", "icon", "type", contenttype.JPEG, "href", profileImagePathForHash(profileImageFormatJPEG, 192, hash), "sizes", "192x192")
	hb.WriteElementOpen("link", "rel", "icon", "type", contenttype.JPEG, "href", profileImagePathForHash(profileImageFormatJPEG, 256, hash), "sizes", "256x256")
	hb.WriteElementOpen("link", "rel", "icon", "type", contenttype.JPEG, "href", profileImagePathForHash(profileImageFormatJPEG, 512, hash), "sizes", "512x512")
	hb.WriteElementOpen("link", "rel", "apple-touch-icon", "href", profileImagePathForHash(profileImageFormatPNG, 180, hash))
	rd.Blog.renderCache.headLinks.Store(&renderedHeadLinks{title: renderedBlogTitle, imageHash: hash, html: links.String()})
	out.WriteUnescaped(links.String())
}

func (a *goBlog) renderHeadPlugins(hb *htmlbuilder.HTMLBuilder, rd *renderData) {
	for i, plugin := range a.getPlugins(pluginUIHeadType) {
		if filter, ok := plugin.(plugintypes.UIFilter); ok {
			should, filterOK := a.callUIFilter(pluginUIHeadType, i, filter, rd.prc)
			if !filterOK || !should {
				continue
			}
		}
		buf := builderpool.Get()
		_, ok := callPluginValue(a, pluginUIHeadType, i, func() bool {
			plugin.(plugintypes.UIHead).RenderHead(rd.prc, buf)
			return true
		})
		if ok && buf.Len() > 0 {
			hb.WriteUnescaped(buf.String())
		}
		builderpool.Put(buf)
	}
}

func (a *goBlog) renderAnnouncement(source string) string {
	buf := builderpool.Get()
	defer builderpool.Put(buf)
	hb := htmlbuilder.NewHTMLBuilder(buf)
	hb.WriteElementOpen("div", "id", "announcement", "data-nosnippet", "")
	start := buf.Len()
	if err := a.safeMarkdownRender(func() error {
		a.initMarkdown()
		return a.announcementRenderer.RenderStringSource(hb, source, a.mdParser.ParseStringSource(source))
	}); err != nil {
		a.error("Error while rendering announcement", "err", err)
		return ""
	}
	// Images are unsupported, so intentionally keep the empty-banner check
	// simple: handle empty output and a single paragraph left by a skipped image.
	if content := strings.TrimSpace(buf.String()[start:]); content == "" || content == "<p></p>" {
		return ""
	}
	hb.WriteElementClose("div")
	return buf.String()
}

func (a *goBlog) renderHeader(hb *htmlbuilder.HTMLBuilder, rd *renderData, settings *blogSettings) {
	renderedBlogTitle := rd.renderedBlogTitle
	if settings.announcement.text != "" {
		hb.WriteUnescaped(settings.announcement.text)
	}
	// Skip to content link (visually hidden until focused)
	if a.ts != nil {
		hb.WriteTextElement("a", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "skiptocontent"), "class", "skip-link button", "href", "#main-content")
	}
	// Header
	hb.WriteElementOpen("header")
	// Profile image in header
	if a.cfg.User.showProfileImageInHeader {
		sizes := "(min-width: 500px) 64px, 48px"
		hb.WriteElementOpen("div", "class", "header-image")
		hb.WriteElementOpen("a", "href", rd.Blog.getRelativePath("/"), "rel", "home")
		hb.WriteElementOpen("picture")
		if a.mediaOptimizationImgproxyConfigured() {
			hb.WriteElementOpen("source", "type", contenttype.AVIF, "srcset", a.profileImageSrcset(profileImageFormatAVIF), "sizes", sizes)
		}
		hb.WriteElementOpen("img", "src", a.profileImagePath(profileImageFormatJPEG, 64), "srcset", a.profileImageSrcset(profileImageFormatJPEG), "sizes", sizes, "alt", renderedBlogTitle, "width", "64", "height", "64", "loading", "eager")
		hb.WriteElementClose("picture")
		hb.WriteElementClose("a")
		hb.WriteElementClose("div")
	}
	// Header text
	hb.WriteElementOpen("div", "class", "header-text")
	// Blog title
	siteTitleTag := lo.If(rd.IsHome, "h1").Else("p")
	hb.WriteElementOpen(siteTitleTag, "class", "site-title")
	hb.WriteTextElement("a", renderedBlogTitle, "href", rd.Blog.getRelativePath("/"), "rel", "home", "title", renderedBlogTitle, "translate", "no")
	hb.WriteElementClose(siteTitleTag)
	// Blog description
	if settings.description != "" {
		hb.WriteElementOpen("p")
		hb.WriteTextElement("i", settings.description)
		hb.WriteElementClose("p")
	}
	hb.WriteElementClose("div")
	a.renderHeaderMenu(hb, rd)
	hb.WriteElementClose("header")
	// Skip-link target (focusable anchor before main content)
	hb.WriteElementOpen("a", "id", "main-content", "tabindex", "-1")
	hb.WriteElementClose("a")
}

func (a *goBlog) renderHeaderMenu(hb *htmlbuilder.HTMLBuilder, rd *renderData) {
	mm := rd.Blog.menus()["main"]
	hasMainMenu := mm != nil && len(mm.links) > 0
	loggedIn := rd.LoggedIn()
	if !hasMainMenu && !loggedIn {
		return
	}
	hb.WriteElementOpen("div", "class", "menu-bar")
	if hasMainMenu {
		hb.WriteElementOpen("nav", "aria-label", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "mainmenu"))
		a.renderMenuLinks(hb, mm)
		hb.WriteElementClose("nav")
	}
	// Logged-in user menu
	if loggedIn {
		hb.WriteElementOpen("nav", "aria-label", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "usermenu"))
		link := func(href, key string) {
			renderMenuLink(hb, href, a.ts.GetTemplateStringVariant(rd.Blog.Lang, key))
		}
		link(rd.Blog.getRelativePath("/editor"), "editor")
		link("/notifications", "notifications")
		if rd.WebmentionReceivingEnabled {
			link("/webmention", "webmentions")
		}
		if a.commentsEnabled(rd.Blog) {
			link(rd.Blog.getRelativePath(commentPath), "comments")
		}
		link(rd.Blog.getRelativePath("/settings"), "settings")
		link("/logout", "logout")
		hb.WriteElementClose("nav")
	}
	hb.WriteElementClose("div")
}

type errorRenderData struct {
	Title   string
	Message string
}

func (a *goBlog) renderError(hb *htmlbuilder.HTMLBuilder, rd *renderData) {
	ed, ok := rd.Data.(*errorRenderData)
	if !ok {
		return
	}
	title := cmp.Or(ed.Title, "Error")
	a.renderBase(
		hb, rd,
		func(hb *htmlbuilder.HTMLBuilder) {
			rd.renderTitleTag(hb, title)
		},
		func(hb *htmlbuilder.HTMLBuilder) {
			hb.WriteTextElement("h1", title)
			if ed.Message != "" {
				hb.WriteTextElement("p", ed.Message, "class", "monospace")
			}
		},
	)
}

type loginRenderData struct {
	loginMethod, loginHeaders, loginBody string
	totp                                 bool
}

func (a *goBlog) renderLogin(hb *htmlbuilder.HTMLBuilder, rd *renderData) {
	data, ok := rd.Data.(*loginRenderData)
	if !ok {
		return
	}
	a.renderBase(
		hb, rd,
		func(hb *htmlbuilder.HTMLBuilder) {
			rd.renderTitleTag(hb, a.ts.GetTemplateStringVariant(rd.Blog.Lang, "login"))
		},
		func(hb *htmlbuilder.HTMLBuilder) {
			hb.WriteElementOpen("main")
			// Title
			hb.WriteTextElement("h1", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "login"))
			// Form (also used to restore the original request after OIDC and webauthn login)
			hb.WriteElementOpen("form", "class", "fw p", "method", "post", "id", "loginform")
			// Hidden fields
			hb.WriteElementOpen("input", "type", "hidden", "name", "loginaction", "value", "login")
			hb.WriteElementOpen("input", "type", "hidden", "name", "loginmethod", "value", data.loginMethod)
			hb.WriteElementOpen("input", "type", "hidden", "name", "loginheaders", "value", data.loginHeaders)
			hb.WriteElementOpen("input", "type", "hidden", "name", "loginbody", "value", data.loginBody)
			// Username, password and TOTP (only if a password is set)
			hasPassword, _ := a.hasPassword()
			if hasPassword {
				hb.WriteElementOpen("input", "type", "text", "name", "username", "autocomplete", "username", "placeholder", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "username"), "required", "")
				hb.WriteElementOpen("input", "type", "password", "name", "password", "autocomplete", "current-password", "placeholder", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "password"), "required", "")
				if data.totp {
					hb.WriteElementOpen("input", "type", "text", "inputmode", "numeric", "pattern", "[0-9]*", "name", "token", "autocomplete", "one-time-code", "placeholder", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "totp"), "required", "")
				}
				hb.WriteElementOpen("input", "type", "submit", "value", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "login"))
			}
			hb.WriteElementClose("form")
			// WebAuthn login
			hasPasskey := a.hasWebAuthnCredential()
			if hasPasskey {
				hb.WriteElementOpen("form", "class", "fw p")
				hb.WriteElementOpen(
					"input", "id", "loginwebauthn", "type", "button", "class", "hide",
					"value", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "loginpasskey"),
				)
				hb.WriteElementClose("form")
			}
			// OIDC login
			hasOIDCLink := a.hasOIDCLink()
			if hasOIDCLink {
				hb.WriteElementOpen("form", "class", "fw p", "method", "post", "action", oidcLoginPath, "id", "oidcloginform")
				hb.WriteElementOpen("input", "id", "loginoidcbutton", "type", "submit", "value", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "loginoidc"))
				hb.WriteElementClose("form")
			}
			// Author (required for some IndieWeb apps)
			a.renderAuthor(hb)
			// Scripts
			if hasPasskey {
				hb.WriteElementOpen("script", "src", a.assetFileName("js/webauthn.js"), "integrity", a.assetFileHash("js/webauthn.js"), "defer", "")
				hb.WriteElementClose("script")
			}
			if hasOIDCLink {
				hb.WriteElementOpen("script", "src", a.assetFileName("js/oidc.js"), "integrity", a.assetFileHash("js/oidc.js"), "defer", "")
				hb.WriteElementClose("script")
			}
			hb.WriteElementClose("main")
		},
	)
}

func (a *goBlog) renderSearch(hb *htmlbuilder.HTMLBuilder, rd *renderData) {
	sc := rd.Blog.Search
	renderedSearchTitle := cmp.Or(a.renderMdTitle(sc.Title), a.ts.GetTemplateStringVariant(rd.Blog.Lang, "search"))
	a.renderBase(
		hb, rd,
		func(hb *htmlbuilder.HTMLBuilder) {
			rd.renderTitleTag(hb, renderedSearchTitle)
		},
		func(hb *htmlbuilder.HTMLBuilder) {
			hb.WriteElementOpen("main")
			// Title
			hb.WriteTextElement("h1", renderedSearchTitle)
			// Description
			if sc.Description != "" {
				_ = a.renderMarkdownToWriter(hb, sc.Description)
			}
			hb.WriteElementOpen("hr")
			// Form
			hb.WriteElementOpen("form", "class", "fw p", "method", "get")
			// Search
			args := []any{"type", "text", "name", "q", "required", ""}
			if sc.Placeholder != "" {
				args = append(args, "placeholder", a.renderMdTitle(sc.Placeholder))
			}
			hb.WriteElementOpen("input", args...)
			// Submit
			hb.WriteElementOpen("input", "type", "submit", "value", "🔍 "+a.ts.GetTemplateStringVariant(rd.Blog.Lang, "search"))
			hb.WriteElementClose("form")
			hb.WriteElementClose("main")
		},
	)
}

// writeCommentText writes comment text as escaped HTML, with newlines as line breaks.
func writeCommentText(hb *htmlbuilder.HTMLBuilder, text string) {
	first := true
	for line := range strings.SplitSeq(normalizeLineEndings(text), "\n") {
		if !first {
			hb.WriteElementOpen("br")
		}
		first = false
		hb.WriteEscaped(line)
	}
}

func (a *goBlog) renderComment(h *htmlbuilder.HTMLBuilder, rd *renderData) {
	c, ok := rd.Data.(*comment)
	if !ok {
		return
	}
	title := fmt.Sprintf("%s %s", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "acommentby"), c.Name)
	a.renderBase(
		h, rd,
		func(hb *htmlbuilder.HTMLBuilder) {
			rd.renderTitleTag(hb, title)
		},
		func(hb *htmlbuilder.HTMLBuilder) {
			hb.WriteElementOpen("main", "class", "h-entry")
			// Title
			hb.WriteTextElement("h1", title)
			// Target
			hb.WriteElementOpen("p")
			hb.WriteTextElement("a", a.getFullAddress(c.Target), "class", "u-in-reply-to", "href", a.getFullAddress(c.Target))
			hb.WriteElementClose("p")
			// Author
			hb.WriteElementOpen("p", "class", "p-author h-card")
			if c.Website != "" {
				hb.WriteTextElement("a", c.Name, "class", "p-name u-url", "target", "_blank", "rel", "nofollow noopener noreferrer ugc", "href", c.Website)
			} else {
				hb.WriteTextElement("span", c.Name, "class", "p-name")
			}
			hb.WriteElementClose("p")
			// Content
			hb.WriteElementOpen("p", "class", "e-content")
			writeCommentText(hb, c.Comment)
			hb.WriteElementClose("p")
			// Original
			if c.Original != "" {
				hb.WriteElementOpen("p", "class", "")
				hb.WriteTextElement("a", c.Original, "class", "u-url", "target", "_blank", "rel", "nofollow noopener noreferrer ugc", "href", c.Original)
				hb.WriteElementClose("p")
			}
			hb.WriteElementClose("main")
			// Editor
			if rd.LoggedIn() {
				hb.WriteElementOpen("div", "class", "actions")
				hb.WriteTextElement("a", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "edit"), "class", "button", "href", rd.Blog.getRelativePath(fmt.Sprintf("%s%s?id=%d", commentPath, commentEditSubPath, c.ID)))
				hb.WriteElementClose("div")
			}
			// Interactions
			if a.commentsEnabled(rd.Blog) {
				a.renderInteractions(hb, rd)
			}
		},
	)
}

type indexRenderData struct {
	pagination
	title, description string
	posts              []*post
	summaryTemplate    summaryTyp
	withoutFeeds       bool
}

func (a *goBlog) renderIndex(hb *htmlbuilder.HTMLBuilder, rd *renderData) {
	id, ok := rd.Data.(*indexRenderData)
	if !ok {
		return
	}
	renderedIndexTitle := a.renderMdTitle(id.title)
	a.renderBase(
		hb, rd,
		func(hb *htmlbuilder.HTMLBuilder) {
			// Title
			rd.renderTitleTag(hb, renderedIndexTitle)
			// Feeds
			feedTitle := ""
			if renderedIndexTitle != "" {
				feedTitle = " (" + renderedIndexTitle + ")"
			}
			if !id.withoutFeeds && a.getFullAddress(id.first+".rss")+id.query != a.getFullAddress(rd.Blog.Path+".rss") {
				hb.WriteElementOpen("link", "rel", "alternate", "type", "application/rss+xml", "title", "RSS"+feedTitle, "href", a.getFullAddress(id.first+".rss")+id.query)
				hb.WriteElementOpen("link", "rel", "alternate", "type", "application/atom+xml", "title", "ATOM"+feedTitle, "href", a.getFullAddress(id.first+".atom")+id.query)
				hb.WriteElementOpen("link", "rel", "alternate", "type", "application/feed+json", "title", "JSON Feed"+feedTitle, "href", a.getFullAddress(id.first+".json")+id.query)
			}
		},
		func(hb *htmlbuilder.HTMLBuilder) {
			hb.WriteElementOpen("main", "class", "h-feed")
			hb.WriteElement("data", "class", "u-url", "value", rd.Canonical)
			titleOrDesc := false
			// Title
			if renderedIndexTitle != "" && !rd.IsHome {
				titleOrDesc = true
				hb.WriteTextElement("h1", renderedIndexTitle, "class", "p-name")
			} else {
				hb.WriteElement("data", "class", "p-name", "value", rd.renderedBlogTitle)
			}
			// Description
			if id.description != "" {
				titleOrDesc = true
				_ = a.renderMarkdownToWriter(hb, id.description)
			}
			if titleOrDesc {
				hb.WriteElementOpen("hr")
			}
			if len(id.posts) > 0 {
				// Posts
				for _, p := range id.posts {
					a.renderSummary(hb, rd, rd.Blog, p, id.summaryTemplate)
				}
			} else {
				// No posts
				hb.WriteTextElement("p", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "noposts"))
			}
			// Navigation
			a.renderPagination(hb, rd.Blog, id.pagination)
			// Author
			a.renderAuthor(hb)
			hb.WriteElementClose("main")
		},
	)
}

func (a *goBlog) renderBlogStats(hb *htmlbuilder.HTMLBuilder, rd *renderData) {
	bsd, ok := rd.Data.(*blogStatsData)
	if !ok {
		return
	}
	bs := rd.Blog.BlogStats
	renderedTitle := cmp.Or(a.renderMdTitle(bs.Title), a.ts.GetTemplateStringVariant(rd.Blog.Lang, "blogstats"))
	a.renderBase(
		hb, rd,
		func(hb *htmlbuilder.HTMLBuilder) {
			rd.renderTitleTag(hb, renderedTitle)
		},
		func(hb *htmlbuilder.HTMLBuilder) {
			hb.WriteElementOpen("main")
			// Title
			hb.WriteTextElement("h1", renderedTitle)
			// Description
			if bs.Description != "" {
				_ = a.renderMarkdownToWriter(hb, bs.Description)
			}
			a.renderBlogStatsArchive(hb, rd.Blog, bsd)
			hb.WriteElementClose("main")
			// Interactions
			if a.commentsEnabled(rd.Blog) {
				a.renderInteractions(hb, rd)
			}
		},
	)
}

func (row blogStatsRow) values() [4]string {
	return [4]string{row.Posts, row.Words, row.Chars, row.WordsPerPost}
}

func (a *goBlog) renderBlogStatsArchive(hb *htmlbuilder.HTMLBuilder, blog *configBlog, stats *blogStatsData) {
	tr := func(key string) string { return a.ts.GetTemplateStringVariant(blog.Lang, key) }
	labels := []string{tr("posts"), tr("words"), tr("chars"), tr("wordsperpost")}
	printer := message.NewPrinter(language.Make(blog.Lang))
	summary := func(label string, row blogStatsRow) {
		hb.WriteTextElement("h2", label)
		hb.WriteElementOpen("dl", "class", "stats-summary")
		for i, value := range row.values() {
			if n, err := strconv.ParseInt(value, 10, 64); err == nil {
				value = printer.Sprintf("%d", n)
			}
			if i > 0 {
				value = "≈" + value
			}
			hb.WriteElementOpen("div")
			hb.WriteTextElement("dt", labels[i])
			hb.WriteTextElement("dd", value)
			hb.WriteElementClose("div")
		}
		hb.WriteElementClose("dl")
	}
	summary(tr("total"), stats.Total)
	if stats.Total.Posts == "0" {
		hb.WriteTextElement("p", tr("noposts"))
	}
	counts, busiest := stats.monthlyActivity()
	peak := counts[busiest]
	if busiest != "" {
		hb.WriteTextElement("h2", tr("statsactivity"))
		hb.WriteElementOpen("p", "class", "stats-highlights")
		hb.WriteTextElement("span", tr("statsactivemonths")+": "+strconv.Itoa(len(counts)))
		hb.WriteElementOpen("span")
		hb.WriteEscaped(tr("statspeak") + ": ")
		hb.WriteTextElement("a", busiest, "href", blog.getRelativePath(strings.ReplaceAll(busiest, "-", "/")))
		hb.WriteEscaped(" (" + strconv.Itoa(peak) + ")")
		hb.WriteElementClose("span")
		hb.WriteElementClose("p")
	}
	monthNames := strings.Fields(tr("statsmonths"))
	for _, year := range stats.Years {
		months := stats.Months[year.Name]
		yearPath := blog.getRelativePath(year.Name)
		hb.WriteElementOpen("section", "class", "stats-year")
		hb.WriteElementOpen("h3")
		hb.WriteTextElement("a", year.Name, "href", yearPath)
		hb.WriteTextElement("small", labels[0]+": "+year.Posts)
		hb.WriteElementClose("h3")
		hb.WriteElementOpen("div", "class", "stats-months")
		for i, name := range monthNames {
			month := fmt.Sprintf("%02d", i+1)
			period := year.Name + "-" + month
			count := counts[period]
			tag := "span"
			if count > 0 {
				tag = "a"
				hb.WriteElementOpen(tag, "href", yearPath+"/"+month, "aria-label", name+" "+year.Name+" · "+labels[0]+": "+strconv.Itoa(count))
			} else {
				hb.WriteElementOpen(tag)
			}
			hb.WriteElementOpen("svg", "viewBox", "0 0 1 "+strconv.Itoa(peak), "preserveAspectRatio", "none", "aria-hidden", "true")
			hb.WriteElement("rect", "width", 1, "y", peak-count, "height", count)
			hb.WriteElementClose("svg")
			hb.WriteTextElement("time", name, "datetime", period)
			hb.WriteTextElement("strong", strconv.Itoa(count))
			hb.WriteElementClose(tag)
		}
		hb.WriteElementClose("div")

		hb.WriteElementOpen("details")
		hb.WriteTextElement("summary", tr("statsdetails")+" · "+year.Name)
		renderStatsTable(hb, tr("statsperiod"), labels, year, months)
		hb.WriteElementsClose("details", "section")
	}
	if stats.NoDate.Posts != "0" {
		summary(tr("withoutdate"), stats.NoDate)
	}
}

func renderStatsTable(hb *htmlbuilder.HTMLBuilder, periodLabel string, labels []string, year blogStatsRow, months []blogStatsRow) {
	hb.WriteElementsOpen("table", "thead", "tr")
	hb.WriteTextElement("th", periodLabel, "scope", "col")
	for i, label := range labels {
		if i > 0 {
			label = "≈" + label
		}
		hb.WriteTextElement("th", label, "scope", "col")
	}
	hb.WriteElementsClose("tr", "thead")
	hb.WriteElementOpen("tbody")
	renderRow := func(period string, row blogStatsRow) {
		hb.WriteElementOpen("tr")
		hb.WriteTextElement("th", period, "scope", "row")
		for _, value := range row.values() {
			hb.WriteTextElement("td", value)
		}
		hb.WriteElementClose("tr")
	}
	renderRow(year.Name, year)
	for _, month := range months {
		renderRow(year.Name+"-"+month.Name, month)
	}
	hb.WriteElementsClose("tbody", "table")
}

type geoMapRenderData struct {
	noLocations bool
	locations   string
	tracks      string
}

func (a *goBlog) renderGeoMap(hb *htmlbuilder.HTMLBuilder, rd *renderData) {
	gmd, ok := rd.Data.(*geoMapRenderData)
	if !ok {
		return
	}
	title := cmp.Or(a.renderMdTitle(rd.Blog.Map.Title), a.ts.GetTemplateStringVariant(rd.Blog.Lang, "geomap"))
	a.renderBase(
		hb, rd,
		func(hb *htmlbuilder.HTMLBuilder) {
			rd.renderTitleTag(hb, title)
		},
		func(hb *htmlbuilder.HTMLBuilder) {
			hb.WriteElementOpen("main")
			hb.WriteTextElement("h1", title)
			if gmd.noLocations {
				hb.WriteTextElement("p", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "nolocations"))
			} else {
				a.renderMap(hb, "data-locations", gmd.locations, "data-tracks", gmd.tracks)
			}
			hb.WriteElementClose("main")
			if a.commentsEnabled(rd.Blog) {
				a.renderInteractions(hb, rd)
			}
		},
	)
}

type blogrollRenderData struct {
	title       string
	description string
	outlines    []*opml.Outline
	download    string
	refresh     string
}

func (a *goBlog) renderBlogroll(hb *htmlbuilder.HTMLBuilder, rd *renderData) {
	bd, ok := rd.Data.(*blogrollRenderData)
	if !ok {
		return
	}
	renderedTitle := cmp.Or(a.renderMdTitle(bd.title), a.ts.GetTemplateStringVariant(rd.Blog.Lang, "blogroll"))
	a.renderBase(
		hb, rd,
		func(hb *htmlbuilder.HTMLBuilder) {
			rd.renderTitleTag(hb, renderedTitle)
		},
		func(hb *htmlbuilder.HTMLBuilder) {
			hb.WriteElementOpen("main")
			// Title
			hb.WriteTextElement("h1", renderedTitle)
			// Description
			if bd.description != "" {
				hb.WriteElementOpen("p")
				_ = a.renderMarkdownToWriter(hb, bd.description)
				hb.WriteElementClose("p")
			}
			// Download button
			hb.WriteElementOpen("p")
			hb.WriteTextElement("a", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "download"), "href", bd.download, "class", "button", "download", "")
			hb.WriteElementClose("p")
			// Outlines
			for _, category := range bd.outlines {
				categoryTitle := category.Title
				if categoryTitle == "" {
					categoryTitle = category.Text
				}
				hb.WriteTextElement("h2", fmt.Sprintf("%s (%d)", categoryTitle, len(category.Outlines)), "id", urlize(categoryTitle))
				hb.WriteElementOpen("ul")
				for _, blog := range category.Outlines {
					blogTitle := blog.Title
					if blogTitle == "" {
						blogTitle = blog.Text
					}
					hb.WriteElementOpen("li")
					hb.WriteTextElement("a", blogTitle, "href", blog.HTMLURL, "target", "_blank")
					hb.WriteUnescaped(" (")
					hb.WriteTextElement("a", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "feed"), "href", blog.XMLURL, "target", "_blank")
					hb.WriteUnescaped(")")
					if blog.Description != "" {
						hb.WriteEscaped(" — ")
						hb.WriteTextElement("i", blog.Description)
					}
					hb.WriteElementClose("li")
				}
				hb.WriteElementClose("ul")
			}
			hb.WriteElementClose("main")
			// Actions
			if rd.LoggedIn() {
				hb.WriteElementOpen("div", "class", "actions")
				hb.WriteElementOpen("form", "method", "post", "action", bd.refresh)
				hb.WriteElementOpen("input", "type", "submit", "value", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "update"))
				hb.WriteElementClose("form")
				hb.WriteElementClose("div")
			}
			// Interactions
			if a.commentsEnabled(rd.Blog) {
				a.renderInteractions(hb, rd)
			}
		},
	)
}

type contactRenderData struct {
	title       string
	description string
	privacy     string
}

func (a *goBlog) renderContact(hb *htmlbuilder.HTMLBuilder, rd *renderData) {
	cd, ok := rd.Data.(*contactRenderData)
	if !ok {
		return
	}
	renderedTitle := cmp.Or(a.renderMdTitle(cd.title), a.ts.GetTemplateStringVariant(rd.Blog.Lang, "contact"))
	a.renderBase(
		hb, rd,
		func(hb *htmlbuilder.HTMLBuilder) {
			rd.renderTitleTag(hb, renderedTitle)
		},
		func(hb *htmlbuilder.HTMLBuilder) {
			hb.WriteElementOpen("main")
			// Title
			hb.WriteTextElement("h1", renderedTitle)
			// Description
			if cd.description != "" {
				_ = a.renderMarkdownToWriter(hb, cd.description)
			}
			// Form
			hb.WriteElementOpen("form", "class", "fw p", "method", "post")
			// Name (optional)
			hb.WriteElementOpen("input", "type", "text", "name", "name", "placeholder", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "nameopt"))
			// Website (optional)
			hb.WriteElementOpen("input", "type", "url", "name", "website", "placeholder", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "websiteopt"))
			// Email (optional)
			hb.WriteElementOpen("input", "type", "email", "name", "email", "placeholder", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "emailopt"))
			// Message (required)
			hb.WriteElementOpen("textarea", "name", "message", "placeholder", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "message"), "required", "")
			hb.WriteElementClose("textarea")
			// Send
			if cd.privacy != "" {
				_ = a.renderMarkdownToWriter(hb, cd.privacy)
				hb.WriteElementOpen("input", "type", "submit", "value", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "contactagreesend"))
			} else {
				hb.WriteElementOpen("input", "type", "submit", "value", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "contactsend"))
			}
			hb.WriteElementsClose("form", "main")
		},
	)
}

func (a *goBlog) renderContactSent(hb *htmlbuilder.HTMLBuilder, rd *renderData) {
	a.renderBase(
		hb, rd,
		func(hb *htmlbuilder.HTMLBuilder) {
			rd.renderTitleTag(hb, a.ts.GetTemplateStringVariant(rd.Blog.Lang, "messagesent"))
		},
		func(hb *htmlbuilder.HTMLBuilder) {
			hb.WriteElementOpen("main")
			hb.WriteTextElement("h1", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "messagesent"))
			hb.WriteElementClose("main")
		},
	)
}

type captchaRenderData struct {
	captchaMethod  string
	captchaHeaders string
	captchaBody    string
	captchaID      string
}

func (a *goBlog) renderCaptcha(hb *htmlbuilder.HTMLBuilder, rd *renderData) {
	crd, ok := rd.Data.(*captchaRenderData)
	if !ok {
		return
	}
	title := a.ts.GetTemplateStringVariant(rd.Blog.Lang, "captcha")
	a.renderBase(
		hb, rd,
		func(hb *htmlbuilder.HTMLBuilder) {
			rd.renderTitleTag(hb, title)
		},
		func(hb *htmlbuilder.HTMLBuilder) {
			hb.WriteElementOpen("main")
			// Title
			hb.WriteTextElement("h1", title)
			// Captcha image
			hb.WriteElementOpen("p")
			hb.WriteElementOpen("img", "src", "/captcha/"+crd.captchaID+".png", "class", "captchaimg")
			hb.WriteElementClose("p")
			// Form
			hb.WriteElementOpen("form", "class", "fw p", "method", "post")
			// Hidden fields
			hb.WriteElementOpen("input", "type", "hidden", "name", "captchaaction", "value", "captcha")
			hb.WriteElementOpen("input", "type", "hidden", "name", "captchamethod", "value", crd.captchaMethod)
			hb.WriteElementOpen("input", "type", "hidden", "name", "captchaheaders", "value", crd.captchaHeaders)
			hb.WriteElementOpen("input", "type", "hidden", "name", "captchabody", "value", crd.captchaBody)
			// Text
			hb.WriteElementOpen("input", "type", "text", "name", "digits", "placeholder", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "captchainstructions"), "required", "")
			// Submit
			hb.WriteElementOpen("input", "type", "submit", "value", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "submit"))
			hb.WriteElementClose("form")
			hb.WriteElementClose("main")
		},
	)
}

type taxonomyRenderData struct {
	taxonomy *configTaxonomy
	values   []taxonomyCount
}

func (a *goBlog) renderTaxonomy(hb *htmlbuilder.HTMLBuilder, rd *renderData) {
	trd, ok := rd.Data.(*taxonomyRenderData)
	if !ok {
		return
	}
	renderedTitle := cmp.Or(a.renderMdTitle(trd.taxonomy.Title), trd.taxonomy.Name)
	a.renderBase(
		hb, rd,
		func(hb *htmlbuilder.HTMLBuilder) {
			rd.renderTitleTag(hb, renderedTitle)
		},
		func(hb *htmlbuilder.HTMLBuilder) {
			hb.WriteElementOpen("main")
			// Title
			hb.WriteTextElement("h1", renderedTitle)
			// Description
			if trd.taxonomy.Description != "" {
				_ = a.renderMarkdownToWriter(hb, trd.taxonomy.Description)
			}
			if len(trd.values) > 0 {
				least, most := trd.values[len(trd.values)-1].count, trd.values[0].count
				hb.WriteElementOpen("ol", "class", "taxonomy-list")
				for _, tag := range trd.values {
					hb.WriteElementOpen("li", "data-weight", strconv.Itoa(taxonomyWeight(tag.count, least, most)))
					hb.WriteElementOpen("a", "href", rd.Blog.getRelativePath("/"+trd.taxonomy.Name+"/"+urlize(tag.value)))
					hb.WriteEscaped(tag.value)
					hb.WriteUnescaped(" ")
					hb.WriteTextElement("small", strconv.Itoa(tag.count))
					hb.WriteElementClose("a")
					hb.WriteElementClose("li")
				}
				hb.WriteElementClose("ol")
			}
			hb.WriteElementClose("main")
		},
	)
}

func (a *goBlog) renderPost(hb *htmlbuilder.HTMLBuilder, rd *renderData) {
	p, ok := rd.Data.(*post)
	if !ok {
		return
	}
	title, summary := a.postTitleAndSummary(p, rd.Description == "")
	if rd.Description == "" {
		rd.Description = summary
		rd.descriptionIsText = p.firstParameter("summary") == ""
	}
	a.renderBase(
		hb, rd,
		func(hb *htmlbuilder.HTMLBuilder) {
			rd.renderTitleTag(hb, title)
			if p.hasFencedCodeBlock() {
				hb.WriteElementOpen("link", "rel", "stylesheet", "href", a.assetFileName("css/chroma.css"))
			}
			a.renderPostHeadMeta(hb, p)
			a.renderPostOpenGraphMeta(hb, rd, p, title, true)
			a.renderPostJSONLD(hb, rd, p, title)
			a.renderPostHreflang(hb, p)
			if su := a.shortPostURL(p); su != "" {
				hb.WriteElementOpen("link", "rel", "shortlink", "href", su)
			}
		},
		func(origHb *htmlbuilder.HTMLBuilder) {
			// Wrap plugins
			hb, finish := a.wrapForPlugins(origHb, pluginUIPostType, a.filterUIPlugins(pluginUIPostType, a.getPlugins(pluginUIPostType), rd.prc), func(plugin any, doc *goquery.Document) {
				plugin.(plugintypes.UIPost).RenderPost(rd.prc, p, doc)
			}, selectorBodyInner)
			defer finish()
			// Render...
			hb.WriteElementOpen("main", "class", "h-entry")
			// URL (hidden just for microformats)
			hb.WriteElementOpen("data", "value", a.getFullAddress(p.Path), "class", "u-url hide")
			hb.WriteElementClose("data")
			// Start article
			hb.WriteElementOpen("article")
			// Title
			a.renderPostTitle(hb, p, title)
			// Post meta
			a.renderPostMeta(hb, p, rd.Blog, "post")
			// Post actions
			hb.WriteElementOpen("div", "class", "actions")
			// Share button
			a.renderShareButton(hb, p, rd.Blog, title)
			// Translate button
			a.renderTranslateButton(hb, p, rd.Blog)
			// Speak button
			if !rd.Blog.hideSpeakButton {
				hb.WriteElementOpen("button", "id", "speakBtn", "class", "hide", "data-speak", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "speak"), "data-stopspeak", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "stopspeak"))
				hb.WriteElementClose("button")
				scriptFile := lo.If(p.TTS() != "", "js/tts.js").Else("js/speak.js")
				hb.WriteElementOpen("script", "defer", "", "src", a.assetFileName(scriptFile), "integrity", a.assetFileHash(scriptFile))
				hb.WriteElementClose("script")
			}
			// Close post actions
			hb.WriteElementClose("div")
			// TTS
			if tts := p.TTS(); tts != "" && !rd.Blog.hideSpeakButton {
				hb.WriteElementOpen("div", "class", "p hide", "id", "tts")
				hb.WriteElementOpen("audio", "controls", "", "preload", "none", "id", "tts-audio")
				hb.WriteElementOpen("source", "src", tts)
				hb.WriteElementClose("source")
				hb.WriteElementClose("audio")
				hb.WriteElementClose("div")
			}
			// Old content warning
			a.renderOldContentWarning(hb, p, rd.Blog)
			// Content
			a.postHTMLToWriter(hb, &postHTMLOptions{p: p})
			// External Videp
			a.renderPostVideo(hb, p)
			// GPS Track
			a.renderPostTrack(hb, p, rd.Blog, false)
			hb.WriteElementClose("article")
			// Author
			a.renderAuthor(hb)
			hb.WriteElementClose("main")
			// Reactions
			a.renderPostReactions(hb, p)
			// Post edit actions
			if rd.LoggedIn() {
				hb.WriteElementOpen("div", "class", "actions", "id", "posteditactions")
				// Update
				hb.WriteElementOpen("form", "method", "post", "action", rd.Blog.getRelativePath("/editor")+"#update")
				hb.WriteElementOpen("input", "type", "hidden", "name", "editoraction", "value", "loadupdate")
				hb.WriteElementOpen("input", "type", "hidden", "name", "path", "value", p.Path)
				hb.WriteElementOpen("input", "type", "submit", "value", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "update"))
				hb.WriteElementClose("form")
				// Delete
				hb.WriteElementOpen("form", "method", "post", "action", rd.Blog.getRelativePath("/editor"))
				hb.WriteElementOpen("input", "type", "hidden", "name", "editoraction", "value", "delete")
				hb.WriteElementOpen("input", "type", "hidden", "name", "url", "value", rd.Canonical)
				hb.WriteElementOpen("input", "type", "submit", "value", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "delete"), "class", "confirm", "data-confirmmessage", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "confirmdelete"))
				hb.WriteElementClose("form")
				// Undelete
				if p.Deleted() {
					hb.WriteElementOpen("form", "method", "post", "action", rd.Blog.getRelativePath("/editor"))
					hb.WriteElementOpen("input", "type", "hidden", "name", "editoraction", "value", "undelete")
					hb.WriteElementOpen("input", "type", "hidden", "name", "url", "value", rd.Canonical)
					hb.WriteElementOpen("input", "type", "submit", "value", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "undelete"))
					hb.WriteElementClose("form")
				}
				// Change visibility
				for _, visibility := range []postVisibility{visibilityPublic, visibilityUnlisted, visibilityPrivate} {
					if p.Visibility != visibility {
						hb.WriteElementOpen("form", "method", "post", "action", rd.Blog.getRelativePath("/editor"))
						hb.WriteElementOpen("input", "type", "hidden", "name", "editoraction", "value", "visibility")
						hb.WriteElementOpen("input", "type", "hidden", "name", "visibility", "value", string(visibility))
						hb.WriteElementOpen("input", "type", "hidden", "name", "url", "value", rd.Canonical)
						hb.WriteElementOpen("input", "type", "submit", "value", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "changevisibility-"+string(visibility)))
						hb.WriteElementClose("form")
					}
				}
				// TTS
				if a.ttsEnabled() {
					hb.WriteElementOpen("form", "method", "post", "action", rd.Blog.getRelativePath("/editor"))
					hb.WriteElementOpen("input", "type", "hidden", "name", "editoraction", "value", "tts")
					hb.WriteElementOpen("input", "type", "hidden", "name", "url", "value", rd.Canonical)
					hb.WriteElementOpen("input", "type", "submit", "value", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "gentts"))
					hb.WriteElementClose("form")
				}
				hb.WriteElementOpen("script", "defer", "", "src", a.assetFileName("js/formconfirm.js"), "integrity", a.assetFileHash("js/formconfirm.js"))
				hb.WriteElementClose("script")
				hb.WriteElementClose("div")
			}
			// Comments
			if a.commentsEnabledForPost(p) {
				a.renderInteractions(hb, rd)
			}
		},
	)
}

func (a *goBlog) renderStaticHome(hb *htmlbuilder.HTMLBuilder, rd *renderData) {
	p, ok := rd.Data.(*post)
	if !ok {
		return
	}
	a.renderBase(
		hb, rd,
		func(hb *htmlbuilder.HTMLBuilder) {
			rd.renderTitleTag(hb, "")
			a.renderPostHeadMeta(hb, p)
			a.renderPostOpenGraphMeta(hb, rd, p, "", false)
			a.renderPostJSONLD(hb, rd, p, "")
			a.renderPostHreflang(hb, p)
		},
		func(hb *htmlbuilder.HTMLBuilder) {
			hb.WriteElementOpen("main", "class", "h-entry")
			hb.WriteElementOpen("article")
			// URL (hidden just for microformats)
			hb.WriteElementOpen("data", "value", a.getFullAddress(p.Path), "class", "u-url hide")
			hb.WriteElementClose("data")
			// Content
			if p.Content != "" {
				// Content
				a.postHTMLToWriter(hb, &postHTMLOptions{p: p})
			}
			// Author
			a.renderAuthor(hb)
			hb.WriteElementClose("article")
			hb.WriteElementClose("main")
			// Update
			if rd.LoggedIn() {
				hb.WriteElementOpen("div", "class", "actions")
				hb.WriteElementOpen("form", "method", "post", "action", rd.Blog.getRelativePath("/editor")+"#update")
				hb.WriteElementOpen("input", "type", "hidden", "name", "editoraction", "value", "loadupdate")
				hb.WriteElementOpen("input", "type", "hidden", "name", "path", "value", p.Path)
				hb.WriteElementOpen("input", "type", "submit", "value", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "update"))
				hb.WriteElementClose("form")
				hb.WriteElementClose("div")
			}
		},
	)
}

func (a *goBlog) renderOAuthAuthorize(hb *htmlbuilder.HTMLBuilder, rd *renderData) {
	data, ok := rd.Data.(*oauthAuthorizeData)
	if !ok {
		return
	}
	a.renderBase(
		hb, rd,
		func(hb *htmlbuilder.HTMLBuilder) {
			rd.renderTitleTag(hb, a.ts.GetTemplateStringVariant(rd.Blog.Lang, "authorization"))
		},
		func(hb *htmlbuilder.HTMLBuilder) {
			hb.WriteElementOpen("main")
			hb.WriteTextElement("h1", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "authorization"))
			hb.WriteElementClose("main")
			hb.WriteElementOpen("form", "method", "post", "action", oauthAuthorizePath, "class", "p")
			if data.AppName != "" {
				hb.WriteElementOpen("p")
				hb.WriteTextElement("strong", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "appname")+":")
				hb.WriteUnescaped(" ")
				hb.WriteEscaped(data.AppName)
				hb.WriteElementClose("p")
			}
			if len(data.Scopes) > 0 {
				hb.WriteTextElement("h3", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "scopes"))
				hb.WriteElementOpen("ul")
				for _, scope := range data.Scopes {
					hb.WriteTextElement("li", scope)
				}
				hb.WriteElementClose("ul")
			}
			hb.WriteElementOpen("input", "type", "hidden", "name", "client_id", "value", data.ClientID)
			hb.WriteElementOpen("input", "type", "hidden", "name", "redirect_uri", "value", data.RedirectURI)
			hb.WriteElementOpen("input", "type", "hidden", "name", "scope", "value", data.Scope)
			hb.WriteElementOpen("input", "type", "hidden", "name", "state", "value", data.State)
			hb.WriteElementOpen("input", "type", "hidden", "name", "code_challenge", "value", data.CodeChallenge)
			hb.WriteElementOpen("input", "type", "hidden", "name", "code_challenge_method", "value", data.CodeChallengeMethod)
			hb.WriteElementOpen("input", "type", "submit", "value", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "authenticate"))
			hb.WriteElementClose("form")
		},
	)
}

type editorFilesRenderData struct {
	files        []*mediaFile
	originals    map[string]bool // set of original hashes that have optimizations
	variantsView bool            // true when viewing variants for a specific original
}

func (a *goBlog) renderEditorFiles(hb *htmlbuilder.HTMLBuilder, rd *renderData) {
	ef, ok := rd.Data.(*editorFilesRenderData)
	if !ok {
		return
	}
	a.renderBase(
		hb, rd,
		func(hb *htmlbuilder.HTMLBuilder) {
			rd.renderTitleTag(hb, a.ts.GetTemplateStringVariant(rd.Blog.Lang, "mediafiles"))
		},
		func(hb *htmlbuilder.HTMLBuilder) {
			hb.WriteElementOpen("main")
			// Title
			hb.WriteTextElement("h1", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "mediafiles"))
			// Files
			if len(ef.files) > 0 {
				// Form
				hb.WriteElementOpen("form", "method", "post", "class", "fw p")
				// Select
				hb.WriteElementOpen("select", "name", "filename")
				for _, f := range ef.files {
					label := fmt.Sprintf("%s (%s), %s", f.Name, f.Time.Local().Format(isoDateFormat), mBytesString(f.Size))
					if idx := strings.LastIndex(f.Name, "."); idx >= 0 {
						if ef.originals[f.Name[:idx]] {
							label += " (optimized)"
						}
					}
					hb.WriteTextElement("option", label, "value", f.Name)
				}
				hb.WriteElementClose("select")
				// View button
				hb.WriteElementOpen(
					"input", "type", "submit", "value", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "view"),
					"formaction", rd.Blog.getRelativePath(editorPath+editorFileViewPath),
				)
				if ef.variantsView {
					// Delete button
					hb.WriteElementOpen(
						"input", "type", "submit", "value", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "delete"),
						"formaction", rd.Blog.getRelativePath(editorPath+editorFileDeletePath),
						"class", "confirm", "data-confirmmessage", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "confirmdelete"),
					)
				} else {
					// Uses button
					hb.WriteElementOpen(
						"input", "type", "submit", "value", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "fileuses"),
						"formaction", rd.Blog.getRelativePath(editorPath+editorFileUsesPath),
					)
					// Delete button
					hb.WriteElementOpen(
						"input", "type", "submit", "value", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "delete"),
						"formaction", rd.Blog.getRelativePath(editorPath+editorFileDeletePath),
						"class", "confirm", "data-confirmmessage", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "confirmdelete"),
					)
					// Optimize button (only when media optimization is enabled)
					if a.mediaOptimizationEnabled() && a.mediaOptimizationImgproxyConfigured() {
						hb.WriteElementOpen(
							"input", "type", "submit", "value", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "optimize"),
							"formaction", rd.Blog.getRelativePath(editorPath+editorFileOptimizePath),
						)
					}
					// View variants button
					hb.WriteElementOpen(
						"input", "type", "submit", "value", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "viewvariants"),
						"formaction", rd.Blog.getRelativePath(editorPath+editorFileVariantsPath),
					)
				}
				hb.WriteElementOpen("script", "src", a.assetFileName("js/formconfirm.js"), "integrity", a.assetFileHash("js/formconfirm.js"), "defer", "")
				hb.WriteElementClose("script")
				hb.WriteElementClose("form")
			} else {
				hb.WriteTextElement("p", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "nofiles"))
			}
			hb.WriteElementClose("main")
		},
	)
}

type editorLinksRenderData struct {
	domains []*linkDomainStat
}

func (a *goBlog) renderEditorLinks(hb *htmlbuilder.HTMLBuilder, rd *renderData) {
	elr, ok := rd.Data.(*editorLinksRenderData)
	if !ok {
		return
	}
	a.renderBase(
		hb, rd,
		func(hb *htmlbuilder.HTMLBuilder) {
			rd.renderTitleTag(hb, a.ts.GetTemplateStringVariant(rd.Blog.Lang, "externallinks"))
		},
		func(hb *htmlbuilder.HTMLBuilder) {
			hb.WriteElementOpen("main")
			hb.WriteTextElement("h1", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "externallinks"))
			hb.WriteTextElement("p", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "externallinksdesc"))
			if len(elr.domains) == 0 {
				hb.WriteTextElement("p", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "noexternallinks"))
				hb.WriteElementClose("main")
				return
			}
			hb.WriteElementOpen("table", "class", "settings-table")
			hb.WriteElementOpen("tr")
			hb.WriteTextElement("th", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "domain"), "class", "expand")
			hb.WriteTextElement("th", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "posts"), "class", "fixed tar")
			hb.WriteTextElement("th", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "links"), "class", "fixed tar")
			hb.WriteElementClose("tr")
			for _, d := range elr.domains {
				hb.WriteElementOpen("tr")
				hb.WriteElementOpen("td", "class", "expand")
				hb.WriteTextElement("a", d.Domain, "href", rd.Blog.getRelativePath(editorPath+editorLinksPath)+"?domain="+url.QueryEscape(d.Domain))
				hb.WriteElementClose("td")
				hb.WriteTextElement("td", strconv.Itoa(len(d.Posts)), "class", "fixed tar")
				hb.WriteTextElement("td", strconv.Itoa(d.LinkCount), "class", "fixed tar")
				hb.WriteElementClose("tr")
			}
			hb.WriteElementClose("table")
			hb.WriteElementClose("main")
		},
	)
}

type editorLinkDomainRenderData struct {
	domain string
	stat   *linkDomainStat
}

func (a *goBlog) renderEditorLinkDomain(hb *htmlbuilder.HTMLBuilder, rd *renderData) {
	eld, ok := rd.Data.(*editorLinkDomainRenderData)
	if !ok {
		return
	}
	a.renderBase(
		hb, rd,
		func(hb *htmlbuilder.HTMLBuilder) {
			rd.renderTitleTag(hb, eld.domain)
		},
		func(hb *htmlbuilder.HTMLBuilder) {
			hb.WriteElementOpen("main")
			hb.WriteTextElement("h1", eld.domain)
			if eld.stat == nil || len(eld.stat.Posts) == 0 {
				hb.WriteTextElement("p", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "noposts"))
				hb.WriteElementClose("main")
				return
			}
			hb.WriteElementOpen("ul")
			for _, p := range eld.stat.Posts {
				hb.WriteElementOpen("li")
				hb.WriteTextElement("a", a.titleOrFallback(p), "href", p.Path)
				hb.WriteElementClose("li")
			}
			hb.WriteElementClose("ul")
			hb.WriteElementClose("main")
		},
	)
}

type notificationsRenderData struct {
	pagination
	notifications []*notification
}

func (a *goBlog) renderNotificationsAdmin(hb *htmlbuilder.HTMLBuilder, rd *renderData) {
	nrd, ok := rd.Data.(*notificationsRenderData)
	if !ok {
		return
	}
	a.renderBase(
		hb, rd,
		func(hb *htmlbuilder.HTMLBuilder) {
			rd.renderTitleTag(hb, a.ts.GetTemplateStringVariant(rd.Blog.Lang, "notifications"))
		},
		func(hb *htmlbuilder.HTMLBuilder) {
			hb.WriteElementOpen("main")
			// Title
			hb.WriteTextElement("h1", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "notifications"))
			// Delete all form
			hb.WriteElementOpen("form", "class", "actions", "method", "post", "action", "/notifications/delete")
			hb.WriteElementOpen("input", "type", "submit", "value", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "deleteall"))
			hb.WriteElementClose("form")
			// Notifications
			tdLocale := matchTimeDiffLocale(rd.Blog.Lang)
			for _, n := range nrd.notifications {
				hb.WriteElementOpen("div", "class", "p")
				// Date
				hb.WriteElementOpen("p")
				hb.WriteTextElement("i", timediff.TimeDiff(time.Unix(n.Time, 0), timediff.WithLocale(tdLocale)))
				hb.WriteElementClose("p")
				// Message
				hb.WriteTextElement("pre", n.Text)
				// Delete form
				hb.WriteElementOpen("form", "class", "actions", "method", "post", "action", "/notifications/delete")
				hb.WriteElementOpen("input", "type", "hidden", "name", "notificationid", "value", n.ID)
				hb.WriteElementOpen("input", "type", "submit", "value", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "delete"))
				hb.WriteElementClose("form")
				hb.WriteElementClose("div")
			}
			// Pagination
			a.renderPagination(hb, rd.Blog, nrd.pagination)
			hb.WriteElementClose("main")
		},
	)
}

type commentsRenderData struct {
	pagination
	comments []*comment
}

func (a *goBlog) renderCommentsAdmin(hb *htmlbuilder.HTMLBuilder, rd *renderData) {
	crd, ok := rd.Data.(*commentsRenderData)
	if !ok {
		return
	}
	a.renderBase(
		hb, rd,
		func(hb *htmlbuilder.HTMLBuilder) {
			rd.renderTitleTag(hb, a.ts.GetTemplateStringVariant(rd.Blog.Lang, "comments"))
		},
		func(hb *htmlbuilder.HTMLBuilder) {
			hb.WriteElementOpen("main")
			// Title
			hb.WriteTextElement("h1", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "comments"))
			// Comments
			for _, c := range crd.comments {
				hb.WriteElementOpen("div", "class", "p")
				// ID, Target, Name
				hb.WriteElementOpen("p")
				hb.WriteEscaped("ID: ")
				hb.WriteEscaped(fmt.Sprintf("%d", c.ID))
				hb.WriteElementOpen("br")
				hb.WriteEscaped("Target: ")
				hb.WriteTextElement("a", c.Target, "href", c.Target, "target", "_blank")
				hb.WriteElementOpen("br")
				hb.WriteEscaped("Name: ")
				if c.Website != "" {
					hb.WriteTextElement("a", c.Name, "href", c.Website, "target", "_blank", "rel", "nofollow noopener noreferrer ugc")
				} else {
					hb.WriteEscaped(c.Name)
				}
				if c.Original != "" {
					hb.WriteElementOpen("br")
					hb.WriteEscaped("Original: ")
					hb.WriteTextElement("a", c.Original, "href", c.Original, "target", "_blank", "rel", "nofollow noopener noreferrer ugc")
				}
				hb.WriteElementClose("p")
				// Comment
				hb.WriteElementOpen("p")
				writeCommentText(hb, c.Comment)
				hb.WriteElementClose("p")
				// Delete form
				hb.WriteElementOpen("form", "class", "actions", "method", "post", "action", rd.Blog.getRelativePath(commentPath+commentDeleteSubPath))
				hb.WriteElementOpen("input", "type", "hidden", "name", "commentid", "value", c.ID)
				hb.WriteElementOpen("input", "type", "submit", "value", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "delete"))
				hb.WriteElementClose("form")
				hb.WriteElementClose("div")
			}
			// Pagination
			a.renderPagination(hb, rd.Blog, crd.pagination)
			hb.WriteElementClose("main")
		},
	)
}

type webmentionRenderData struct {
	pagination
	mentions []*mention
}

func (a *goBlog) renderWebmentionAdmin(hb *htmlbuilder.HTMLBuilder, rd *renderData) {
	wrd, ok := rd.Data.(*webmentionRenderData)
	if !ok {
		return
	}
	a.renderBase(
		hb, rd,
		func(hb *htmlbuilder.HTMLBuilder) {
			rd.renderTitleTag(hb, a.ts.GetTemplateStringVariant(rd.Blog.Lang, "webmentions"))
		},
		func(hb *htmlbuilder.HTMLBuilder) {
			hb.WriteElementOpen("main")
			// Title
			hb.WriteTextElement("h1", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "webmentions"))
			// Notifications
			tdLocale := matchTimeDiffLocale(rd.Blog.Lang)
			for _, m := range wrd.mentions {
				hb.WriteElementOpen("div", "id", fmt.Sprintf("mention-%d", m.ID), "class", "p")
				hb.WriteElementOpen("p")
				// Source
				hb.WriteEscaped("From: ")
				hb.WriteTextElement("a", m.Source, "href", m.Source, "target", "_blank", "rel", "noopener noreferrer")
				hb.WriteElementOpen("br")
				// u-url
				if m.Source != m.URL {
					hb.WriteEscaped("u-url: ")
					hb.WriteTextElement("a", m.URL, "href", m.URL, "target", "_blank", "rel", "noopener noreferrer")
					hb.WriteElementOpen("br")
				}
				// Target
				hb.WriteEscaped("To: ")
				hb.WriteTextElement("a", m.Target, "href", m.Target, "target", "_blank")
				hb.WriteElementOpen("br")
				// Date
				hb.WriteEscaped("Created: ")
				hb.WriteEscaped(timediff.TimeDiff(time.Unix(m.Created, 0), timediff.WithLocale(tdLocale)))
				hb.WriteElementOpen("br")
				hb.WriteElementOpen("br")
				// Author
				if m.Author != "" {
					hb.WriteEscaped(m.Author)
					hb.WriteElementOpen("br")
				}
				// Title
				if m.Title != "" {
					hb.WriteTextElement("strong", m.Title)
					hb.WriteElementOpen("br")
				}
				// Content
				if m.Content != "" {
					hb.WriteTextElement("i", m.Content)
					hb.WriteElementOpen("br")
				}
				hb.WriteElementClose("p")
				replyEditorPath := rd.Blog.getRelativePath(editorPath)
				if replyBlog := a.webmentionTargetBlog(m.Target); replyBlog != "" {
					replyEditorPath = a.getRelativePath(replyBlog, editorPath)
				}
				replyParams := url.Values{
					"p:" + a.cfg.Micropub.ReplyParam: {m.Source},
					"p:visibility":                   {string(visibilityUnlisted)},
					"p:status":                       {string(statusPublished)},
				}
				// Actions
				hb.WriteElementOpen("form", "method", "post", "class", "actions")
				hb.WriteElementOpen("input", "type", "hidden", "name", "mentionid", "value", m.ID)
				hb.WriteElementOpen("input", "type", "hidden", "name", "redir", "value", fmt.Sprintf("%s#mention-%d", wrd.url(wrd.page), m.ID))
				// Reply to mention
				hb.WriteTextElement("a", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "reply"), "class", "button", "href", replyEditorPath+"?"+replyParams.Encode())
				if m.Status == webmentionStatusVerified {
					// Approve verified mention
					hb.WriteElementOpen("input", "type", "submit", "formaction", "/webmention/approve", "value", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "approve"))
				}
				// Delete mention
				hb.WriteElementOpen("input", "type", "submit", "formaction", "/webmention/delete", "value", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "delete"))
				// Reverify mention
				hb.WriteElementOpen("input", "type", "submit", "formaction", "/webmention/reverify", "value", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "reverify"))
				hb.WriteElementClose("form")
			}
			// Pagination
			a.renderPagination(hb, rd.Blog, wrd.pagination)
			hb.WriteElementClose("main")
		},
	)
}

type editorRenderData struct {
	updatePostURL     string
	updatePostContent string
	presetParams      map[string][]string
	drafts            *editorDrafts
	currentDraftID    string
	initialContent    string
	draftGeneration   uint64
}

func (a *goBlog) renderEditorDrafts(hb *htmlbuilder.HTMLBuilder, rd *renderData, edrd *editorRenderData) {
	if edrd.drafts == nil || len(edrd.drafts.Drafts) == 0 {
		return
	}
	lang := rd.Blog.Lang
	hb.WriteElementOpen("form", "method", "post", "class", "editor-drafts", "data-savefailed", a.ts.GetTemplateStringVariant(lang, "editordraftsavefailed"))
	hb.WriteElementOpen("input", "id", "editor-drafts-current", "type", "hidden", "name", "draft", "value", edrd.currentDraftID)
	hb.WriteElementOpen("select", "id", "editor-drafts-select")
	for _, draft := range a.editorDraftListEntries(lang, edrd.drafts) {
		if draft.ID == edrd.currentDraftID {
			hb.WriteTextElement("option", draft.Label, "value", draft.ID, "selected", "selected")
		} else {
			hb.WriteTextElement("option", draft.Label, "value", draft.ID)
		}
	}
	hb.WriteElementClose("select")
	hb.WriteElementOpen("button", "type", "submit", "name", "editoraction", "value", "newdraft")
	hb.WriteEscaped(a.ts.GetTemplateStringVariant(lang, "editornewdraft"))
	hb.WriteElementClose("button")
	hb.WriteElementOpen("button", "type", "submit", "name", "editoraction", "value", "deletedraft", "class", "confirm", "data-confirmmessage", a.ts.GetTemplateStringVariant(lang, "editordeletedraftconfirm"))
	hb.WriteEscaped(a.ts.GetTemplateStringVariant(lang, "editordeletedraft"))
	hb.WriteElementClose("button")
	hb.WriteElementClose("form")
}

func (a *goBlog) renderEditorToolbar(hb *htmlbuilder.HTMLBuilder, lang string) {
	hb.WriteElementOpen("div", "class", "editor-toolbar")
	for _, btn := range []struct {
		action, label, title string
	}{
		{"undo", "↩", a.ts.GetTemplateStringVariant(lang, "editorundo")},
		{"redo", "↪", a.ts.GetTemplateStringVariant(lang, "editorredo")},
		{"bold", "<b>B</b>", a.ts.GetTemplateStringVariant(lang, "editorbold")},
		{"italic", "<i>I</i>", a.ts.GetTemplateStringVariant(lang, "editoritalic")},
		{"strikethrough", "<s>S</s>", a.ts.GetTemplateStringVariant(lang, "editorstrikethrough")},
		{"link", "<b>L</b>", a.ts.GetTemplateStringVariant(lang, "editorlink")},
	} {
		hb.WriteElementOpen("button", "type", "button", "data-action", btn.action, "title", btn.title)
		hb.WriteUnescaped(btn.label)
		hb.WriteElementClose("button")
	}
	hb.WriteElement("div", "class", "editor-toolbar-spacer")
	hb.WriteElementClose("div")
}

func (a *goBlog) renderEditor(hb *htmlbuilder.HTMLBuilder, rd *renderData) {
	edrd, ok := rd.Data.(*editorRenderData)
	if !ok {
		return
	}
	a.renderBase(
		hb, rd,
		func(hb *htmlbuilder.HTMLBuilder) {
			rd.renderTitleTag(hb, a.ts.GetTemplateStringVariant(rd.Blog.Lang, "editor"))
			// Chroma CSS
			hb.WriteElementOpen("link", "rel", "stylesheet", "href", a.assetFileName("css/chroma.css"))
		},
		func(hb *htmlbuilder.HTMLBuilder) {
			hb.WriteElementOpen("main")
			// Title
			hb.WriteTextElement("h1", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "editor"))

			// Create
			hb.WriteTextElement("h2", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "create"))
			_ = a.renderMarkdownToWriter(hb, a.editorPostDesc(rd.Blog))
			syncEnabled := a.editorSyncEnabled(edrd.presetParams)
			if syncEnabled {
				a.renderEditorDrafts(hb, rd, edrd)
			}
			hb.WriteElementOpen("form", "method", "post", "enctype", "multipart/form-data", "class", "fw p")
			hb.WriteElementOpen("input", "type", "hidden", "name", "editoraction", "value", "createpost")
			if syncEnabled {
				hb.WriteElementOpen("input", "id", "editor-drafts-publish", "type", "hidden", "name", "draft", "value", edrd.currentDraftID)
			}
			hb.WriteElementOpen(
				"input", "id", "templatebtn", "type", "button",
				"value", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "editorusetemplate"),
				"class", "confirm", "data-confirmmessage", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "editorusetemplateconfirm"),
			)
			a.renderEditorToolbar(hb, rd.Blog.Lang)
			template := a.editorPostTemplate(rd.BlogString, rd.Blog, edrd.presetParams)
			content := edrd.initialContent
			wsPath := "/editor/ws?preview=1&sync=1"
			if syncEnabled {
				wsPath += "&draft=" + url.QueryEscape(edrd.currentDraftID)
			} else {
				content = template
				wsPath = "/editor/ws?preview=1"
			}
			hb.WriteTextElement(
				"textarea", content,
				"id", "editor-create",
				"name", "content",
				"class", "monospace h400p",
				"data-preview", "post-preview",
				"data-ws", rd.Blog.getRelativePath(wsPath),
				"data-template", template,
				"data-draft-generation", strconv.FormatUint(edrd.draftGeneration, 10),
			)
			for i := 1; i <= 3; i++ {
				hb.WriteElementOpen("input", "type", "file", "name", fmt.Sprintf("files%d", i), "multiple", "")
			}
			hb.WriteElementOpen("div", "id", "post-preview", "class", "hide")
			hb.WriteElementClose("div")
			hb.WriteElementOpen("input", "type", "submit", "value", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "create"))
			hb.WriteElementClose("form")

			// Update
			if edrd.updatePostURL != "" {
				hb.WriteTextElement("h2", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "update"), "id", "update")
				hb.WriteElementOpen("form", "method", "post", "class", "fw p", "action", "#update")
				hb.WriteElementOpen("input", "type", "hidden", "name", "editoraction", "value", "updatepost")
				hb.WriteElementOpen("input", "type", "hidden", "name", "url", "value", edrd.updatePostURL)
				a.renderEditorToolbar(hb, rd.Blog.Lang)
				hb.WriteTextElement(
					"textarea", edrd.updatePostContent,
					"id", "editor-update",
					"name", "content",
					"class", "monospace h400p",
					"data-preview", "update-preview",
					"data-ws", rd.Blog.getRelativePath("/editor/ws?preview=1"),
				)
				hb.WriteElementOpen("input", "type", "checkbox", "name", "options", "value", "noupdated", "id", "noupdated")
				hb.WriteTextElement("label", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "donotsetupdated"), "for", "noupdated")
				hb.WriteElementOpen("div", "id", "update-preview", "class", "hide")
				hb.WriteElementClose("div")
				hb.WriteElementOpen("input", "type", "submit", "value", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "update"))
				hb.WriteElementClose("form")
			}

			// Posts
			hb.WriteTextElement("h2", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "posts"))
			// Template
			postsListLink := func(path, title string) {
				hb.WriteElementOpen("p")
				hb.WriteTextElement("a", a.ts.GetTemplateStringVariant(rd.Blog.Lang, title), "href", rd.Blog.getRelativePath(path))
				hb.WriteElementClose("p")
			}
			// Drafts
			postsListLink("/editor/drafts", "drafts")
			// Private
			postsListLink("/editor/private", "privateposts")
			// Unlisted
			postsListLink("/editor/unlisted", "unlistedposts")
			// Scheduled
			postsListLink("/editor/scheduled", "scheduledposts")
			// Deleted
			postsListLink("/editor/deleted", "deletedposts")
			// External links
			postsListLink(editorPath+editorLinksPath, "externallinks")

			// Upload
			hb.WriteTextElement("h2", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "upload"))
			hb.WriteElementOpen("form", "class", "fw p", "method", "post", "enctype", "multipart/form-data")
			hb.WriteElementOpen("input", "type", "hidden", "name", "editoraction", "value", "upload")
			hb.WriteElementOpen("input", "type", "file", "name", "file")
			hb.WriteElementOpen("input", "type", "submit", "value", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "upload"))
			hb.WriteElementClose("form")
			// Media files
			hb.WriteElementOpen("p")
			hb.WriteTextElement("a", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "mediafiles"), "href", rd.Blog.getRelativePath(editorPath+editorFilesPath))
			hb.WriteElementClose("p")

			// Location-Helper
			hb.WriteTextElement("h2", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "location"))
			hb.WriteElementOpen("form", "class", "fw p")
			hb.WriteElementOpen(
				"input", "id", "geobtn", "type", "button",
				"value", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "locationget"),
				"data-failed", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "locationfailed"),
				"data-notsupported", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "locationnotsupported"),
			)
			hb.WriteElementOpen("input", "id", "geostatus", "type", "text", "class", "hide", "readonly", "")
			hb.WriteElementClose("form")

			// GPX-Helper
			hb.WriteTextElement("h2", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "gpxhelper"))
			hb.WriteTextElement("p", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "gpxhelperdesc"))
			hb.WriteElementOpen("form", "class", "fw p", "method", "post", "enctype", "multipart/form-data")
			hb.WriteElementOpen("input", "type", "hidden", "name", "editoraction", "value", "helpgpx")
			hb.WriteElementOpen("input", "type", "file", "name", "files", "multiple", "", "required", "")
			hb.WriteElementOpen("input", "type", "submit", "value", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "upload"))
			hb.WriteElementClose("form")

			hb.WriteElementClose("main")

			// Script
			hb.WriteElementOpen("script", "src", a.assetFileName("js/formconfirm.js"), "integrity", a.assetFileHash("js/formconfirm.js"), "defer", "")
			hb.WriteElementClose("script")
			hb.WriteElementOpen("script", "src", a.assetFileName("js/editor.js"), "integrity", a.assetFileHash("js/editor.js"), "defer", "")
			hb.WriteElementClose("script")
		},
	)
}

type settingsRenderData struct {
	blog                        string
	settings                    *blogSettings
	sections                    []*configSection
	defaultSection              string
	hideOldContentWarning       bool
	hideShareButton             bool
	hideTranslateButton         bool
	hideSpeakButton             bool
	addReplyTitle               bool
	addReplyContext             bool
	addLikeTitle                bool
	addLikeContext              bool
	userNick                    string
	userName                    string
	userEmail                   string
	showProfileImageInHeader    bool
	passkeys                    []*passkey
	appPasswords                []*appPassword
	hasTOTP                     bool
	hasDBPassword               bool
	newTotpSecret               string
	altAddresses                []string
	disableSendingWebmentions   bool
	disableReceivingWebmentions bool
	disableInterGoblogMentions  bool
	webmentionBlocklist         []*webmentionBlocklistEntry
	oidcEnabled                 bool
	oidcLinked                  bool
	oidcSubject                 string
	oidcIssuer                  string
}

type appPasswordCreatedRenderData struct {
	name  string
	token string
}

func (a *goBlog) renderSettings(hb *htmlbuilder.HTMLBuilder, rd *renderData) {
	srd, ok := rd.Data.(*settingsRenderData)
	if !ok {
		return
	}
	a.renderBase(
		hb, rd,
		func(hb *htmlbuilder.HTMLBuilder) {
			rd.renderTitleTag(hb, a.ts.GetTemplateStringVariant(rd.Blog.Lang, "settings"))
		},
		func(hb *htmlbuilder.HTMLBuilder) {
			hb.WriteElementOpen("main")

			// Title
			hb.WriteTextElement("h1", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "settings"))

			// General
			hb.WriteTextElement("h2", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "general"))

			booleanSettings := []struct {
				path           string
				name           string
				descriptionKey string
				value          bool
			}{
				{rd.Blog.getRelativePath(settingsPath + settingsHideOldContentWarningPath), hideOldContentWarningSetting, "hideoldcontentwarningdesc", srd.hideOldContentWarning},
				{rd.Blog.getRelativePath(settingsPath + settingsHideShareButtonPath), hideShareButtonSetting, "hidesharebuttondesc", srd.hideShareButton},
				{rd.Blog.getRelativePath(settingsPath + settingsHideTranslateButtonPath), hideTranslateButtonSetting, "hidetranslatebuttondesc", srd.hideTranslateButton},
				{rd.Blog.getRelativePath(settingsPath + settingsHideSpeakButtonPath), hideSpeakButtonSetting, "hidespeakbuttondesc", srd.hideSpeakButton},
				{rd.Blog.getRelativePath(settingsPath + settingsAddReplyTitlePath), addReplyTitleSetting, "addreplytitledesc", srd.addReplyTitle},
				{rd.Blog.getRelativePath(settingsPath + settingsAddReplyContextPath), addReplyContextSetting, "addreplycontextdesc", srd.addReplyContext},
				{rd.Blog.getRelativePath(settingsPath + settingsAddLikeTitlePath), addLikeTitleSetting, "addliketitledesc", srd.addLikeTitle},
				{rd.Blog.getRelativePath(settingsPath + settingsAddLikeContextPath), addLikeContextSetting, "addlikecontextdesc", srd.addLikeContext},
			}
			for _, bs := range booleanSettings {
				a.renderBooleanSetting(hb, rd, bs.path, a.ts.GetTemplateStringVariant(rd.Blog.Lang, bs.descriptionKey), bs.name, bs.value, false)
			}

			// Webmention settings
			a.renderWebmentionSettings(hb, rd, srd)

			// Blog settings (title, description)
			a.renderBlogSettings(hb, rd, srd)
			a.renderMenuSettings(hb, rd)

			// Reaction settings
			a.renderReactionSettings(hb, rd, srd)

			// User settings
			a.renderUserSettings(hb, rd, srd)

			// Security settings (Password, TOTP, Passkeys, App Passwords)
			a.renderSecuritySettings(hb, rd, srd)

			// Post sections
			a.renderPostSectionSettings(hb, rd, srd)

			// Scripts
			hb.WriteElementOpen("script", "src", a.assetFileName("js/settings.js"), "integrity", a.assetFileHash("js/settings.js"), "defer", "")
			hb.WriteElementClose("script")
			hb.WriteElementOpen("script", "src", a.assetFileName("js/formconfirm.js"), "integrity", a.assetFileHash("js/formconfirm.js"), "defer", "")
			hb.WriteElementClose("script")
			hb.WriteElementOpen("script", "src", a.assetFileName("js/webauthn.js"), "integrity", a.assetFileHash("js/webauthn.js"), "defer", "")
			hb.WriteElementClose("script")

			hb.WriteElementClose("main")
		},
	)
}

func (a *goBlog) renderConnectedApps(hb *htmlbuilder.HTMLBuilder, rd *renderData) {
	apps := rd.Data.([]connectedApp)
	title := a.ts.GetTemplateStringVariant(rd.Blog.Lang, "connectedapps")
	a.renderBase(hb, rd, func(hb *htmlbuilder.HTMLBuilder) {
		rd.renderTitleTag(hb, title)
	}, func(hb *htmlbuilder.HTMLBuilder) {
		hb.WriteElementOpen("main")
		hb.WriteTextElement("h1", title)
		descKey := "connectedappsdesc"
		if len(apps) == 0 {
			descKey = "noconnectedapps"
		}
		hb.WriteTextElement("p", a.ts.GetTemplateStringVariant(rd.Blog.Lang, descKey))
		if len(apps) > 0 {
			lastAuthorized := a.ts.GetTemplateStringVariant(rd.Blog.Lang, "lastauthorized")
			scopes := a.ts.GetTemplateStringVariant(rd.Blog.Lang, "scopes")
			noScopes := a.ts.GetTemplateStringVariant(rd.Blog.Lang, "noexplicitscopes")
			revokeAccess := a.ts.GetTemplateStringVariant(rd.Blog.Lang, "revokeaccess")
			confirmRevoke := a.ts.GetTemplateStringVariant(rd.Blog.Lang, "confirmrevokeaccess")
			revokePath := rd.Blog.getRelativePath(settingsPath + settingsRevokeAppPath)
			hb.WriteElementOpen("ul", "class", "settings-connected-apps")
			for _, app := range apps {
				hb.WriteElementOpen("li", "class", "p")
				hb.WriteElementOpen("div")
				if app.name != "" {
					hb.WriteTextElement("strong", app.name)
					hb.WriteElementOpen("br")
				}
				hb.WriteEscaped(app.clientID)
				hb.WriteElementOpen("br")
				hb.WriteElementOpen("small")
				hb.WriteEscaped(lastAuthorized + ": ")
				issued := time.Unix(app.lastAuthorized, 0).UTC()
				hb.WriteTextElement("time", issued.Format(time.DateOnly), "datetime", issued.Format(time.RFC3339))
				hb.WriteElementOpen("br")
				if len(app.scopes) == 0 {
					hb.WriteEscaped(noScopes)
				} else {
					hb.WriteEscaped(scopes + ": " + strings.Join(app.scopes, ", "))
				}
				hb.WriteElementsClose("small", "div")
				hb.WriteElementOpen("form", "method", "post", "action", revokePath)
				hb.WriteTextElement("button", revokeAccess, "type", "submit", "name", "client_id", "value", app.clientID, "class", "confirm", "data-confirmmessage", confirmRevoke)
				hb.WriteElementsClose("form", "li")
			}
			hb.WriteElementClose("ul")
			hb.WriteElement("script", "src", a.assetFileName("js/formconfirm.js"), "integrity", a.assetFileHash("js/formconfirm.js"), "defer", "")
		}
		hb.WriteElementOpen("p")
		hb.WriteTextElement("a", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "backtosettings"), "href", rd.Blog.getRelativePath(settingsPath))
		hb.WriteElementsClose("p", "main")
	})
}

type activityPubFollowersRenderData struct {
	apUser    string
	followers []*apFollower
}

func (a *goBlog) renderActivityPubFollowers(hb *htmlbuilder.HTMLBuilder, rd *renderData) {
	aprd, ok := rd.Data.(*activityPubFollowersRenderData)
	if !ok {
		return
	}
	a.renderBase(
		hb, rd,
		func(hb *htmlbuilder.HTMLBuilder) {
			rd.renderTitleTag(hb, a.ts.GetTemplateStringVariant(rd.Blog.Lang, "apfollowers"))
		},
		func(hb *htmlbuilder.HTMLBuilder) {
			hb.WriteElementOpen("main")

			// Title
			hb.WriteTextElement("h1", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "apfollowers")+": "+aprd.apUser)

			// List followers
			hb.WriteElementOpen("ul")
			for _, follower := range aprd.followers {
				hb.WriteElementOpen("li")
				hb.WriteTextElement("a", follower.username, "href", follower.follower, "target", "_blank")
				hb.WriteElementClose("li")
			}
			hb.WriteElementClose("ul")

			hb.WriteElementClose("main")
		},
	)
}

func (a *goBlog) renderActivityPubRemoteFollow(hb *htmlbuilder.HTMLBuilder, rd *renderData) {
	a.renderBase(
		hb, rd,
		func(hb *htmlbuilder.HTMLBuilder) {
			rd.renderTitleTag(hb, a.ts.GetTemplateStringVariant(rd.Blog.Lang, "followusingactivitypub"))
		},
		func(hb *htmlbuilder.HTMLBuilder) {
			hb.WriteElementOpen("main")

			// Title
			hb.WriteTextElement("h1", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "followusingactivitypub"))

			// Form
			hb.WriteElementOpen("form", "class", "fw p", "method", "post")
			hb.WriteElementOpen("input", "type", "text", "name", "user", "placeholder", "user@example.org")
			hb.WriteElementOpen("input", "type", "submit", "value", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "follow"))
			hb.WriteElementClose("form")

			hb.WriteElementClose("main")
		},
	)
}

func (a *goBlog) renderCommentEditor(h *htmlbuilder.HTMLBuilder, rd *renderData) {
	c, ok := rd.Data.(*comment)
	if !ok {
		return
	}
	title := a.ts.GetTemplateStringVariant(rd.Blog.Lang, "editcommenttitle")
	a.renderBase(
		h, rd,
		func(hb *htmlbuilder.HTMLBuilder) {
			rd.renderTitleTag(hb, title)
		},
		func(hb *htmlbuilder.HTMLBuilder) {
			hb.WriteElementOpen("main")
			// Title
			hb.WriteTextElement("h1", title)
			// Form
			hb.WriteElementOpen("form", "class", "fw p", "method", "post")
			hb.WriteElementOpen("input", "type", "hidden", "name", "id", "value", c.ID)
			hb.WriteElementOpen("input", "type", "text", "disabled", "", "value", c.Target)
			if c.Original != "" {
				hb.WriteElementOpen("input", "type", "text", "disabled", "", "value", c.Original)
			}
			hb.WriteElementOpen("input", "type", "text", "name", "name", "placeholder", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "nameopt"), "value", c.Name)
			hb.WriteElementOpen("input", "type", "url", "name", "website", "placeholder", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "websiteopt"), "value", c.Website)
			hb.WriteTextElement("textarea", c.Comment, "name", "comment", "required", "", "placeholder", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "comment"))
			hb.WriteElementOpen("input", "type", "submit", "value", a.ts.GetTemplateStringVariant(rd.Blog.Lang, "update"))
			hb.WriteElementClose("form")
			hb.WriteElementClose("main")
		},
	)
}
