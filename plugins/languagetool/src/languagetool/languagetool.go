// Package languagetool provides a LanguageTool grammar checking plugin for the GoBlog editor.
package languagetool

import (
	"context"
	"encoding/json/v2"
	"errors"
	"log"
	"net/url"
	"strings"

	"github.com/PuerkitoBio/goquery"
	"github.com/gophertools/requests/v2"
	"go.goblog.app/app/pkgs/bufferpool"
	"go.goblog.app/app/pkgs/htmlbuilder"
	"go.goblog.app/app/pkgs/plugintypes"
)

const (
	// defaultEndpoint is intended for LanguageTool Plus/Premium.
	defaultEndpoint = "https://api.languagetoolplus.com/v2/check"
	checkAction     = "languagetool.check"
	replaceAction   = "languagetool.replace"
)

type plugin struct {
	app plugintypes.App

	endpoint, username, apikey, language, level string
}

// GetPlugin returns the languagetool plugin instance.
func GetPlugin() (plugintypes.SetApp, plugintypes.SetConfig, plugintypes.AssetInitializer, plugintypes.Editor, plugintypes.UI2, plugintypes.UIFilter) {
	p := &plugin{}
	return p, p, p, p, p, p
}

func (p *plugin) SetApp(app plugintypes.App) {
	p.app = app
}

func (p *plugin) SetConfig(config map[string]any) {
	p.endpoint = defaultEndpoint
	p.username = ""
	p.apikey = ""
	p.language = "auto"
	p.level = ""
	if endpoint, ok := config["endpoint"].(string); ok && strings.TrimSpace(endpoint) != "" {
		p.endpoint = strings.TrimSpace(endpoint)
	}
	if username, ok := config["username"].(string); ok {
		p.username = username
	}
	if apikey, ok := config["apikey"].(string); ok {
		p.apikey = apikey
	}
	if language, ok := config["language"].(string); ok && strings.TrimSpace(language) != "" {
		p.language = strings.TrimSpace(language)
	}
	if level, ok := config["level"].(string); ok {
		p.level = strings.ToLower(strings.TrimSpace(level))
	}
}

func (p *plugin) HandleEditorAction(ctx context.Context, action plugintypes.EditorAction) (plugintypes.EditorResult, bool, error) {
	switch action.Action {
	case checkAction:
		offset := frontmatterEnd(action.Content)
		result, err := p.check(ctx, action.Content[offset:])
		if err != nil {
			return plugintypes.EditorResult{}, true, err
		}
		prefixLength := utf16Len(action.Content[:offset])
		for i := range result.Matches {
			result.Matches[i].Offset += prefixLength
		}
		data, err := json.Marshal(result)
		if err != nil {
			return plugintypes.EditorResult{}, true, err
		}
		return plugintypes.EditorResult{Data: string(data)}, true, nil
	case replaceAction:
		if action.Start < 0 || action.End < action.Start || action.End > len(action.Content) {
			return plugintypes.EditorResult{}, true, errors.New("invalid replacement range")
		}
		content := action.Content[:action.Start] + action.Data + action.Content[action.End:]
		return plugintypes.EditorResult{
			Content: &content,
			Cursor:  action.Start + len(action.Data),
		}, true, nil
	default:
		return plugintypes.EditorResult{}, false, nil
	}
}

func (*plugin) ShouldRender(rc plugintypes.RenderContext) bool {
	if !rc.IsLoggedIn() {
		return false
	}
	editorContext, ok := rc.(plugintypes.EditorPageContext)
	return ok && editorContext.IsEditorPage()
}

func (p *plugin) RenderWithDocument(rc plugintypes.RenderContext, doc *goquery.Document) {
	if p.app == nil || !rc.IsLoggedIn() {
		return
	}
	if doc.Find("#editor-create, #editor-update").Length() == 0 {
		return
	}
	jsHash := p.app.AssetHash("languagetool.js")
	if jsHash == "" || p.app.AssetHash("languagetool.css") == "" {
		return
	}
	cssBuf, jsBuf := bufferpool.Get(), bufferpool.Get()
	defer bufferpool.Put(cssBuf, jsBuf)
	hbCSS, hbJS := htmlbuilder.NewHTMLBuilder(cssBuf), htmlbuilder.NewHTMLBuilder(jsBuf)
	hbCSS.WriteElementOpen("link", "rel", "stylesheet", "href", p.app.AssetPath("languagetool.css"))
	doc.Find("head").AppendHtml(cssBuf.String())
	hbJS.WriteElementOpen("script", "src", p.app.AssetPath("languagetool.js"), "integrity", jsHash, "defer", "")
	hbJS.WriteElementClose("script")
	doc.Find("body").AppendHtml(jsBuf.String())
}

// InitAssets compiles the plugin assets after the template assets are initialized.
func (p *plugin) InitAssets() {
	if p.app == nil {
		return
	}
	if err := p.app.CompileAsset("languagetool.css", strings.NewReader(languagetoolCSS)); err != nil {
		log.Println("languagetool plugin: failed to compile css:", err.Error())
	}
	if err := p.app.CompileAsset("languagetool.js", strings.NewReader(languagetoolJS)); err != nil {
		log.Println("languagetool plugin: failed to compile js:", err.Error())
	}
}

type ltMatch struct {
	Message      string          `json:"message"`
	Offset       int             `json:"offset"`
	Length       int             `json:"length"`
	Replacements []ltReplacement `json:"replacements,omitempty"`
}

type ltReplacement struct {
	Value string `json:"value"`
}

type ltResponse struct {
	Matches []ltMatch `json:"matches"`
}

type ltErrorResponse struct {
	Message string `json:"message"`
}

func (p *plugin) check(ctx context.Context, text string) (ltResponse, error) {
	if strings.TrimSpace(text) == "" {
		return ltResponse{Matches: []ltMatch{}}, nil
	}
	if p.app == nil {
		return ltResponse{}, errors.New("languagetool plugin is not initialized")
	}
	language := p.language
	if language == "" {
		language = "auto"
	}
	form := url.Values{}
	form.Set("text", text)
	form.Set("language", language)
	if p.level != "" {
		form.Set("level", p.level)
	}
	if p.username != "" {
		form.Set("username", p.username)
	}
	if p.apikey != "" {
		form.Set("apiKey", p.apikey)
	}
	var result ltResponse
	var ltErr ltErrorResponse
	err := requests.URL(p.endpoint).
		Accept("application/json").
		BodyForm(form).
		Client(p.app.GetHTTPClient()).
		ErrorJSON(&ltErr).
		ToJSON(&result).
		Fetch(ctx)
	if err != nil {
		if responseErr, ok := errors.AsType[*requests.ResponseError](err); ok {
			msg := strings.TrimSpace(ltErr.Message)
			if msg == "" {
				msg = "LanguageTool returned " + responseErr.Status
			}
			return ltResponse{}, errors.New(msg)
		}
		switch {
		case errors.Is(err, requests.ErrURL), errors.Is(err, requests.ErrRequest):
			return ltResponse{}, errors.New("invalid LanguageTool endpoint")
		case errors.Is(err, requests.ErrHandler), errors.Is(err, requests.ErrValidator):
			return ltResponse{}, errors.New("invalid LanguageTool response")
		default:
			log.Println("languagetool plugin:", err.Error())
			return ltResponse{}, errors.New("LanguageTool request failed")
		}
	}
	if result.Matches == nil {
		result.Matches = []ltMatch{}
	}
	for i := range result.Matches {
		if len(result.Matches[i].Replacements) > 8 {
			result.Matches[i].Replacements = result.Matches[i].Replacements[:8]
		}
	}
	return result, nil
}

func frontmatterEnd(content string) int {
	lineEnd := strings.IndexByte(content, '\n')
	if lineEnd < 0 {
		lineEnd = len(content)
	}
	first := strings.TrimSpace(content[:lineEnd])
	if len(first) < 3 {
		return 0
	}
	for i := 1; i < len(first); i++ {
		if first[i] != first[0] {
			return 0
		}
	}
	for pos := lineEnd + 1; pos <= len(content); {
		next := strings.IndexByte(content[pos:], '\n')
		lineEnd = len(content)
		if next >= 0 {
			lineEnd = pos + next
		}
		if strings.TrimSpace(content[pos:lineEnd]) == first {
			offset := lineEnd
			if offset < len(content) && content[offset] == '\n' {
				offset++
			}
			return offset
		}
		if lineEnd >= len(content) {
			break
		}
		pos = lineEnd + 1
	}
	return 0
}

func utf16Len(value string) int {
	length := 0
	for _, r := range value {
		if r > 0xffff {
			length += 2
		} else {
			length++
		}
	}
	return length
}

const languagetoolCSS = `
.lt-results {
  margin: 5px 0;
  padding: 5px 10px;
  border: 1px solid #000;
  border: 1px solid var(--primary, #000);
}
.lt-results p {
  margin: 0;
}
.lt-list {
  list-style: none;
  margin: 5px 0 0;
  padding: 0;
}
.lt-item + .lt-item {
  margin-top: 5px;
  padding-top: 5px;
  border-top: 1px solid #000;
  border-top: 1px solid var(--primary, #000);
}
.lt-context {
  font-family: monospace;
  font-size: 0.9rem;
  cursor: pointer;
}
.lt-actions button {
  margin: 2px 5px 0 0;
  padding: 2px 6px;
  font-size: 0.875rem;
}
`

const languagetoolJS = `(function () {
  const CHECK_ACTION = 'languagetool.check';
  const REPLACE_ACTION = 'languagetool.replace';
  const textareas = document.querySelectorAll('#editor-create, #editor-update');
  if (!textareas.length) return;

  const setup = (textarea) => {
    const panel = document.createElement('div');
    panel.className = 'lt-results hide';
    panel.setAttribute('aria-live', 'polite');
    textarea.insertAdjacentElement('afterend', panel);

    let timer = null;
    let seq = 0;

    const clear = () => {
      panel.textContent = '';
      panel.classList.add('hide');
    };

    const show = (statusText, items) => {
      panel.textContent = '';
      panel.classList.remove('hide');
      const status = document.createElement('p');
      status.textContent = statusText;
      panel.appendChild(status);
      if (!items || !items.length) return;
      const list = document.createElement('ul');
      list.className = 'lt-list';
      for (const item of items) list.appendChild(item);
      panel.appendChild(list);
    };

    const apply = async (offset, length, value, checked) => {
      if (textarea.value !== checked) return;
      if (!window.goBlogEditor) {
        show('LanguageTool error: Editor actions are unavailable');
        return;
      }
      try {
        await window.goBlogEditor.applyAction(textarea, {
          action: REPLACE_ACTION,
          start: offset,
          end: offset + length,
          data: value
        });
      } catch (error) {
        if (textarea.value !== checked) return;
        show('LanguageTool error: ' + (error && error.message ? error.message : 'Unknown error'));
      }
    };

    const render = (matches, start, body, checked) => {
      const items = [];
      for (const match of matches) {
        if (!match || !Number.isInteger(match.offset) || !Number.isInteger(match.length) ||
          match.offset < 0 || match.length <= 0 || match.offset + match.length > body.length) continue;
        const li = document.createElement('li');
        li.className = 'lt-item';
        const message = document.createElement('strong');
        message.textContent = match.message || 'Issue';
        li.appendChild(message);
        const context = document.createElement('div');
        context.className = 'lt-context';
        context.title = 'Select in editor';
        const from = Math.max(0, match.offset - 30);
        const to = Math.min(body.length, match.offset + match.length + 30);
        if (from > 0) context.appendChild(document.createTextNode('...'));
        context.appendChild(document.createTextNode(body.slice(from, match.offset)));
        const mark = document.createElement('mark');
        mark.textContent = body.slice(match.offset, match.offset + match.length);
        context.appendChild(mark);
        context.appendChild(document.createTextNode(body.slice(match.offset + match.length, to)));
        if (to < body.length) context.appendChild(document.createTextNode('...'));
        context.addEventListener('click', () => {
          if (textarea.value !== checked) return;
          textarea.focus();
          textarea.setSelectionRange(start + match.offset, start + match.offset + match.length);
        });
        li.appendChild(context);
        if (Array.isArray(match.replacements) && match.replacements.length) {
          const actions = document.createElement('div');
          actions.className = 'lt-actions';
          for (const replacement of match.replacements) {
            if (!replacement || typeof replacement.value !== 'string') continue;
            const button = document.createElement('button');
            button.type = 'button';
            button.textContent = replacement.value === '' ? '(delete)' : replacement.value;
            button.addEventListener('click', () => {
              apply(start + match.offset, match.length, replacement.value, checked);
            });
            actions.appendChild(button);
          }
          if (actions.childNodes.length) li.appendChild(actions);
        }
        items.push(li);
      }
      if (!items.length) {
        clear();
      } else {
        show(items.length === 1 ? '1 issue' : items.length + ' issues', items);
      }
    };

    const check = async () => {
      const checked = textarea.value;
      const body = checked;
      if (!body.trim()) {
        clear();
        return;
      }
      const current = ++seq;
      if (!window.goBlogEditor) {
        show('LanguageTool error: Editor actions are unavailable');
        return;
      }
      try {
        const result = await window.goBlogEditor.applyAction(textarea, {
          action: CHECK_ACTION,
          start: 0,
          end: 0
        });
        if (current !== seq || textarea.value !== checked) return;
        let data;
        try {
          data = JSON.parse(result.data);
        } catch (error) {
          throw new Error('Invalid LanguageTool response');
        }
        render(data && Array.isArray(data.matches) ? data.matches : [], 0, body, checked);
      } catch (error) {
        if (current !== seq || textarea.value !== checked) return;
        show('LanguageTool error: ' + (error && error.message ? error.message : 'Unknown error'));
      }
    };

    const schedule = () => {
      if (timer) clearTimeout(timer);
      timer = setTimeout(() => {
        timer = null;
        check();
      }, 1200);
    };

    textarea.addEventListener('input', () => {
      seq++;
      clear();
      schedule();
    });
    schedule();
  };

  textareas.forEach(setup);
})();
`
