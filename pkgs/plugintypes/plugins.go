package plugintypes

import (
	"io"
	"net/http"

	"github.com/PuerkitoBio/goquery"
)

// SetApp is used to allow GoBlog set its app instance to be accessible by the plugin.
type SetApp interface {
	SetApp(app App)
}

// SetConfig is used in all plugin types to allow GoBlog set the plugin configuration.
type SetConfig interface {
	SetConfig(config map[string]any)
}

// AssetInitializer plugins compile assets after GoBlog's template assets are
// initialized, so their hashes are available for the initial CSP.
type AssetInitializer interface {
	InitAssets()
}

// Exec plugins are executed after all plugins where initialized.
type Exec interface {
	// Exec gets called from a Goroutine, so it runs asynchronously.
	Exec()
}

// Middleware plugins can intercept and modify HTTP requests or responses.
type Middleware interface {
	Handler(next http.Handler) http.Handler
	// Return a priority, the higher prio middlewares get called first.
	Prio() int
}

// UI plugins get called when rendering HTML.
type UI interface {
	// rendered is a reader with all the rendered HTML, modify it and write it to modified. This is then returned to the client.
	// The renderContext provides information such as the path of the request or the blog name.
	Render(renderContext RenderContext, rendered io.Reader, modified io.Writer)
}

// UI2 plugins get called when rendering HTML.
type UI2 interface {
	// The renderContext provides information such as the path of the request or the blog name.
	// The document can be used to add or modify HTML.
	RenderWithDocument(renderContext RenderContext, doc *goquery.Document)
}

// UIHead plugins get called when rendering the HTML head and can write
// additional elements directly without parsing the full document.
type UIHead interface {
	// The renderContext provides information such as the path of the request or the blog name.
	// RenderHead writes HTML into the document head.
	RenderHead(renderContext RenderContext, out io.Writer)
}

// UISummary plugins get called when rendering the summary on indexes for a post.
type UISummary interface {
	// The renderContext provides information such as the path of the request or the blog name.
	// The post contains information about the post for which to render the summary.
	// The document can be used to add or modify the default HTML.
	RenderSummaryForPost(renderContext RenderContext, post Post, doc *goquery.Document)
}

// UIPost plugins get called when rendering the h-entry for a post. But only on the HTML frontend, not ActivityPub or feeds.
type UIPost interface {
	// The renderContext provides information such as the path of the request or the blog name.
	// The post contains information about the post for which to render the summary.
	// The document can be used to add or modify the default HTML. But it only contains the HTML for the post, not for the whole page.
	RenderPost(renderContext RenderContext, post Post, doc *goquery.Document)
}

// UIPostContent plugins get called when the content for a post is generated.
// This is triggered from all places where the post content is displayed, so on the HTML view as well as feeds, ActivityPub etc.
type UIPostContent interface {
	// The post contains information about the post for which to render the summary.
	// The document can be used to add or modify the default HTML. But it only contains the HTML for the post content, not for the whole page.
	RenderPostContent(post Post, doc *goquery.Document)
}

// UIFooter plugins get called when rendering the footer on each HTML page.
type UIFooter interface {
	// The renderContext provides information such as the path of the request or the blog name.
	// The document can be used to add or modify the default HTML.
	RenderFooter(renderContext RenderContext, doc *goquery.Document)
}

// UIFilter lets UI plugins restrict which render contexts they run for.
// It is optional and can be implemented in addition to UI, UI2, UIHead, UISummary, UIPost or UIFooter.
type UIFilter interface {
	// ShouldRender is called with the current render context before the plugin's UI hooks run.
	// Returning false skips the plugin for this render.
	ShouldRender(renderContext RenderContext) bool
}

// PostCreatedHook plugins get called after a post is created.
type PostCreatedHook interface {
	// Handle the post.
	PostCreated(post Post)
}

// PostUpdatedHook plugins get called after a post is updated.
type PostUpdatedHook interface {
	// Handle the post.
	PostUpdated(post Post)
}

// PostDeletedHook plugins get called after a post is deleted.
type PostDeletedHook interface {
	// Handle the post.
	PostDeleted(post Post)
}

// BlockedBots plugins provide a list of bot user-agent names that should be blocked via robots.txt.
type BlockedBots interface {
	// Return a list of bot user-agent names to block.
	BlockedBots() []string
}

// UIImgAttributes plugins get called when rendering an <img> element.
// The plugin can modify the alt and title attributes based on the original image URL and post path.
type UIImgAttributes interface {
	// ImgAttributes is called with the original image URL, current alt/title attributes,
	// and the post path (empty if not available, e.g. during markdown rendering).
	// Returns the potentially modified alt and title.
	ImgAttributes(originalURL, postPath, alt, title string) (string, string)
}
