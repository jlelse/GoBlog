// Package aitldr provides an AI TLDR plugin for GoBlog.
package aitldr

import (
	"context"
	"log"
	"net/http"
	"strings"

	"github.com/PuerkitoBio/goquery"
	"github.com/gophertools/requests/v2"
	"go.goblog.app/app/pkgs/bufferpool"
	"go.goblog.app/app/pkgs/htmlbuilder"
	"go.goblog.app/app/pkgs/plugintypes"
)

type plugin struct {
	app plugintypes.App

	config map[string]any

	apikey, model, endpoint string
}

// GetPlugin returns the aitldr plugin instance.
func GetPlugin() (
	plugintypes.SetConfig, plugintypes.SetApp, plugintypes.AssetInitializer,
	plugintypes.PostCreatedHook,
	plugintypes.UIPost, plugintypes.UI2,
	plugintypes.Routes, plugintypes.UIFilter,
) {
	p := &plugin{}
	postHandler := postPlugin{p: p}
	return p, p, p, p, postHandler, documentPlugin{p: p}, p, postHandler
}

func (p *plugin) SetApp(app plugintypes.App) {
	p.app = app
}

func (p *plugin) SetConfig(config map[string]any) {
	p.config = config

	if k, ok := p.config["apikey"]; ok {
		if ks, ok := k.(string); ok {
			p.apikey = ks
		}
	}
	if m, ok := p.config["model"]; ok {
		if ms, ok := m.(string); ok {
			p.model = ms
		}
	}
	if e, ok := p.config["endpoint"]; ok {
		if es, ok := e.(string); ok {
			p.endpoint = es
		}
	}
}

func (p *plugin) PostCreated(post plugintypes.Post) {
	p.summarize(post)
}

func (p *plugin) Routes() []plugintypes.Route {
	return []plugintypes.Route{
		{Method: http.MethodPost, Path: "/x/aitldr", Handler: http.HandlerFunc(p.handleGenerate)},
		{Method: http.MethodPost, Path: "/x/aitldr/delete", Handler: http.HandlerFunc(p.handleDelete)},
	}
}

func (p *plugin) handleGenerate(w http.ResponseWriter, r *http.Request) {
	if !p.app.IsLoggedIn(r) {
		p.app.ServeError(w, r, "", http.StatusNotFound)
		return
	}
	post, err := p.app.GetPost(r.FormValue("post")) //nolint:gosec
	if err != nil {
		p.app.ServeError(w, r, "", http.StatusNotFound)
		return
	}
	p.summarize(post)
	http.Redirect(w, r, post.GetPath(), http.StatusFound)
}

func (p *plugin) handleDelete(w http.ResponseWriter, r *http.Request) {
	if !p.app.IsLoggedIn(r) {
		p.app.ServeError(w, r, "", http.StatusNotFound)
		return
	}
	post, err := p.app.GetPost(r.FormValue("post")) //nolint:gosec
	if err != nil {
		p.app.ServeError(w, r, "", http.StatusNotFound)
		return
	}
	p.deleteSummary(post)
	http.Redirect(w, r, post.GetPath(), http.StatusFound)
}

const postParam = "aitldr"

type postPlugin struct {
	p *plugin
}

func (h postPlugin) ShouldRender(rc plugintypes.RenderContext) bool {
	post := rc.GetPost()
	if post == nil {
		return false
	}
	return rc.IsLoggedIn() || post.GetFirstParameterValue(postParam) != ""
}

func (h postPlugin) RenderPost(renderContext plugintypes.RenderContext, post plugintypes.Post, doc *goquery.Document) {
	h.p.RenderPost(renderContext, post, doc)
}

type documentPlugin struct {
	p *plugin
}

func (h documentPlugin) ShouldRender(rc plugintypes.RenderContext) bool {
	post := rc.GetPost()
	return post != nil && post.GetFirstParameterValue(postParam) != ""
}

func (h documentPlugin) RenderWithDocument(renderContext plugintypes.RenderContext, doc *goquery.Document) {
	h.p.RenderWithDocument(renderContext, doc)
}

func (p *plugin) RenderPost(renderContext plugintypes.RenderContext, post plugintypes.Post, doc *goquery.Document) {
	tldr := post.GetFirstParameterValue(postParam)

	// Add re-generation button
	if renderContext.IsLoggedIn() {
		buttonBuf := bufferpool.Get()
		defer bufferpool.Put(buttonBuf)
		buttonHw := htmlbuilder.NewHTMLBuilder(buttonBuf)
		buttonHw.WriteElementOpen("form", "method", "post", "action", "/x/aitldr")
		buttonHw.WriteElementOpen("input", "type", "hidden", "name", "post", "value", post.GetPath())
		buttonHw.WriteElementOpen("input", "type", "submit", "value", "(Re-)Generate AI summary")
		buttonHw.WriteElementClose("form")
		if tldr != "" {
			buttonHw.WriteElementOpen("form", "method", "post", "action", "/x/aitldr/delete")
			buttonHw.WriteElementOpen("input", "type", "hidden", "name", "post", "value", post.GetPath())
			buttonHw.WriteElementOpen("input", "type", "submit", "value", "Delete AI summary")
			buttonHw.WriteElementClose("form")
		}

		doc.Find("#posteditactions").AppendHtml(buttonBuf.String())
	}

	// If the post has a summary, display it
	if tldr == "" {
		return
	}

	title := "AI generated summary:"
	if blogConfig, ok := p.config[renderContext.GetBlog()]; ok {
		if blogConfigAsMap, ok := blogConfig.(map[string]any); ok {
			if blogSpecificTitle, ok := blogConfigAsMap["title"]; ok {
				if blogSpecificTitleAsString, ok := blogSpecificTitle.(string); ok {
					title = blogSpecificTitleAsString
				}
			}
		}
	}

	buf := bufferpool.Get()
	defer bufferpool.Put(buf)
	hw := htmlbuilder.NewHTMLBuilder(buf)
	hw.WriteElementOpen("div", "class", "p aitldr")
	hw.WriteTextElement("b", title)
	hw.WriteEscaped(" ")
	hw.WriteTextElement("i", tldr)
	hw.WriteElementClose("div")

	doc.Find(".h-entry > article > .e-content").BeforeHtml(buf.String())
}

const customCSS = ".aitldr { border: 1px dashed; padding: 1em; }"

// InitAssets compiles the plugin assets after the template assets are initialized.
func (p *plugin) InitAssets() {
	if p.app != nil {
		_ = p.app.CompileAsset("aitldr.css", strings.NewReader(customCSS))
	}
}

func (p *plugin) RenderWithDocument(_ plugintypes.RenderContext, doc *goquery.Document) {
	if p.app == nil || p.app.AssetHash("aitldr.css") == "" {
		return
	}

	// Check if page has AI TLDR, then add the custom CSS
	doc.Find(".aitldr").First().Each(func(_ int, _ *goquery.Selection) {
		buf := bufferpool.Get()
		defer bufferpool.Put(buf)
		hb := htmlbuilder.NewHTMLBuilder(buf)
		hb.WriteElementOpen("link", "rel", "stylesheet", "href", p.app.AssetPath("aitldr.css"))
		doc.Find("head").AppendHtml(buf.String())
	})
}

type apiMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type apiResponse struct {
	Choices []struct {
		Message apiMessage `json:"message"`
	} `json:"choices"`
}

func (p *plugin) summarize(post plugintypes.Post) {
	if post.GetFirstParameterValue("noaitldr") == "true" {
		log.Println("aitldr: Skip summarizing", post.GetPath()) //nolint:gosec
		return
	}

	if p.apikey == "" {
		log.Println("Config for aitldr plugin not correct! apikey missing!")
		return
	}

	prompt := p.createPrompt(post)
	if len(prompt) < 250 {
		log.Println("aitldr: Skip summarizing as post is too short", post.GetPath()) //nolint:gosec
		return
	}

	var response apiResponse

	model := "gpt-4o"
	if p.model != "" {
		model = p.model
	}

	endpoint := "https://api.openai.com/v1/chat/completions"
	if p.endpoint != "" {
		endpoint = p.endpoint
	}

	requestBody := map[string]any{
		"model": model,
		"messages": []apiMessage{
			{
				Role:    "system",
				Content: p.systemMessage(),
			},
			{
				Role:    "user",
				Content: prompt,
			},
		},
	}

	err := requests.URL(endpoint).
		Method(http.MethodPost).
		Header("Authorization", "Bearer "+p.apikey).
		BodyJSON(requestBody).
		ToJSON(&response).
		Fetch(context.Background())

	if err != nil {
		log.Println("aitldr plugin:", err.Error())
		return
	}

	if len(response.Choices) < 1 {
		return
	}

	summary := response.Choices[0].Message.Content
	summary = strings.TrimSpace(summary)

	err = p.app.SetPostParameter(post.GetPath(), postParam, []string{summary})
	if err != nil {
		log.Println("aitldr plugin:", err.Error()) //nolint:gosec
		return
	}

	p.app.PurgeCache()
}

func (p *plugin) systemMessage() string {
	return `You are a summary writing plugin for a blogging platform.

Your task is to generate concise, first-person perspective summaries for lengthy blog posts, ensuring they capture the essence of the original content.

Guidelines:
1. Extract key points and present them in a clear, brief format.
2. Summaries must be in the same language as the blog post.
3. Limit the summary to a maximum of 250 characters, with no linebreaks.
4. Provide plain text without any formatting.
5. Write in the first person as if the author is summarizing their own post.
6. Avoid phrases like 'The author states' or 'The blogger argues.' Write as though the author is speaking directly.
7. Maintain the original intent and tone of the blog post.

Respond only with the summary content.`
}

func (p *plugin) createPrompt(post plugintypes.Post) string {
	prompt := ""
	if title, err := p.app.RenderMarkdownAsText(post.GetTitle()); err == nil && title != "" {
		prompt += title + "\n\n"
	} else if err != nil {
		log.Println("aitldr plugin: Rendering markdown as text failed:", err.Error()) //nolint:gosec
	}
	if text, err := p.app.RenderMarkdownAsText(post.GetContent()); err == nil && text != "" {
		prompt += text
	} else if err != nil {
		log.Println("aitldr plugin: Rendering markdown as text failed:", err.Error()) //nolint:gosec
	}
	return prompt
}

func (p *plugin) deleteSummary(post plugintypes.Post) {
	err := p.app.SetPostParameter(post.GetPath(), postParam, []string{})
	if err != nil {
		log.Println("aitldr plugin:", err.Error()) //nolint:gosec
		return
	}

	p.app.PurgeCache()
}
