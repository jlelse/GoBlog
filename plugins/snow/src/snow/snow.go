// Package snow provides a snow effect plugin for GoBlog.
package snow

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

// GetPlugin returns the snow plugin instance.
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
	if err := p.app.CompileAsset("snow.css", strings.NewReader(snowCSS)); err != nil {
		fmt.Println("Failed compile snow css: ", err.Error())
		return
	}
	if err := p.app.CompileAsset("snow.js", strings.NewReader(snowJs)); err != nil {
		fmt.Println("Failed compile snow js: ", err.Error())
	}
}

func (p *plugin) RenderWithDocument(_ plugintypes.RenderContext, doc *goquery.Document) {
	if p.app == nil || p.app.AssetHash("snow.css") == "" || p.app.AssetHash("snow.js") == "" {
		return
	}

	bufCSS, bufJs := bufferpool.Get(), bufferpool.Get()
	defer bufferpool.Put(bufCSS, bufJs)
	hbCSS, hbJs := htmlbuilder.NewHTMLBuilder(bufCSS), htmlbuilder.NewHTMLBuilder(bufJs)

	hbCSS.WriteElementOpen("link", "rel", "stylesheet", "href", p.app.AssetPath("snow.css"))
	doc.Find("head").AppendHtml(bufCSS.String())

	hbJs.WriteElementOpen("script", "src", p.app.AssetPath("snow.js"), "integrity", p.app.AssetHash("snow.js"), "defer", "")
	hbJs.WriteElementClose("script")
	doc.Find("main").AppendHtml(bufJs.String())
}

// Copy as strings, because plugin sources are loaded at runtime without a build step

const snowCSS = `
.snowflake {
    position: fixed;
    top: -10vh;
    pointer-events: none;
    animation-name: fall;
    animation-timing-function: linear;
    animation-iteration-count: 1;
}

@keyframes fall {
    0% {
        transform: translateY(-10vh) translateX(0);
        opacity: 1;
    }

    100% {
        transform: translateY(110vh) translateX(0);
        opacity: 0;
    }
}
`

const snowJs = `
(function () {
    function createSnowflake() {
        const snowflake = document.createElement('div');
        snowflake.classList.add('snowflake');

        const size = Math.random() * 1.5 + 0.5;
        const left = Math.random() * 98 + 1;
        const duration = Math.random() * 10 + 5;

        snowflake.style.left = left + 'vw';
        snowflake.style.fontSize = size + 'em';
        snowflake.style.animationDuration = duration + 's';

        snowflake.innerText = '❄';
        document.body.appendChild(snowflake);
        snowflake.addEventListener('animationend', () => {
            snowflake.remove();
        });
    }

    function calculateInterval(width, baseInterval = 200, referenceWidth = 1000) {
        return (baseInterval * referenceWidth) / width;
    }

    let snowflakeInterval = setInterval(createSnowflake, calculateInterval(window.innerWidth));
    window.addEventListener('resize', () => {
        clearInterval(snowflakeInterval);
        snowflakeInterval = setInterval(createSnowflake, calculateInterval(window.innerWidth));
    });
})()
`
