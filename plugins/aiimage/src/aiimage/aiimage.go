// Package aiimage provides an AI image generation plugin for GoBlog.
package aiimage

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

// GetPlugin returns the aiimage plugin instance.
func GetPlugin() (
	plugintypes.SetConfig, plugintypes.SetApp,
	plugintypes.UIImgAttributes, plugintypes.UIPost,
	plugintypes.Routes, plugintypes.UIFilter,
) {
	p := &plugin{}
	return p, p, p, p, p, p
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

func (p *plugin) Routes() []plugintypes.Route {
	return []plugintypes.Route{
		{Method: http.MethodPost, Path: "/x/aiimage", Handler: http.HandlerFunc(p.handleGenerate)},
		{Method: http.MethodPost, Path: "/x/aiimage/delete", Handler: http.HandlerFunc(p.handleDelete)},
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
	p.createCaptions(post)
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
	p.deleteCaptions(post)
	http.Redirect(w, r, post.GetPath(), http.StatusFound)
}

const postParam = "aiimage"

func (p *plugin) ShouldRender(rc plugintypes.RenderContext) bool {
	return rc.IsLoggedIn()
}

func (p *plugin) RenderPost(renderContext plugintypes.RenderContext, post plugintypes.Post, doc *goquery.Document) {
	if renderContext.IsLoggedIn() {
		buttonBuf := bufferpool.Get()
		defer bufferpool.Put(buttonBuf)
		buttonHw := htmlbuilder.NewHTMLBuilder(buttonBuf)
		buttonHw.WriteElementOpen("form", "method", "post", "action", "/x/aiimage")
		buttonHw.WriteElementOpen("input", "type", "hidden", "name", "post", "value", post.GetPath())
		buttonHw.WriteElementOpen("input", "type", "submit", "value", "(Re-)Generate AI image captions")
		buttonHw.WriteElementClose("form")
		if len(post.GetParameter(postParam)) != 0 {
			buttonHw.WriteElementOpen("form", "method", "post", "action", "/x/aiimage/delete")
			buttonHw.WriteElementOpen("input", "type", "hidden", "name", "post", "value", post.GetPath())
			buttonHw.WriteElementOpen("input", "type", "submit", "value", "Delete AI image captions")
			buttonHw.WriteElementClose("form")
		}
		doc.Find("#posteditactions").AppendHtml(buttonBuf.String())
	}
}

func (p *plugin) ImgAttributes(originalURL, postPath, alt, title string) (string, string) {
	if postPath == "" || originalURL == "" {
		return alt, title
	}

	post, err := p.app.GetPost(postPath)
	if err != nil {
		return alt, title
	}

	captions := post.GetParameter(postParam)
	if len(captions) == 0 {
		return alt, title
	}

	addedTitle := "AI generated caption:"
	if blogConfig, ok := p.config[post.GetBlog()]; ok {
		if blogConfigAsMap, ok := blogConfig.(map[string]any); ok {
			if blogSpecificTitle, ok := blogConfigAsMap["title"]; ok {
				if blogSpecificTitleAsString, ok := blogSpecificTitle.(string); ok {
					addedTitle = blogSpecificTitleAsString
				}
			}
		}
	}

	for _, caption := range captions {
		captionSubstrings := strings.SplitN(caption, " : ", 2)
		if len(captionSubstrings) != 2 {
			continue
		}
		imageURL, imageCaption := captionSubstrings[0], captionSubstrings[1]
		if imageURL == originalURL {
			finalCaption := addedTitle + " " + imageCaption
			if alt != "" {
				alt = alt + "\n\n" + finalCaption
			} else {
				alt = finalCaption
			}
			if title != "" {
				title = title + "\n\n" + finalCaption
			} else {
				title = finalCaption
			}
			return alt, title
		}
	}

	return alt, title
}

type apiRequestMessage struct {
	Role    string                      `json:"role"`
	Content []*apiRequestMessageContent `json:"content"`
}

type apiRequestMessageContent struct {
	Type     string                            `json:"type"`
	Text     string                            `json:"text,omitempty"`
	ImageURL *apiRequestMessageContentImageURL `json:"image_url,omitempty"`
}

type apiRequestMessageContentImageURL struct {
	URL    string `json:"url"`
	Detail string `json:"detail,omitempty"`
}

type apiResponseMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type apiResponse struct {
	Choices []struct {
		Message apiResponseMessage `json:"message"`
	} `json:"choices"`
}

func (p *plugin) createCaptions(post plugintypes.Post) {
	if post.GetFirstParameterValue("noaiimage") == "true" {
		log.Println("aiimage: Skip summarizing", post.GetPath()) //nolint:gosec
		return
	}

	images := post.GetParameter("images")
	if len(images) == 0 {
		return
	}

	if p.apikey == "" {
		log.Println("Config for aiimage plugin not correct! apikey missing!")
		return
	}

	model := "gpt-4o"
	if p.model != "" {
		model = p.model
	}

	endpoint := "https://api.openai.com/v1/chat/completions"
	if p.endpoint != "" {
		endpoint = p.endpoint
	}

	blog, _ := p.app.GetBlog(post.GetBlog())
	postLang := blog.GetLanguage()

	captions := []string{}

	for _, image := range images {
		apiURL := p.app.GetFullAddress(p.app.GetOptimizedMediaURL(image))
		requestBody := map[string]any{
			"model": model,
			"messages": []apiRequestMessage{
				{
					Role: "system",
					Content: []*apiRequestMessageContent{{
						Type: "text",
						Text: p.systemMessage(postLang),
					}},
				},
				{
					Role: "user",
					Content: []*apiRequestMessageContent{{
						Type: "image_url",
						ImageURL: &apiRequestMessageContentImageURL{
							URL:    apiURL,
							Detail: "low",
						},
					}},
				},
			},
		}

		var response apiResponse
		err := requests.URL(endpoint).
			Method(http.MethodPost).
			Header("Authorization", "Bearer "+p.apikey).
			BodyJSON(requestBody).
			ToJSON(&response).
			Fetch(context.Background())

		if err != nil {
			log.Println("aiimage plugin:", err.Error())
			continue
		}

		if len(response.Choices) < 1 {
			continue
		}

		caption := response.Choices[0].Message.Content
		caption = strings.TrimSpace(caption)

		captions = append(captions, image+" : "+caption)
	}

	err := p.app.SetPostParameter(post.GetPath(), postParam, captions)
	if err != nil {
		log.Println("aiimage plugin:", err.Error()) //nolint:gosec
		return
	}

	p.app.PurgeCache()
}

func (p *plugin) systemMessage(language string) string {
	return `Generate a single concise, factual caption (5-15 words) describing the main subject and action in the image.
Focus on clarity and accessibility for visually impaired users.
Avoid opinions, interpretations, or creative embellishments.
Generate the response in language '` + language + `'.
Return the pure caption.`
}

func (p *plugin) deleteCaptions(post plugintypes.Post) {
	err := p.app.SetPostParameter(post.GetPath(), postParam, []string{})
	if err != nil {
		log.Println("aiimage plugin:", err.Error()) //nolint:gosec
		return
	}

	p.app.PurgeCache()
}
