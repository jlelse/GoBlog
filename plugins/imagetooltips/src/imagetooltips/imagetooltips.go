// Package imagetooltips provides an image tooltips plugin for GoBlog.
package imagetooltips

import (
	"fmt"
	"io"
	"strings"

	"go.goblog.app/app/pkgs/htmlbuilder"
	"go.goblog.app/app/pkgs/plugintypes"
)

type plugin struct {
	app plugintypes.App
}

// GetPlugin returns the imagetooltips plugin instance.
func GetPlugin() (plugintypes.SetApp, plugintypes.AssetInitializer, plugintypes.UIHead) {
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

func (p *plugin) RenderHead(_ plugintypes.RenderContext, out io.Writer) {
	if p.app == nil || p.app.AssetHash("imagetooltips.js") == "" {
		return
	}

	hb := htmlbuilder.NewHTMLBuilder(out)
	hb.WriteElementOpen("script", "src", p.app.AssetPath("imagetooltips.js"), "integrity", p.app.AssetHash("imagetooltips.js"), "defer", "")
	hb.WriteElementClose("script")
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
