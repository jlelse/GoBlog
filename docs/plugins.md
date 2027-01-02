# Plugins

GoBlog has a plugin system that allows extending functionality without modifying the source code. Plugins are written in Go and loaded at runtime using [iXGo](https://github.com/goplus/ixgo), an SSA-based Go interpreter. Adding a plugin only requires dropping its Go source files into place and enabling it in the config. There is no need to rebuild GoBlog and no Go toolchain is required at runtime, which keeps the container image small.

## Plugin Configuration

Plugins are configured in the `plugins` section of your config file:

```yaml
plugins:
  - path: embedded:pluginname  # Use embedded plugin
    import: pluginname         # Go package name
    config:                    # Plugin-specific config
      key: value

  - path: /path/to/plugin  # Use filesystem plugin
    import: example.com/myplugin
    config:
      key: value
```

**Plugin paths:**
- `embedded:pluginname` - Load from GoBlog's embedded plugins
- `/path/to/plugin` - GOPATH-style source root; the package is loaded from `/path/to/plugin/src/<import>` (must be Go source code, not compiled)
  - When using Docker, mount the plugin directory to the container

## Built-in Plugins

### Custom CSS

**Path:** `embedded:customcss` | **Import:** `customcss`

Add custom CSS to every HTML page. The CSS file is minified and linked in the HTML head without requiring full-document DOM processing.

```yaml
plugins:
  - path: embedded:customcss
    import: customcss
    config:
      file: ./custom.css  # Path to your CSS file
```

### Syndication Links

**Path:** `embedded:syndication` | **Import:** `syndication`

Adds hidden `u-syndication` data elements to post pages when the configured post parameter is available. Useful for POSSE (Publish on Own Site, Syndicate Elsewhere).

```yaml
plugins:
  - path: embedded:syndication
    import: syndication
    config:
      parameter: syndication  # Post parameter name (default: "syndication")
```

**Usage:** Add `syndication: https://twitter.com/user/status/123` to your post's front matter.

### SocialSpec

**Path:** `embedded:socialspec` | **Import:** `socialspec`

Implements the [SocialSpec](https://socialspec.org/) APIs, making your profile and followed feeds discoverable by feed readers and social apps:

- `/.well-known/following.opml` ([FollowSpec](https://followspec.org/)): redirects to the selected blog's blogroll OPML export
- `/.well-known/about.md` ([AboutSpec](https://aboutspec.org/)): a Markdown profile with an optional summary
- `/.well-known/contact.vcf` ([ContactSpec](https://contactspec.org/)): contact information as a vCard 4.0
- `/feed.xml` and `/feed.json`: permanent redirects to the configured blog's RSS and JSON feeds, as recommended by SocialSpec

All endpoints allow cross-origin requests and are served through GoBlog's CORS and cache middleware, so they support `ETag`/`If-None-Match` and are cleared when GoBlog's cache is purged. Endpoints are only served when their data is available.

The following list uses GoBlog's [blogroll](features.md#blogroll) feature, so enable `blogroll` for the selected blog and configure its `opml` source. The blogroll OPML export allows cross-origin requests.

```yaml
plugins:
  - path: embedded:socialspec
    import: socialspec
    config:
      blog: default                      # Optional, blog whose blogroll is used, defaults to the default blog
      title: Jane Doe                    # Optional, used for defaults below
      summary: Eager explorer            # Optional, added as front matter to about.md
      aboutpage: /about                  # Optional, page whose Markdown is served as about.md
      contact:                           # Optional, contact.vcf is served when this is set
        name: Jane Doe                   # Optional, defaults to "title"
        email: jane@example.com          # Optional, string or list
        url: https://example.com         # Optional, string or list
        phone: "+1 555 0100"             # Optional, string or list
        org: Example Inc.                # Optional
        title: Writer                    # Optional
        note: The best way to reach me   # Optional
```

`email`, `url`, and `phone` accept either a single value or a list. The first email is marked as preferred.

Set `aboutpage` to reuse the Markdown of an existing page instead of maintaining a second copy. Relative inline links and images are made absolute, and media URLs are replaced with their optimized variants when media optimization is enabled. If `summary` is not configured, the page's `summary` parameter is used.

### Webrings

**Path:** `embedded:webrings` | **Import:** `webrings`

Adds webring links to the bottom of the blog footer.

```yaml
plugins:
  - path: embedded:webrings
    import: webrings
    config:
      default:  # Blog name
        - title: Webring Name  # Required
          link: https://webring.example.com/  # Optional
          prev: https://prev.example.com/     # Optional
          next: https://next.example.com/     # Optional
```

At least one of `link`, `prev`, or `next` is required.

### AI Summary (TL;DR)

**Path:** `embedded:aitldr` | **Import:** `aitldr`

Uses the OpenAI API to generate a short one-sentence summary for blog posts (after creating or updating).

```yaml
plugins:
  - path: embedded:aitldr
    import: aitldr
    config:
      apikey: YOUR_OPENAI_API_KEY  # Required
      model: gpt-4o                # Optional, default is gpt-4o
      endpoint: https://api.scaleway.ai/.../chat/completions  # Optional
      default:  # Blog name
        title: "AI Summary:"  # Optional, custom title
```

**Disable per post:** Add `noaitldr: "true"` to front matter.

### AI Image Captions

**Path:** `embedded:aiimage` | **Import:** `aiimage`

Uses the OpenAI API to generate short image captions for images in blog posts. Adds a button to the post for (re-)generating captions.

```yaml
plugins:
  - path: embedded:aiimage
    import: aiimage
    config:
      apikey: YOUR_OPENAI_API_KEY  # Required
      model: gpt-4o                # Optional, default is gpt-4o
      endpoint: https://api.scaleway.ai/.../chat/completions  # Optional
      default:  # Blog name
        title: "Caption:"  # Optional, custom prefix
```

**Disable per post:** Add `noaiimage: "true"` to front matter.

### Snow Animation

**Path:** `embedded:snow` | **Import:** `snow`

Adds a snow animation to pages using CSS and JavaScript.

```yaml
plugins:
  - path: embedded:snow
    import: snow
```

No configuration options.

### AI Bot Block

**Path:** `embedded:aibotblock` | **Import:** `aibotblock`

Enhances `/robots.txt` with AI bot user-agents and blocks requests from them. User-agents are sourced from [ai-robots-txt](https://github.com/ai-robots-txt/ai.robots.txt).

```yaml
plugins:
  - path: embedded:aibotblock
    import: aibotblock
```

No configuration options.

### Image Tooltips

**Path:** `embedded:imagetooltips` | **Import:** `imagetooltips`

Shows image titles in an alert when clicking on images. Improves mobile UX where hovering isn't possible.

```yaml
plugins:
  - path: embedded:imagetooltips
    import: imagetooltips
```

No configuration options.

### LanguageTool

**Path:** `embedded:languagetool` | **Import:** `languagetool`

Adds LanguageTool grammar and style suggestions to the editor. The backend excludes front matter from checks. Checking and replacement suggestions both use the server-side editor plugin API; the browser does not call a separate LanguageTool endpoint.

```yaml
plugins:
  - path: embedded:languagetool
    import: languagetool
    config:
      language: en-US  # Optional, default is auto
      level: picky     # Optional, LanguageTool rule level
      endpoint: https://api.languagetoolplus.com/v2/check  # Optional, defaults to LanguageTool Plus/Premium
      username: YOUR_LANGUAGETOOL_USERNAME  # Optional
      apikey: YOUR_LANGUAGETOOL_API_KEY     # Optional
```

The default endpoint is intended for LanguageTool Plus/Premium. For the free public API, set `endpoint` to `https://api.languagetool.org/v2/check`.

The editor's text is sent to the configured LanguageTool endpoint for checking, so use an endpoint appropriate for your content's privacy requirements.

### Telegram Bot

**Path:** `embedded:telegrambot` | **Import:** `telegrambot`

Post to your blog via a Telegram bot. Send the bot your post content and it will publish it and respond with the link. You can use front matter syntax in your message. Also supports file uploads.

```yaml
plugins:
  - path: embedded:telegrambot
    import: telegrambot
    config:
      token: YOUR_TELEGRAM_BOT_TOKEN    # Required
      allowed: YOUR_TELEGRAM_USERNAME   # Required (username or numeric user ID)
```

The bot responds to `/start` and `/help` commands. The `allowed` field accepts both Telegram usernames and numeric user IDs.

### MCP Server

**Path:** `embedded:mcp` | **Import:** `mcp`

Exposes your blog as an [MCP (Model Context Protocol)](https://modelcontextprotocol.io) server, allowing AI assistants and LLM applications to query your blog posts. Implements the MCP 2025-11-25 specification with Streamable HTTP transport. Read-only access: no editing or creating posts.

**Available tools:**
- `list_blogs`: List configured blogs with metadata
- `list_posts`: List posts with optional filtering by blog, section, status, visibility, with pagination
- `get_post`: Get a single post by path with full content and parameters
- `search_posts`: Full-text search across all posts
- `count_posts`: Count posts matching filters
- `list_sections`: List all blog sections with title and description
- `list_tags`: List all tags (taxonomy values) for a blog, optionally specify a taxonomy name
- `get_blog_stats`: Get statistics including post counts, characters, words, and words per post by year/month
- `list_webmentions`: List webmentions with filtering by target URL and status
- `count_webmentions`: Count webmentions matching target URL and status filters
- `list_comments`: List comments on posts, optionally filter by target path
- `count_comments`: Count comments optionally filtered by target path

```yaml
plugins:
  - path: embedded:mcp
    import: mcp
    config:
      path: /mcp  # Optional: endpoint path, default is /mcp
```

**Authentication:** Uses GoBlog's app passwords. Create an app password in Settings, then use it as a Bearer token (`Authorization: Bearer <app-password>`) or via HTTP Basic Auth.

**Client restrictions:** The endpoint is intended for non-browser clients such as CLI tools and agent runtimes. Requests with an `Origin` header are rejected with `403 Forbidden`; no CORS headers are sent.

**Testing:** Install the [MCP Inspector](https://github.com/modelcontextprotocol/inspector) with `npx @modelcontextprotocol/inspector`. Select "Streamable HTTP" as transport type, enter `https://yourblog.example.com/mcp` as the URL, add header `Authorization: Bearer <app-password>`, and click "Connect".

### Demo Plugin

**Path:** `embedded:demo` | **Import:** `demo`

A demo plugin showcasing various plugin features. Useful for learning how to create your own plugins.

```yaml
plugins:
  - path: embedded:demo
    import: demo
```

## Creating Custom Plugins

Plugins are Go packages with a `GetPlugin` function that returns implementations of plugin interfaces.

**Minimal plugin example:**

```go
package myplugin

import (
    "go.goblog.app/app/pkgs/plugintypes"
)

type plugin struct {
    app    plugintypes.App
    config map[string]any
}

// GetPlugin returns the plugin implementations
func GetPlugin() (plugintypes.SetApp, plugintypes.SetConfig, plugintypes.Exec) {
    p := &plugin{}
    return p, p, p
}

func (p *plugin) SetApp(app plugintypes.App) {
    p.app = app
}

func (p *plugin) SetConfig(config map[string]any) {
    p.config = config
}

func (p *plugin) Exec() {
    // Background task - runs in a goroutine
}
```

### Plugin Interfaces

Plugins can implement multiple interfaces:

- **SetApp** - Receive app instance (database, HTTP client, error pages, etc.)
- **SetConfig** - Receive plugin configuration
- **AssetInitializer** - Compile plugin assets after template assets are initialized
- **Exec** - Run background tasks (runs in goroutine)
- **Routes** - Register HTTP routes
- **Editor** - Handle server-side actions using the current editor content
- **Middleware** - HTTP middleware with priority
- **UI** - Modify rendered HTML (stream-based)
- **UI2** - Modify rendered HTML (DOM-based with goquery)
- **UIHead** - Add HTML to the document head directly without parsing the document (for example stylesheet links or deferred scripts)
- **UIImgAttributes** - Modify alt/title attributes on `<img>` elements
- **UISummary** - Modify post summaries on index pages
- **UIPost** - Modify post HTML on post pages
- **UIPostContent** - Modify post content HTML (all outputs)
- **UIFooter** - Modify footer HTML
- **UIFilter** - Optional interface for UI plugins (`UI`, `UI2`, `UIHead`, `UISummary`, `UIPost`, `UIFooter`) to skip rendering for specific paths or render contexts
- **PostCreatedHook** - React to post creation
- **PostUpdatedHook** - React to post updates
- **PostDeletedHook** - React to post deletion
- **BlockedBots** - Provide bot user-agent names to block in robots.txt

UI plugins can implement `UIFilter` to decide whether they should run for a given render context. If `ShouldRender` returns false, the plugin is skipped before HTML is parsed or buffered for it:

```go
func (p *plugin) ShouldRender(rc plugintypes.RenderContext) bool {
    return rc.IsLoggedIn() && rc.GetPath() == "/editor"
}
```

The filter also has access to the blog name, full URL, request path, and current post on single-post pages through the `RenderContext`, so it can target specific blogs, pages, or posts without extra database lookups. This is especially useful for `UI2`/`UISummary`/`UIPost`/`UIFooter` plugins, which otherwise would cause GoBlog to parse rendered HTML with goquery. `UIHead` plugins run without DOM parsing and can be filtered in the same way.

Editor-only plugins can additionally type-assert `plugintypes.EditorPageContext` and use `IsEditorPage()` in `ShouldRender`. This explicitly identifies editor rendering without parsing the HTML or relying on URL suffixes, which can also match ordinary posts.

See [plugintypes documentation](https://pkg.go.dev/go.goblog.app/app/pkgs/plugintypes) for details.

### HTTP Routes

Plugins that provide HTTP endpoints can implement `plugintypes.Routes` instead of intercepting every request in middleware:

```go
func GetPlugin() (plugintypes.SetApp, plugintypes.Routes) {
    p := &plugin{}
    return p, p
}

func (p *plugin) Routes() []plugintypes.Route {
    return []plugintypes.Route{
        {
            Method:  http.MethodGet,
            Path:    "/.well-known/example",
            Handler: http.HandlerFunc(p.serveExample),
        },
    }
}
```

Leave `Method` empty to match all HTTP methods. Set `Blog` to a blog code to register a route only for that blog; the path is then relative to the blog's path. Leave `Blog` empty for a global route. Handlers can use `App.CacheMiddleware`, `App.CORSHandler`, and `App.IsLoggedIn` as needed, and `App.ServeError` renders GoBlog's error page (or a plain-text error for non-HTML clients). Routes are registered during router construction, so they are available after router reloads too. Invalid routes and duplicate plugin routes cause startup to fail.

### Plugin Assets and CSP

Plugins that compile JavaScript or CSS during startup can implement `plugintypes.AssetInitializer`. GoBlog calls `InitAssets()` from template asset initialization after the core assets have been registered. This makes the plugin's asset hashes available for the initial Content Security Policy and asset routes. Assets should not be compiled lazily during HTML rendering because the response's CSP may already have been computed.

### Editor Actions

Editor plugins let editor JavaScript run server-side actions against the current editor content. Implement `plugintypes.Editor` and return it from `GetPlugin`:

```go
func (p *plugin) HandleEditorAction(
    ctx context.Context,
    action plugintypes.EditorAction,
) (plugintypes.EditorResult, bool, error) {
    if action.Action != "example.replace" {
        return plugintypes.EditorResult{}, false, nil
    }
    if action.Start < 0 || action.End < action.Start || action.End > len(action.Content) {
        return plugintypes.EditorResult{}, true, fmt.Errorf("invalid range")
    }
    content := action.Content[:action.Start] + action.Data + action.Content[action.End:]
    return plugintypes.EditorResult{
        Content: &content,
        Cursor: action.Start + len(action.Data),
    }, true, nil
}
```

`Action` is a plugin-defined, preferably namespaced action name. The first plugin that returns `handled: true` wins. GoBlog provides the current editor text in `Content`, the blog code in `Blog`, and optional plugin data in `Data`. `Start` and `End` are UTF-8 byte offsets. Return a nil `Content` for data-only actions, or a complete replacement and UTF-8 byte cursor to edit the editor content.

From editor JavaScript, call:

```js
await window.goBlogEditor.applyAction(textarea, {
  action: 'example.replace',
  start: textarea.selectionStart,
  end: textarea.selectionEnd,
  data: 'replacement'
});
```

JavaScript offsets are UTF-16 code units. The browser sends only action metadata and a content hash; GoBlog derives the text from its server-side editor state and rejects stale actions. Edit results are applied through the normal undoable replacement path, preserving undo/redo, drafts, previews, and `input` listeners.

### Error Handling

Calls into plugins are isolated. If a plugin panics during `SetConfig`, `SetApp`, `Exec`, a post hook, an editor action, `BlockedBots`, `UIImgAttributes`, or HTML rendering, GoBlog logs the panic and continues without the plugin's contribution. A plugin middleware whose `Prio` or `Handler` panics is skipped. If an HTTP route handler panics before starting its response, GoBlog returns its 500 error page; if the response has already started, the panic is only logged. A panic while declaring routes is logged and that plugin's routes are skipped.

Plugin loading errors and invalid route definitions still prevent startup, so configuration mistakes are visible immediately.

### Available Packages for Plugins

**GoBlog packages:**
- `go.goblog.app/app/pkgs/plugintypes` - Plugin interfaces (required)
- `go.goblog.app/app/pkgs/htmlbuilder` - HTML generation
- `go.goblog.app/app/pkgs/bufferpool` - Efficient buffer management
- `go.goblog.app/app/pkgs/builderpool` - Efficient string builder management

**Third-party packages (available without vendoring):**
- `github.com/PuerkitoBio/goquery` - HTML manipulation (jQuery-like)
- `github.com/gophertools/requests/v2` - HTTP requests
- `github.com/araddon/dateparse` - Date parsing

For more examples, see the [embedded plugins](/plugins/) in the repository.

### How plugins are loaded

Plugins are loaded from source at startup with [iXGo](https://github.com/goplus/ixgo). The interpreter compiles the plugin package to SSA once and then executes it in-process. All plugins share one SSA context and program, so packages imported by multiple plugins are compiled only once. There is no Cgo, dynamic linking, or Go toolchain involved, so plugins work in minimal container images and on all platforms supported by Go.

The packages that plugins may import are exposed through generated symbol tables in [`pkgs/ixgowrappers`](/pkgs/ixgowrappers).