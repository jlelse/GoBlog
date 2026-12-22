// Package customcss provides a custom CSS plugin for GoBlog.
package customcss

import (
	"fmt"
	"os"

	"github.com/PuerkitoBio/goquery"
	"go.goblog.app/app/pkgs/bufferpool"
	"go.goblog.app/app/pkgs/htmlbuilder"
	"go.goblog.app/app/pkgs/plugintypes"
)

type plugin struct {
	app plugintypes.App

	customCSS string
}

// GetPlugin returns the customcss plugin instance.
func GetPlugin() (plugintypes.SetConfig, plugintypes.SetApp, plugintypes.AssetInitializer, plugintypes.UI2) {
	p := &plugin{}
	return p, p, p, p
}

func (p *plugin) SetConfig(config map[string]any) {
	if filePath, ok := config["file"]; ok {
		if filePathString, ok := filePath.(string); ok {
			p.customCSS = filePathString
		}
	}
}

func (p *plugin) SetApp(app plugintypes.App) {
	p.app = app
}

// InitAssets compiles the configured CSS after the template assets are initialized.
func (p *plugin) InitAssets() {
	if p.app == nil || p.customCSS == "" {
		return
	}
	f, err := os.Open(p.customCSS)
	if err != nil {
		fmt.Println("Failed to open custom css file: ", err.Error())
		return
	}
	defer f.Close()

	if err = p.app.CompileAsset("plugincustomcss.css", f); err != nil {
		fmt.Println("Failed compile custom css: ", err.Error())
		return
	}
	fmt.Println("Custom CSS compiled")
}

func (p *plugin) RenderWithDocument(_ plugintypes.RenderContext, doc *goquery.Document) {
	if p.app == nil || p.customCSS == "" || p.app.AssetHash("plugincustomcss.css") == "" {
		return
	}

	buf := bufferpool.Get()
	defer bufferpool.Put(buf)
	hb := htmlbuilder.NewHTMLBuilder(buf)

	hb.WriteElementOpen("link", "rel", "stylesheet", "href", p.app.AssetPath("plugincustomcss.css"))

	doc.Find("head").AppendHtml(buf.String())
}
