// Package highlighting renders fenced code blocks with Chroma syntax highlighting.
//
// It is a small replacement for goldmark-highlighting's HTML renderer. It uses
// Chroma's lexers but writes the HTML itself, producing the same class-based
// markup as Chroma's HTML formatter with CSS classes enabled, while avoiding
// per-token allocations in the formatter (fmt.Sprintf, escaping and line
// splitting). One Highlighter, with one cached lexer per language, is shared by
// all renders.
package highlighting

import (
	htmlstd "html"
	"io"
	"iter"
	"strings"
	"sync"

	"github.com/alecthomas/chroma/v3"
	"github.com/alecthomas/chroma/v3/lexers"
	"github.com/yuin/goldmark/v2/ast"
	"github.com/yuin/goldmark/v2/renderer"
	"github.com/yuin/goldmark/v2/renderer/html"
	"go.goblog.app/app/pkgs/bufferpool"
)

const (
	// coalesceLimit matches chroma.Coalesce: the accumulated length is checked
	// before adding the next token of the same type, so a span can exceed this
	// limit by one token.
	coalesceLimit = 8192
	preClose      = `</code></pre>`
	lineSuffix    = `</span></span>`
)

// Highlighter is a Goldmark HTML extension that highlights fenced code blocks.
// The markup matches Chroma's HTML formatter with WithClasses(true) and the same
// class prefix. It is safe for concurrent use.
type Highlighter struct {
	classAttrs map[chroma.TokenType]string
	preOpen    string
	linePrefix string
	lexerMu    sync.RWMutex
	lexers     map[string]chroma.Lexer
}

// New creates a Highlighter that emits Chroma CSS classes with the given class
// prefix. The matching stylesheet can be generated with Chroma's HTML formatter
// using the same prefix.
func New(classPrefix string) *Highlighter {
	classAttrs := make(map[chroma.TokenType]string, len(chroma.StandardTypes))
	for tokenType, class := range chroma.StandardTypes {
		if class == "" {
			// Keep empty entries: Chroma stops walking up the token hierarchy at
			// the first type present in StandardTypes, even if its class is empty.
			classAttrs[tokenType] = ""
			continue
		}
		classAttrs[tokenType] = ` class="` + htmlstd.EscapeString(classPrefix+class) + `"`
	}
	return &Highlighter{
		classAttrs: classAttrs,
		preOpen:    `<pre` + classAttrs[chroma.PreWrapper] + `><code>`,
		linePrefix: `<span` + classAttrs[chroma.Line] + `><span` + classAttrs[chroma.CodeLine] + `>`,
		lexers:     make(map[string]chroma.Lexer),
	}
}

// RendererOptions implements the Goldmark HTML extension interface.
func (h *Highlighter) RendererOptions(_ *html.Config) []html.Option {
	return []html.Option{
		html.WithNodeRendererDecorator(ast.KindCodeBlock, func(next html.NodeRenderer) html.NodeRenderer {
			return html.NodeRendererFunc(func(w io.Writer, source []byte, node ast.Node, entering bool, rc renderer.Context) (ast.WalkStatus, error) {
				n, ok := node.(*ast.CodeBlock)
				if !ok || n.CodeBlockKind != ast.CodeBlockKindFenced {
					return next.Render(w, source, node, entering, rc)
				}
				if !entering {
					// A fenced block emits both the opening and closing markup while entering.
					return ast.WalkContinue, nil
				}
				return h.renderFencedCodeBlock(w, source, n, rc, next)
			})
		}),
	}
}

func (h *Highlighter) renderFencedCodeBlock(w io.Writer, source []byte, n *ast.CodeBlock, rc renderer.Context, next html.NodeRenderer) (ast.WalkStatus, error) {
	language, ok := n.Language(source)
	if !ok {
		return renderPlain(w, source, n, rc, next)
	}
	lexer := h.lexer(language)
	if lexer == nil {
		// Unknown languages are rendered as plain code blocks.
		return renderPlain(w, source, n, rc, next)
	}
	code := bufferpool.Get()
	defer bufferpool.Put(code)
	if _, err := n.Value.WriteTo(code, source); err != nil {
		return renderPlain(w, source, n, rc, next)
	}
	text := bufferpool.String(code)
	var tokens iter.Seq[chroma.Token]
	var err error
	if strings.IndexByte(text, '\r') < 0 {
		// Without carriage returns, chroma's ensureLF normalisation is a no-op.
		tokens, err = lexer.Tokenise(text, chroma.WithEnsureLF(false))
	} else {
		tokens, err = lexer.Tokenise(text)
	}
	if err != nil {
		return renderPlain(w, source, n, rc, next)
	}
	h.writeHTML(w, tokens)
	return ast.WalkContinue, nil
}

// attr returns the class attribute for a token type, walking up the token type
// hierarchy like Chroma's HTML formatter does.
func (h *Highlighter) attr(tokenType chroma.TokenType) string {
	for t := tokenType; t != 0; t = t.Parent() {
		if attr, ok := h.classAttrs[t]; ok {
			return attr
		}
	}
	return h.classAttrs[0]
}

// writeHTML writes tokens as Chroma's HTML formatter with CSS classes does.
// A panic while formatting aborts the output and leaves the partial HTML, like
// in Chroma's formatter (whose error goldmark-highlighting ignored).
func (h *Highlighter) writeHTML(w io.Writer, tokens iter.Seq[chroma.Token]) {
	defer func() { _ = recover() }()
	_, _ = io.WriteString(w, h.preOpen)
	tw := htmlWriter{highlighter: h, w: w}
	tw.write(tokens)
	_, _ = io.WriteString(w, preClose)
}

type htmlWriter struct {
	highlighter *Highlighter
	w           io.Writer
	lineOpen    bool
	spanOpen    bool
	spanAttr    string
	runLen      int
	prevType    chroma.TokenType
	first       bool
}

func (tw *htmlWriter) write(tokens iter.Seq[chroma.Token]) {
	for tok := range tokens {
		if tok.Value == "" {
			continue
		}
		// Coalesce runs of the same token type into one span.
		if tw.first || tok.Type != tw.prevType || tw.runLen >= coalesceLimit {
			tw.closeSpan()
			tw.runLen = 0
			tw.prevType = tok.Type
			tw.first = false
		}
		tw.runLen += len(tok.Value)
		attr := tw.highlighter.attr(tok.Type)
		value := tok.Value
		for {
			idx := strings.IndexByte(value, '\n')
			if idx < 0 {
				if value != "" {
					tw.writeValue(attr, value)
				}
				break
			}
			tw.writeValue(attr, value[:idx+1])
			value = value[idx+1:]
			tw.flushLine()
		}
	}
	if tw.lineOpen {
		tw.flushLine()
	}
}

func (tw *htmlWriter) writeValue(attr, value string) {
	if !tw.lineOpen {
		_, _ = io.WriteString(tw.w, tw.highlighter.linePrefix)
		tw.lineOpen = true
	}
	if attr == "" {
		tw.closeSpan()
		writeEscaped(tw.w, value)
		return
	}
	if !tw.spanOpen || tw.spanAttr != attr {
		tw.closeSpan()
		_, _ = io.WriteString(tw.w, "<span")
		_, _ = io.WriteString(tw.w, attr)
		_, _ = io.WriteString(tw.w, ">")
		tw.spanOpen = true
		tw.spanAttr = attr
	}
	writeEscaped(tw.w, value)
}

func (tw *htmlWriter) closeSpan() {
	if tw.spanOpen {
		_, _ = io.WriteString(tw.w, "</span>")
		tw.spanOpen = false
	}
}

func (tw *htmlWriter) flushLine() {
	tw.closeSpan()
	_, _ = io.WriteString(tw.w, lineSuffix)
	tw.lineOpen = false
}

// writeEscaped writes s to w, escaping like Go's html.EscapeString.
func writeEscaped(w io.Writer, s string) {
	start := 0
	for i := 0; i < len(s); i++ {
		var escaped string
		switch s[i] {
		case '&':
			escaped = "&amp;"
		case '<':
			escaped = "&lt;"
		case '>':
			escaped = "&gt;"
		case '"':
			escaped = "&#34;"
		case '\'':
			escaped = "&#39;"
		default:
			continue
		}
		_, _ = io.WriteString(w, s[start:i])
		_, _ = io.WriteString(w, escaped)
		start = i + 1
	}
	_, _ = io.WriteString(w, s[start:])
}

// lexer returns the lexer for the language and caches it, so the registry
// lookup only happens once per language.
func (h *Highlighter) lexer(language string) chroma.Lexer {
	h.lexerMu.RLock()
	lexer := h.lexers[language]
	h.lexerMu.RUnlock()
	if lexer != nil {
		return lexer
	}
	lexer = lexers.Get(language)
	if lexer == nil {
		return nil
	}
	h.lexerMu.Lock()
	if existing := h.lexers[language]; existing != nil {
		h.lexerMu.Unlock()
		return existing
	}
	h.lexers[language] = lexer
	h.lexerMu.Unlock()
	return lexer
}

// renderPlain delegates to the default code block renderer, which emits a plain
// pre/code block for both the entering and exiting call.
func renderPlain(w io.Writer, source []byte, n *ast.CodeBlock, rc renderer.Context, next html.NodeRenderer) (ast.WalkStatus, error) {
	if _, err := next.Render(w, source, n, true, rc); err != nil {
		return ast.WalkStop, err
	}
	return next.Render(w, source, n, false, rc)
}
