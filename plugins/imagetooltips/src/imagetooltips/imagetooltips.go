// Package imagetooltips provides an image tooltips plugin for GoBlog.
package imagetooltips

import (
	"fmt"
	"strings"

	"github.com/PuerkitoBio/goquery"
	"go.goblog.app/app/pkgs/bufferpool"
	"go.goblog.app/app/pkgs/htmlbuilder"
	"go.goblog.app/app/pkgs/plugintypes"
)

type plugin struct {
	app plugintypes.App
}

// GetPlugin returns the imagetooltips plugin instance.
func GetPlugin() (plugintypes.SetApp, plugintypes.AssetInitializer, plugintypes.UI2) {
	p := &plugin{}
	return p, p, p
}

func (p *plugin) SetApp(app plugintypes.App) {
	p.app = app
}

// InitAssets compiles the plugin assets after the template assets are initialized.
func (p *plugin) InitAssets() {
	if p.app == nil {
		return
	}
	if err := p.app.CompileAsset("imagetooltips.js", strings.NewReader(imagetooltipsJs)); err != nil {
		fmt.Println("Failed to compile js: ", err.Error())
	}
}

func (p *plugin) RenderWithDocument(_ plugintypes.RenderContext, doc *goquery.Document) {
	if p.app == nil || p.app.AssetHash("imagetooltips.js") == "" {
		return
	}

	bufJs := bufferpool.Get()
	defer bufferpool.Put(bufJs)
	hbJs := htmlbuilder.NewHTMLBuilder(bufJs)

	hbJs.WriteElementOpen("script", "src", p.app.AssetPath("imagetooltips.js"), "integrity", p.app.AssetHash("imagetooltips.js"), "defer", "")
	hbJs.WriteElementClose("script")
	doc.Find("main").AppendHtml(bufJs.String())
}

// Copy as strings, because plugin sources are loaded at runtime without a build step

const imagetooltipsJs = `
(function () {
    document.querySelectorAll('.h-entry img[title]').forEach((image) => {
        const picture = image.closest('picture');
        const link = image.closest('a');
        if (link) {
            link.replaceWith(picture || image);
        }
        (picture || image).addEventListener('click', (e) => {
            e.preventDefault();
            alert(image.getAttribute('title'));
        });
    });
})();
`
