package highlighting

import (
	"bytes"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/alecthomas/chroma/v3"
	chromahtml "github.com/alecthomas/chroma/v3/formatters/html"
	"github.com/alecthomas/chroma/v3/lexers"
	"github.com/alecthomas/chroma/v3/styles"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/yuin/goldmark/v2/ast"
	"github.com/yuin/goldmark/v2/parser"
	"github.com/yuin/goldmark/v2/renderer"
	"github.com/yuin/goldmark/v2/renderer/html"
)

func newTestHighlighter() *Highlighter {
	return New("c-")
}

func renderWithExtension(t *testing.T, ext html.Extension, source string) string {
	t.Helper()
	p := parser.New()
	r := html.New(html.WithUnsafe(), html.WithExtensions(ext))
	var buf bytes.Buffer
	err := r.RenderStringSource(&buf, source, p.ParseStringSource(source), renderer.WithContext(renderer.NewContext()))
	require.NoError(t, err)
	return buf.String()
}

func render(t *testing.T, h *Highlighter, source string) string {
	t.Helper()
	return renderWithExtension(t, h, source)
}

func TestHighlighting(t *testing.T) {
	h := newTestHighlighter()

	rendered := render(t, h, "```go\npackage main\n\nfunc main() {}\n```\n")
	assert.Contains(t, rendered, `<span class="c-kn">package</span>`)
	assert.Contains(t, rendered, `<pre class="c-chroma">`)

	rendered = render(t, h, "```unknownlang\nsome text\n```\n")
	assert.Equal(t, "<pre><code class=\"language-unknownlang\">some text\n</code></pre>\n", rendered)

	rendered = render(t, h, "```\nsome text\n```\n")
	assert.Equal(t, "<pre><code>some text\n</code></pre>\n", rendered)

	rendered = render(t, h, "    indented code\n")
	assert.Equal(t, "<pre><code>indented code\n</code></pre>\n", rendered)
}

func TestClassPrefix(t *testing.T) {
	rendered := render(t, New("x-"), "```go\npackage main\n```\n")
	assert.Contains(t, rendered, `<pre class="x-chroma"><code>`)
	assert.Contains(t, rendered, `<span class="x-kn">package</span>`)
	assert.NotContains(t, rendered, "c-")
}

// referenceHighlighter renders like Chroma's HTML formatter, used as a baseline
// for the output of Highlighter. It intentionally duplicates Highlighter's
// Goldmark decorator and fallback control flow; only Chroma's formatting is the
// comparison target.
type referenceHighlighter struct{}

func (referenceHighlighter) RendererOptions(_ *html.Config) []html.Option {
	return []html.Option{
		html.WithNodeRendererDecorator(ast.KindCodeBlock, func(next html.NodeRenderer) html.NodeRenderer {
			return html.NodeRendererFunc(func(w io.Writer, source []byte, node ast.Node, entering bool, rc renderer.Context) (ast.WalkStatus, error) {
				n := node.(*ast.CodeBlock)
				if n.CodeBlockKind != ast.CodeBlockKindFenced {
					return next.Render(w, source, node, entering, rc)
				}
				if !entering {
					return ast.WalkContinue, nil
				}
				plain := func() (ast.WalkStatus, error) {
					if _, err := next.Render(w, source, node, true, rc); err != nil {
						return ast.WalkStop, err
					}
					return next.Render(w, source, node, false, rc)
				}
				language, ok := n.Language(source)
				if !ok {
					return plain()
				}
				lexer := lexers.Get(language)
				if lexer == nil {
					return plain()
				}
				var code bytes.Buffer
				if _, err := n.Value.WriteTo(&code, source); err != nil {
					return plain()
				}
				iterator, err := chroma.Coalesce(lexer).Tokenise(code.String())
				if err != nil {
					return plain()
				}
				formatter := chromahtml.New(chromahtml.WithClasses(true), chromahtml.ClassPrefix("c-"))
				_ = formatter.Format(w, styles.Get("monokai"), iterator)
				return ast.WalkContinue, nil
			})
		}),
	}
}

func TestMatchesChromaFormatter(t *testing.T) {
	h := newTestHighlighter()
	ref := referenceHighlighter{}
	sources := []string{
		"```go\npackage main\n\nfunc main() {\n\tprintln(\"Hello, World!\")\n}\n```\n",
		"```html\n<div class=\"x\">a &amp; b &copy; c</div>\n```\n",
		"```html\n<p title=\"it's\">don't</p>\n```\n",
		"```html\n<!doctype html>\n<html lang=\"en\">\n<body>Test</body>\n</html>\n```\n",
		"```json\n{\"a\": [1, 2, 3], \"b\": null, \"c\": \"a\\\"b\"}\n```\n",
		"```bash\necho \"hi\" | grep -q hi && exit 0\n```\n",
		"```sql\nSELECT * FROM posts WHERE id = '1' ORDER BY published DESC;\n```\n",
		"```python\ndef f(x):\n    \"\"\"docstring\"\"\"\n    return x  # comment\n```\n",
		"```js\nconst x = `a ${b}`; // comment\n```\n",
		"```unknownlang\nsome &amp; text\n```\n",
		"```\nplain &amp; text\n```\n",
		"```go\n```\n",
		"```go\nfunc a() {}\n```\n```go\nfunc b() {}\n```\n",
		"```go\r\nfunc main() {}\r\n```\r\n",
		"    indented code\n",
		"```text\n" + strings.Repeat("a", 9000) + "\n" + strings.Repeat("b", 9000) + "\n```\n",
		"```markdown\n# Title\n\n- item & <tag>\n```\n",
	}
	for i, source := range sources {
		assert.Equal(t, renderWithExtension(t, ref, source), render(t, h, source), "source %d", i)
	}
}

func TestHTMLWriterTokens(t *testing.T) {
	h := newTestHighlighter()
	kw := h.attr(chroma.Keyword)
	nv := h.attr(chroma.NameVariableAnonymous) // resolved via parent NameVariable
	lineOpen := `<span class="c-line"><span class="c-cl">`

	t.Run("coalesces same type across lines", func(t *testing.T) {
		var buf bytes.Buffer
		h.writeHTML(&buf, slices.Values([]chroma.Token{
			{Type: chroma.Keyword, Value: "a\n"},
			{Type: chroma.Keyword, Value: "b"},
		}))
		want := h.preOpen + lineOpen + "<span" + kw + ">a\n</span></span></span>" +
			lineOpen + "<span" + kw + ">b</span></span></span>" + preClose
		assert.Equal(t, want, buf.String())
	})

	t.Run("span boundary at coalesce limit", func(t *testing.T) {
		var buf bytes.Buffer
		first := strings.Repeat("a", coalesceLimit)
		h.writeHTML(&buf, slices.Values([]chroma.Token{
			{Type: chroma.Keyword, Value: first},
			{Type: chroma.Keyword, Value: "b"},
		}))
		want := h.preOpen + lineOpen + "<span" + kw + ">" + first + "</span><span" + kw + ">b</span></span></span>" + preClose
		assert.Equal(t, want, buf.String())

		// The limit is checked before adding the next token, matching chroma.Coalesce.
		buf.Reset()
		nearLimit := strings.Repeat("a", coalesceLimit-1)
		h.writeHTML(&buf, slices.Values([]chroma.Token{
			{Type: chroma.Keyword, Value: nearLimit},
			{Type: chroma.Keyword, Value: "bc"},
		}))
		want = h.preOpen + lineOpen + "<span" + kw + ">" + nearLimit + "bc</span></span></span>" + preClose
		assert.Equal(t, want, buf.String())
	})

	t.Run("empty tokens, text without class and parent class lookup", func(t *testing.T) {
		var buf bytes.Buffer
		h.writeHTML(&buf, slices.Values([]chroma.Token{
			{Type: chroma.Keyword, Value: ""},
			{Type: chroma.Text, Value: "a<b'c"},
			{Type: chroma.Keyword, Value: ""},
			{Type: chroma.NameVariableAnonymous, Value: "x"},
		}))
		want := h.preOpen + lineOpen + "a&lt;b&#39;c" + "<span" + nv + ">x</span></span></span>" + preClose
		assert.Equal(t, want, buf.String())
		assert.Equal(t, "", h.attr(chroma.Text))
	})

	t.Run("panic aborts with partial output", func(t *testing.T) {
		var buf bytes.Buffer
		panicking := func(yield func(chroma.Token) bool) {
			yield(chroma.Token{Type: chroma.Keyword, Value: "a"})
			panic("boom")
		}
		assert.NotPanics(t, func() { h.writeHTML(&buf, panicking) })
		assert.Equal(t, h.preOpen+lineOpen+"<span"+kw+">a", buf.String())
	})
}

func TestConcurrentRendering(t *testing.T) {
	h := newTestHighlighter()
	ref := referenceHighlighter{}
	sources := []string{
		"```go\nfunc main() { println(\"a\") }\n```\n",
		"```html\n<p>Hello</p>\n```\n",
		"```bash\necho \"hi\"\n```\n",
		"```json\n{\"a\": [1]}\n```\n",
		"```python\ndef f():\n    return 1\n```\n",
		"```unknown\nplain\n```\n",
	}
	want := make([]string, len(sources))
	for i, source := range sources {
		want[i] = renderWithExtension(t, ref, source)
	}
	// h has no cached lexers yet, so the goroutines exercise the write-lock path too.
	var wg sync.WaitGroup
	for range 8 {
		for i, source := range sources {
			wg.Go(func() {
				assert.Equal(t, want[i], render(t, h, source))
			})
		}
	}
	wg.Wait()
}
