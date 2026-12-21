package main

import (
	"bytes"
	"io"
	"sync"

	"github.com/PuerkitoBio/goquery"
	"go.goblog.app/app/pkgs/bufferpool"
	"go.goblog.app/app/pkgs/htmlbuilder"
	"go.goblog.app/app/pkgs/plugintypes"
)

const (
	selectorBodyInner = "body"
)

func (a *goBlog) callUIFilter(pluginType string, index int, filter plugintypes.UIFilter, rc plugintypes.RenderContext) (should, ok bool) {
	defer func() {
		if r := recover(); r != nil {
			a.logPluginPanic(pluginType, index, r)
			should, ok = false, false
		}
	}()
	return filter.ShouldRender(rc), true
}

func (a *goBlog) filterUIPlugins(pluginType string, plugins []any, rc plugintypes.RenderContext) []any {
	if len(plugins) == 0 {
		return plugins
	}
	var filtered []any
	firstFiltered := -1
	for i, plugin := range plugins {
		enabled := true
		if filter, ok := plugin.(plugintypes.UIFilter); ok {
			should, filterOK := a.callUIFilter(pluginType, i, filter, rc)
			enabled = filterOK && should
		}
		if !enabled {
			if firstFiltered < 0 {
				firstFiltered = i
			}
			continue
		}
		if filtered != nil {
			filtered = append(filtered, plugin)
		} else if firstFiltered >= 0 {
			filtered = make([]any, 0, len(plugins))
			filtered = append(filtered, plugins[:firstFiltered]...)
			filtered = append(filtered, plugin)
		}
	}
	if firstFiltered < 0 {
		return plugins
	}
	if filtered == nil {
		if firstFiltered == 0 {
			return nil
		}
		return plugins[:firstFiltered]
	}
	return filtered
}

func (a *goBlog) wrapForPlugins(
	originalWriter io.Writer,
	pluginType string,
	plugins []any,
	pluginRender func(plugin any, doc *goquery.Document),
	selector string,
) (wrappedHb *htmlbuilder.HTMLBuilder, finish func()) {
	if len(plugins) == 0 {
		// No plugins, nothing to wrap
		if hb, ok := (originalWriter).(*htmlbuilder.HTMLBuilder); ok {
			return hb, func() {}
		}
		return htmlbuilder.NewHTMLBuilder(originalWriter), func() {}
	}
	buf := bufferpool.Get()
	var once sync.Once
	finish = func() {
		once.Do(func() {
			a.renderPluginDocument(originalWriter, pluginType, plugins, pluginRender, selector, buf)
			bufferpool.Put(buf)
		})
	}
	return htmlbuilder.NewHTMLBuilder(buf), finish
}

// renderPluginDocument parses the buffered HTML, lets the plugins modify the
// document, and writes the selected part back to the original writer. Parsing
// a buffer instead of streaming through a pipe avoids a goroutine and a pipe
// per plugin type and fragment.
func (a *goBlog) renderPluginDocument(
	originalWriter io.Writer,
	pluginType string,
	plugins []any,
	pluginRender func(plugin any, doc *goquery.Document),
	selector string,
	buf *bytes.Buffer,
) {
	raw := buf.Bytes()
	wrote := false
	defer func() {
		if r := recover(); r != nil {
			a.error("Plugin HTML rendering panicked", "type", pluginType, "err", r)
			if !wrote {
				_, _ = originalWriter.Write(raw)
			}
		}
	}()
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(raw))
	if err != nil {
		_, _ = originalWriter.Write(raw)
		return
	}
	for i, plugin := range plugins {
		a.callPlugin(pluginType, i, func() {
			pluginRender(plugin, doc)
		})
	}
	finalSelection := doc.Selection
	if selector != "" {
		finalSelection = finalSelection.Find(selector).Children()
	}
	wrote = true
	finalSelection.Each(func(_ int, s *goquery.Selection) {
		_ = goquery.Render(originalWriter, s)
	})
}
