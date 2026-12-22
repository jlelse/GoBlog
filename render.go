package main

import (
	"bytes"
	"io"
	"net/http"

	"github.com/PuerkitoBio/goquery"
	"go.goblog.app/app/pkgs/bufferpool"
	"go.goblog.app/app/pkgs/contenttype"
	"go.goblog.app/app/pkgs/htmlbuilder"
	"go.goblog.app/app/pkgs/minify"
	"go.goblog.app/app/pkgs/plugintypes"
)

type renderData struct {
	BlogString                 string
	Canonical                  string
	Description                string
	TorAddress                 string
	Blog                       *configBlog
	User                       *configUser
	Data                       any
	WebmentionReceivingEnabled bool
	TorUsed                    bool
	EasterEgg                  bool
	IsHome                     bool
	// For plugins
	prc *pluginRenderContext
	// Not directly accessible
	renderedBlogTitle string
	descriptionIsText bool
	app               *goBlog
	req               *http.Request
}

func (d *renderData) LoggedIn() bool {
	if d.prc != nil {
		return d.prc.loggedIn
	}
	return d.app != nil && d.app.isLoggedIn(d.req)
}

func (a *goBlog) render(w http.ResponseWriter, r *http.Request, f func(*htmlbuilder.HTMLBuilder, *renderData), data *renderData) {
	a.renderWithStatusCode(w, r, http.StatusOK, f, data)
}

func (a *goBlog) renderWithStatusCode(w http.ResponseWriter, r *http.Request, statusCode int, f func(*htmlbuilder.HTMLBuilder, *renderData), data *renderData) {
	// Check render data
	a.checkRenderData(r, data)
	// Set content type
	w.Header().Set(contentType, contenttype.HTMLUTF8)
	// Write status code
	w.WriteHeader(statusCode)
	// Render into a buffer so UI2 plugins and minification run synchronously
	// without pipes or goroutines.
	rendered := bufferpool.Get()
	defer func() {
		bufferpool.Put(rendered)
	}()
	func() {
		defer func() {
			if r := recover(); r != nil {
				a.error("HTML rendering panicked", "err", r)
			}
		}()
		hb, finish := a.wrapForPlugins(
			rendered,
			pluginUI2Type,
			a.filterUIPlugins(pluginUI2Type, a.getPlugins(pluginUI2Type), data.prc),
			func(plugin any, doc *goquery.Document) {
				plugin.(plugintypes.UI2).RenderWithDocument(data.prc, doc)
			},
			"",
		)
		defer finish()
		f(hb, data)
	}()
	// Run io based UI plugins
	if uiPlugins := a.filterUIPlugins(pluginUIType, a.getPlugins(pluginUIType), data.prc); len(uiPlugins) > 0 {
		pluginRendered := bufferpool.Get()
		a.chainUIPlugins(uiPlugins, data.prc, bytes.NewReader(rendered.Bytes()), pluginRendered)
		bufferpool.Put(rendered)
		rendered = pluginRendered
	}
	// Return minified HTML
	m := a.pageMinifier
	if m == nil {
		m = minify.Get()
	}
	_ = m.Minify(contenttype.HTML, w, rendered)
}

// chainUIPlugins runs the UI plugins sequentially over buffers. Each plugin
// consumes the previous plugin's output, so no pipe or goroutine is needed per
// plugin.
func (a *goBlog) chainUIPlugins(plugins []any, rc *pluginRenderContext, rendered io.Reader, modified io.Writer) {
	if len(plugins) == 0 {
		_, _ = io.Copy(modified, rendered)
		return
	}
	current := rendered
	var previous *bytes.Buffer
	for i, plugin := range plugins {
		if i == len(plugins)-1 {
			a.renderUIPlugin(plugin, i, rc, current, modified)
			break
		}
		next := bufferpool.Get()
		a.renderUIPlugin(plugin, i, rc, current, next)
		if previous != nil {
			bufferpool.Put(previous)
		}
		current = bytes.NewReader(next.Bytes())
		previous = next
	}
	if previous != nil {
		bufferpool.Put(previous)
	}
}

func (a *goBlog) renderUIPlugin(plugin any, index int, rc *pluginRenderContext, input io.Reader, output io.Writer) {
	defer func() {
		if r := recover(); r != nil {
			a.logPluginPanic(pluginUIType, index, r)
			_, _ = io.Copy(output, input)
		}
	}()
	plugin.(plugintypes.UI).Render(rc, input, output)
}

func (a *goBlog) checkRenderData(r *http.Request, data *renderData) {
	if data.app == nil {
		data.app = a
	}
	if data.req == nil {
		data.req = r
	}
	// User
	if data.User == nil {
		data.User = a.cfg.User
	}
	// Blog
	if data.Blog == nil && data.BlogString == "" {
		data.BlogString, data.Blog = a.getBlog(r)
	} else if data.Blog == nil {
		data.Blog = a.cfg.Blogs[data.BlogString]
	} else if data.BlogString == "" {
		for name, blog := range a.cfg.Blogs {
			if blog == data.Blog {
				data.BlogString = name
				break
			}
		}
	}
	// Tor
	if a.cfg.Server.Tor && a.torAddress != "" {
		data.TorAddress = a.torAddress + r.RequestURI
	}
	if torUsed, ok := r.Context().Value(torUsedKey).(bool); ok && torUsed {
		data.TorUsed = true
	}
	// Check if able to receive webmentions
	data.WebmentionReceivingEnabled = a.cfg.Webmention == nil || !a.cfg.Webmention.DisableReceiving
	// Easter egg
	if ee := a.cfg.EasterEgg; ee != nil && ee.Enabled {
		data.EasterEgg = true
	}
	// Plugins
	if data.prc == nil {
		data.prc = &pluginRenderContext{
			blog:     data.BlogString,
			path:     r.URL.Path,
			url:      a.getFullAddress(r.URL.Path),
			loggedIn: a.isLoggedIn(r),
		}
	}
	_, data.prc.editorPage = data.Data.(*editorRenderData)
	if p, ok := data.Data.(*post); ok {
		data.prc.post = p
	} else {
		data.prc.post = nil
	}
	// Data
	if data.Data == nil {
		data.Data = map[string]any{}
	}
}

// Plugins

type pluginRenderContext struct {
	blog       string
	path       string
	url        string
	loggedIn   bool
	editorPage bool
	post       *post
}

func (d *pluginRenderContext) GetBlog() string {
	return d.blog
}

func (d *pluginRenderContext) GetPath() string {
	return d.path
}

func (d *pluginRenderContext) GetURL() string {
	return d.url
}

func (d *pluginRenderContext) GetPost() plugintypes.Post {
	if d.post == nil {
		return nil
	}
	return d.post
}

func (d *pluginRenderContext) IsLoggedIn() bool {
	return d.loggedIn
}

func (d *pluginRenderContext) IsEditorPage() bool {
	return d.editorPage
}
