package socialimage

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/image/font"
)

func testData() Data {
	return Data{
		Title:           "Discovering Blogs and Building a Faster, More Resilient GoBlog Website",
		Header:          "2026-12-14",
		BlogTitle:       "My Blog",
		Domain:          "example.com",
		BackgroundColor: DefaultBackground,
		TextColor:       DefaultTextColor,
		AccentColor:     DefaultAccentColor,
	}
}

func TestRender(t *testing.T) {
	b, err := Render(testData())
	require.NoError(t, err)

	cfg, err := png.DecodeConfig(bytes.NewReader(b))
	require.NoError(t, err)
	assert.Equal(t, Width, cfg.Width)
	assert.Equal(t, Height, cfg.Height)

	img, err := png.Decode(bytes.NewReader(b))
	require.NoError(t, err)
	paletted, ok := img.(*image.Paletted)
	require.True(t, ok)
	assert.LessOrEqual(t, len(paletted.Palette), PaletteSize)
	assert.Less(t, len(b), 9000)
}

func TestRenderChangesWithTitle(t *testing.T) {
	first, err := Render(testData())
	require.NoError(t, err)
	data := testData()
	data.Title = "A Completely Different Title"
	second, err := Render(data)
	require.NoError(t, err)
	assert.NotEqual(t, first, second)
}

func TestRenderCustomColors(t *testing.T) {
	data := testData()
	data.BackgroundColor = "#000000"
	data.TextColor = "#ffffff"
	data.AccentColor = "#ff0000"
	b, err := Render(data)
	require.NoError(t, err)
	img, err := png.Decode(bytes.NewReader(b))
	require.NoError(t, err)
	assert.Equal(t, color.RGBA{A: 255}, img.At(0, 0))
	assert.Equal(t, color.RGBA{R: 255, A: 255}, img.At(Width/2, 498))
	assert.Equal(t, color.RGBA{R: 255, G: 255, B: 255, A: 255}, img.(*image.Paletted).Palette[2])
}

func TestWrapTitle(t *testing.T) {
	r := renderers.Get().(*renderer)
	defer renderers.Put(r)
	assert.Equal(t, []string{"Hello world"}, wrapTitle(r.title, " Hello\n\tworld "))
	for _, title := range []string{strings.Repeat("Über ", 1000), strings.Repeat("界", 1000)} {
		lines := wrapTitle(r.title, title)
		require.Len(t, lines, maxTitleLines)
		assert.True(t, strings.HasSuffix(lines[maxTitleLines-1], "…"))
		for _, line := range lines {
			assert.True(t, utf8.ValidString(line))
			assert.LessOrEqual(t, font.MeasureString(r.title, line).Ceil(), contentWidth)
		}
	}
}

func BenchmarkRender(b *testing.B) {
	data := testData()
	benchmarkCard(b, data)
}

func BenchmarkShortCard(b *testing.B) {
	data := testData()
	data.Title = "Hello, GoBlog!"
	benchmarkCard(b, data)
}

func BenchmarkLongCard(b *testing.B) {
	data := testData()
	data.Title = strings.Repeat("Über ", 1000)
	benchmarkCard(b, data)
}

func benchmarkCard(b *testing.B, data Data) {
	_, _ = Render(data)
	b.ReportAllocs()
	var size int
	for b.Loop() {
		out, err := Render(data)
		if err != nil {
			b.Fatal(err)
		}
		size = len(out)
	}
	b.ReportMetric(float64(size), "image-B")
}

func TestParseHexColor(t *testing.T) {
	tests := []struct {
		in   string
		want color.RGBA
		ok   bool
	}{
		{"#2563eb", color.RGBA{R: 0x25, G: 0x63, B: 0xeb, A: 255}, true},
		{"2563eb", color.RGBA{R: 0x25, G: 0x63, B: 0xeb, A: 255}, true},
		{"#fff", color.RGBA{R: 0xff, G: 0xff, B: 0xff, A: 255}, true},
		{"#12345", color.RGBA{}, false},
		{"#gggggg", color.RGBA{}, false},
		{"", color.RGBA{}, false},
	}
	for _, tt := range tests {
		got, ok := parseHexColorOK(tt.in)
		assert.Equal(t, tt.ok, ok, tt.in)
		if tt.ok {
			assert.Equal(t, tt.want, got, tt.in)
		}
	}
}
