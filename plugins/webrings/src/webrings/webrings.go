// Package webrings provides a webrings plugin for GoBlog.
package webrings

import (
	"fmt"

	"github.com/PuerkitoBio/goquery"
	"go.goblog.app/app/pkgs/bufferpool"
	"go.goblog.app/app/pkgs/htmlbuilder"
	"go.goblog.app/app/pkgs/plugintypes"
)

// GetPlugin returns the webrings plugin instance.
func GetPlugin() (plugintypes.SetConfig, plugintypes.UIFooter, plugintypes.UIFilter) {
	p := &plugin{}
	return p, p, p
}

type plugin struct {
	config map[string]any
}

func (p *plugin) SetConfig(config map[string]any) {
	p.config = config
}

func (p *plugin) ShouldRender(rc plugintypes.RenderContext) bool {
	blog := rc.GetBlog()
	if blog == "" {
		return false
	}
	blogWebrings, ok := p.config[blog].([]any)
	if !ok {
		return false
	}
	for _, webringAny := range blogWebrings {
		webring, ok := webringAny.(map[string]any)
		if !ok {
			continue
		}
		_, titleOk := unwrapToString(webring["title"])
		_, linkOk := unwrapToString(webring["link"])
		_, prevOk := unwrapToString(webring["prev"])
		_, nextOk := unwrapToString(webring["next"])
		if titleOk && (linkOk || prevOk || nextOk) {
			return true
		}
	}
	return false
}

func (p *plugin) RenderFooter(rc plugintypes.RenderContext, doc *goquery.Document) {
	blog := rc.GetBlog()
	if blog == "" {
		fmt.Println("webrings plugin: blog is empty!")
		return
	}
	if blogWebringsAny, ok := p.config[blog]; ok {
		if blogWebrings, ok := blogWebringsAny.([]any); ok {
			buf := bufferpool.Get()
			defer bufferpool.Put(buf)
			hb := htmlbuilder.NewHTMLBuilder(buf)
			for _, webringAny := range blogWebrings {
				if webring, ok := webringAny.(map[string]any); ok {
					title, titleOk := unwrapToString(webring["title"])
					link, linkOk := unwrapToString(webring["link"])
					prev, prevOk := unwrapToString(webring["prev"])
					next, nextOk := unwrapToString(webring["next"])
					if titleOk && (linkOk || prevOk || nextOk) {
						buf.Reset()
						hb.WriteElementOpen("nav", "aria-label", title)
						hb.WriteElementOpen("p")
						if prevOk {
							hb.WriteElementOpen("a", "href", prev, "rel", "prev", "aria-label", "Previous in "+title)
							hb.WriteTextElement("span", "←", "aria-hidden", "true")
							hb.WriteElementClose("a")
							hb.WriteEscaped(" ")
						}
						if linkOk {
							hb.WriteTextElement("a", title, "href", link)
						} else {
							hb.WriteEscaped(title)
						}
						if nextOk {
							hb.WriteEscaped(" ")
							hb.WriteElementOpen("a", "href", next, "rel", "next", "aria-label", "Next in "+title)
							hb.WriteTextElement("span", "→", "aria-hidden", "true")
							hb.WriteElementClose("a")
						}
						hb.WriteElementClose("p")
						hb.WriteElementClose("nav")
						doc.Find("footer").AppendHtml(buf.String())
					}
				}
			}
		}
	}
}

func unwrapToString(o any) (string, bool) {
	if o == nil {
		return "", false
	}
	s, ok := o.(string)
	return s, ok && s != ""
}
