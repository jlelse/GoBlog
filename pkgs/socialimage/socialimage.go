// Package socialimage renders compact palette PNG social images.
package socialimage

import (
	"bytes"
	_ "embed"
	"encoding/binary"
	"encoding/hex"
	"hash/crc32"
	"image"
	"image/color"
	"io"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/klauspost/compress/zlib"
	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

const (
	Width  = 1200
	Height = 630

	// Bump when rendering output changes.
	Version = "v6"

	DefaultBackground  = "#fafaf9"
	DefaultTextColor   = "#1a1a1a"
	DefaultAccentColor = "#2563eb"

	margin        = 84
	contentWidth  = Width - 2*margin
	maxTitleLines = 4
	lineHeight    = 78
	dividerY      = 498
	stride        = 1 + Width/4 // PNG filter byte, then four palette indices per byte

	PaletteSize = 4
)

type Data struct {
	Title, Header, BlogTitle, Domain        string
	BackgroundColor, TextColor, AccentColor string
}

//go:embed fonts/Inter-Regular.ttf
var interRegularTTF []byte

//go:embed fonts/Inter-Bold.ttf
var interBoldTTF []byte

type renderer struct {
	title, header, footer, small font.Face
	rows                         [Height * stride]byte
	zw                           *zlib.Writer
	buf                          bytes.Buffer
}

func parseFont(data []byte) *opentype.Font {
	f, err := opentype.Parse(data)
	if err != nil {
		panic(err)
	}
	return f
}

func newFace(f *opentype.Font, size float64) font.Face {
	face, err := opentype.NewFace(f, &opentype.FaceOptions{Size: size, DPI: 72, Hinting: font.HintingFull})
	if err != nil {
		panic(err)
	}
	return face
}

var loadFonts = sync.OnceValues(func() (*opentype.Font, *opentype.Font) {
	return parseFont(interBoldTTF), parseFont(interRegularTTF)
})

var renderers = sync.Pool{New: func() any {
	bold, regular := loadFonts()
	zw, err := zlib.NewWriterLevel(io.Discard, 6)
	if err != nil {
		panic(err)
	}
	return &renderer{
		title:  newFace(bold, 64),
		header: newFace(regular, 26),
		footer: newFace(bold, 28),
		small:  newFace(regular, 22),
		zw:     zw,
	}
}}

// Render returns a 2-bit indexed PNG.
func Render(data Data) ([]byte, error) {
	r := renderers.Get().(*renderer)
	defer renderers.Put(r)
	r.drawPost(data)
	rows := r.rows[dividerY*stride:]
	key := footerKey{data.BlogTitle, data.Domain}
	if !footers.load(key, rows) {
		r.drawFooter(key)
		footers.store(key, rows)
	}
	return r.encodePNG(data)
}

func (r *renderer) drawPost(data Data) {
	clear(r.rows[:dividerY*stride])
	lines := wrapTitle(r.title, data.Title)
	offset := (maxTitleLines - len(lines)) * lineHeight / 2
	r.drawText(r.header, fitText(r.header, data.Header, contentWidth), margin, 108+offset)
	for i, line := range lines {
		r.drawText(r.title, line, margin, 192+offset+i*lineHeight)
	}
}

// Footer rows contain palette indices, so they can be reused across color schemes.
type footerKey struct {
	blog, domain string
}

type footerCache struct {
	mu      sync.RWMutex
	entries [16]struct {
		key  footerKey
		rows []byte
	}
	next int
}

var footers footerCache

func (c *footerCache) load(key footerKey, rows []byte) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	for _, entry := range c.entries {
		if entry.rows != nil && entry.key == key {
			copy(rows, entry.rows)
			return true
		}
	}
	return false
}

func (c *footerCache) store(key footerKey, rows []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, entry := range c.entries {
		if entry.rows != nil && entry.key == key {
			return
		}
	}
	entry := &c.entries[c.next]
	entry.key = footerKey{strings.Clone(key.blog), strings.Clone(key.domain)}
	entry.rows = append(entry.rows[:0], rows...)
	c.next = (c.next + 1) % len(c.entries)
}

func (r *renderer) drawFooter(key footerKey) {
	clear(r.rows[dividerY*stride:])
	for y := dividerY; y < dividerY+2; y++ {
		start := y*stride + 1 + margin/4
		for i := range contentWidth / 4 {
			r.rows[start+i] = 0xff // four accent pixels
		}
	}
	label := fitText(r.small, key.domain, contentWidth/2)
	x := Width - margin - font.MeasureString(r.small, label).Ceil()
	r.drawText(r.small, label, x, 564)
	r.drawText(r.footer, fitText(r.footer, key.blog, x-40-margin), margin, 564)
}

func (r *renderer) drawText(face font.Face, text string, x, y int) {
	dot := fixed.P(x, y)
	var prev rune
	for i, ch := range text {
		if i > 0 {
			dot.X += face.Kern(prev, ch)
		}
		rect, mask, origin, advance, _ := face.Glyph(dot, ch)
		dot.X += advance
		prev = ch
		if rect.Empty() {
			continue
		}
		// OpenType returns alpha masks. Quantize only the glyph pixels, directly
		// into unfiltered PNG rows, preserving neighboring pixels.
		alpha := mask.(*image.Alpha)
		clip := rect.Intersect(image.Rect(0, 0, Width, Height))
		for y := clip.Min.Y; y < clip.Max.Y; y++ {
			start := alpha.PixOffset(origin.X+clip.Min.X-rect.Min.X, origin.Y+y-rect.Min.Y)
			for j, a := range alpha.Pix[start : start+clip.Dx()] {
				if a < 64 {
					continue
				}
				index := byte(1)
				if a >= 192 {
					index = 2
				}
				x := clip.Min.X + j
				p := &r.rows[y*stride+1+x/4]
				shift := 6 - 2*(x&3)
				*p = (*p &^ (3 << shift)) | index<<shift
			}
		}
	}
}

// prefix returns the longest fitting prefix without measuring the unused tail.
func prefix(face font.Face, text string, width int) string {
	var prev rune
	var x fixed.Int26_6
	for i, ch := range text {
		if i > 0 {
			x += face.Kern(prev, ch)
		}
		advance, _ := face.GlyphAdvance(ch)
		x += advance
		if x.Ceil() > width {
			return text[:i]
		}
		prev = ch
	}
	return text
}

func fitText(face font.Face, text string, width int) string {
	if s := prefix(face, text, width); len(s) < len(text) {
		return strings.TrimSpace(prefix(face, s, width-font.MeasureString(face, "…").Ceil())) + "…"
	}
	return text
}

func wrapTitle(face font.Face, title string) []string {
	// Bound layout work even for long runs of zero-width characters.
	if len(title) > 1024 {
		end := 1024
		for end > 0 && !utf8.RuneStart(title[end]) {
			end--
		}
		title = title[:end] + "…"
	}
	text := strings.Join(strings.Fields(title), " ")
	lines := make([]string, 0, maxTitleLines)
	for len(lines) < maxTitleLines-1 {
		line := prefix(face, text, contentWidth)
		if len(line) == len(text) {
			return append(lines, text)
		}
		if text[len(line)] != ' ' {
			if space := strings.LastIndexByte(line, ' '); space > 0 {
				line = line[:space]
			}
		}
		lines = append(lines, strings.TrimSpace(line))
		text = strings.TrimLeft(text[len(line):], " ")
	}
	return append(lines, fitText(face, text, contentWidth))
}

func parseHexColorOK(s string) (color.RGBA, bool) {
	s = strings.TrimPrefix(strings.TrimSpace(s), "#")
	if len(s) == 3 {
		s = string([]byte{s[0], s[0], s[1], s[1], s[2], s[2]})
	}
	var rgb [3]byte
	if len(s) != 6 {
		return color.RGBA{}, false
	}
	_, err := hex.Decode(rgb[:], []byte(s))
	return color.RGBA{R: rgb[0], G: rgb[1], B: rgb[2], A: 255}, err == nil
}

func parseColor(s, fallback string) color.RGBA {
	if c, ok := parseHexColorOK(s); ok {
		return c
	}
	c, _ := parseHexColorOK(fallback)
	return c
}

func palette(data Data) [PaletteSize * 3]byte {
	bg := parseColor(data.BackgroundColor, DefaultBackground)
	text := parseColor(data.TextColor, DefaultTextColor)
	accent := parseColor(data.AccentColor, DefaultAccentColor)
	mid := func(a, b byte) byte {
		return byte((uint16(a) + uint16(b)) / 2) //nolint:gosec // average of two bytes fits a byte
	}
	return [PaletteSize * 3]byte{
		bg.R, bg.G, bg.B,
		mid(bg.R, text.R), mid(bg.G, text.G), mid(bg.B, text.B),
		text.R, text.G, text.B,
		accent.R, accent.G, accent.B,
	}
}

func (r *renderer) encodePNG(data Data) ([]byte, error) {
	r.buf.Reset()
	r.zw.Reset(&r.buf)
	if _, err := r.zw.Write(r.rows[:]); err != nil {
		return nil, err
	}
	if err := r.zw.Close(); err != nil {
		return nil, err
	}
	var header [13]byte
	binary.BigEndian.PutUint32(header[:4], Width)
	binary.BigEndian.PutUint32(header[4:8], Height)
	header[8], header[9] = 2, 3 // 2-bit indexed color
	colors := palette(data)
	const signature = "\x89PNG\r\n\x1a\n"
	out := make([]byte, 0, len(signature)+4*12+len(header)+len(colors)+r.buf.Len())
	out = append(out, signature...)
	out = appendChunk(out, "IHDR", header[:])
	out = appendChunk(out, "PLTE", colors[:])
	out = appendChunk(out, "IDAT", r.buf.Bytes())
	return appendChunk(out, "IEND", nil), nil
}

func appendChunk(out []byte, kind string, data []byte) []byte {
	out = binary.BigEndian.AppendUint32(out, uint32(len(data))) //nolint:gosec // bounded by fixed image size
	start := len(out)
	out = append(out, kind...)
	out = append(out, data...)
	return binary.BigEndian.AppendUint32(out, crc32.ChecksumIEEE(out[start:]))
}
