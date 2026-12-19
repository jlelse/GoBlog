package main

import (
	"bytes"
	"image"
	"image/color"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWriteTerminalImagePreview(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 2, 2))
	img.SetNRGBA(0, 0, color.NRGBA{R: 255, A: 255})
	img.SetNRGBA(1, 0, color.NRGBA{R: 255, A: 255})
	img.SetNRGBA(0, 1, color.NRGBA{B: 255, A: 255})
	img.SetNRGBA(1, 1, color.NRGBA{B: 255, A: 255})

	var out bytes.Buffer
	require.NoError(t, writeTerminalImagePreview(&out, img, 40, 20))

	cell := "\x1b[38;2;255;0;0m\x1b[48;2;0;0;255m▀"
	assert.Equal(t, strings.Repeat(cell, 2)+"\x1b[0m\n", out.String())
}

func TestWriteTerminalImagePreviewFitsGeometry(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 80, 40))

	var out bytes.Buffer
	require.NoError(t, writeTerminalImagePreview(&out, img, 40, 20))

	assert.Equal(t, 10, strings.Count(out.String(), "\n"))
	assert.Equal(t, 40*10, strings.Count(out.String(), "▀"))
}

func TestWriteTerminalImagePreviewInvalidGeometry(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 2, 2))

	var out bytes.Buffer
	require.NoError(t, writeTerminalImagePreview(&out, img, 0, 20))
	assert.Empty(t, out.String())
}

func BenchmarkWriteTerminalImagePreview(b *testing.B) {
	img := image.NewNRGBA(image.Rect(0, 0, 80, 40))
	for i := range img.Pix {
		img.Pix[i] = uint8(i)
	}
	b.ReportAllocs()
	for b.Loop() {
		if err := writeTerminalImagePreview(io.Discard, img, 40, 20); err != nil {
			b.Fatal(err)
		}
	}
}
