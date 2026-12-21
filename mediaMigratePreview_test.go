package main

import (
	"bytes"
	"image"
	"image/color"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func renderPreview(t *testing.T, img image.Image, maxCols, maxRows int) string {
	t.Helper()
	var out bytes.Buffer
	renderTerminalImagePreview(&out, img, maxCols, maxRows)
	return out.String()
}

func TestRenderTerminalImagePreview(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 2, 2))
	img.SetNRGBA(0, 0, color.NRGBA{R: 255, A: 255})
	img.SetNRGBA(1, 0, color.NRGBA{R: 255, A: 255})
	img.SetNRGBA(0, 1, color.NRGBA{B: 255, A: 255})
	img.SetNRGBA(1, 1, color.NRGBA{B: 255, A: 255})

	cell := "\x1b[38;2;255;0;0m\x1b[48;2;0;0;255m▀"
	require.Equal(t, strings.Repeat(cell, 2)+"\x1b[0m\n", renderPreview(t, img, 40, 20))
}

func TestRenderTerminalImagePreviewFitsGeometry(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 80, 40))

	out := renderPreview(t, img, 40, 20)

	assert.Equal(t, 10, strings.Count(out, "\n"))
	assert.Equal(t, 40*10, strings.Count(out, "▀"))
}

func TestRenderTerminalImagePreviewInvalidGeometry(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 2, 2))

	assert.Empty(t, renderPreview(t, img, 0, 20))
}

func BenchmarkRenderTerminalImagePreview(b *testing.B) {
	img := image.NewNRGBA(image.Rect(0, 0, 80, 40))
	for i := range img.Pix {
		img.Pix[i] = uint8(i)
	}
	var out bytes.Buffer
	b.ReportAllocs()
	for b.Loop() {
		out.Reset()
		renderTerminalImagePreview(&out, img, 40, 20)
	}
}
