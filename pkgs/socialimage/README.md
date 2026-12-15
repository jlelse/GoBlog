# socialimage

`socialimage` renders a 1200 × 630 title card as a four-color PNG in pure Go.
It draws Inter glyphs directly into the packed bytes that PNG expects. This
avoids allocating an RGBA canvas, finding the nearest palette color for every
pixel, and repacking the result before compression.

## Usage

```go
import "go.goblog.app/app/pkgs/socialimage"

func card() ([]byte, error) {
    return socialimage.Render(socialimage.Data{
        Title:     "Discovering Blogs and Building a Faster, More Resilient GoBlog Website",
        Header:    "2026-12-14",
        BlogTitle: "My Blog",
        Domain:    "example.com",
    })
}
```

`Render` accepts plain text and returns a complete PNG. The caller owns the
returned byte slice and can retain it across subsequent renders. Calls may run
concurrently. The package does no network or filesystem I/O.

`BackgroundColor`, `TextColor`, and `AccentColor` accept three or six hex
digits with an optional `#`. Empty or invalid values fall back to the defaults
below, independently for each field.

## Layout and typography

The [embedded Inter fonts](fonts/README.md) are parsed once, on first use.
Each renderer has four OpenType faces with full hinting at 72 DPI:

| Field | Face | Size | Placement |
| --- | --- | ---: | --- |
| `Header` | Regular | 26 px | Above the title; GoBlog supplies the publication date |
| `Title` | Bold | 64 px | Up to four lines, 78 px between baselines |
| `BlogTitle` | Bold | 28 px | Bottom left |
| `Domain` | Regular | 22 px | Bottom right, up to half the content width |

The 84 px side margins leave 1,032 px for text. For each unused title line,
the header and title move down by half a line. The divider and footer stay fixed.

`wrapTitle` caps input at a UTF-8 boundary within the first 1,024 bytes before
collapsing whitespace. This bounds layout work even for zero-width characters.
`prefix` accumulates glyph advances and pair kerning until the next rune would
exceed the available width. Wrapping prefers spaces but can split a long word.
`fitText` reserves room for an ellipsis when the final line or a single-line
field overflows. Layout is rune-based, with no fallback font or complex-script
shaping.

## From glyph masks to PNG rows

The palette has exactly four entries, so each pixel needs two bits. The index
assignments are shared by `palette`, `drawText`, and the divider drawing code
in [`socialimage.go`](socialimage.go).

| Bits | Default RGB | Use |
| --- | --- | --- |
| `00` | `#fafaf9` | Background |
| `01` | `#8a8a89` | Antialiased edges: average of background and text per channel, rounded down |
| `10` | `#1a1a1a` | Solid text |
| `11` | `#2563eb` | Divider |

`font.Face.Glyph` supplies a bounding rectangle and an alpha mask. `drawText`
clips the rectangle to the canvas and reads only the covered region. Alpha
values below 64 leave the destination untouched, 64–191 select the midtone,
and 192–255 select solid text. One intermediate shade softens the edges while
keeping the image within PNG's 2-bit palette limit.

PNG stores the leftmost pixel in the most significant bits of each byte.
Each row starts with a filter byte, so the byte and bit positions for `(x, y)`
are:

```go
offset := y*stride + 1 + x/4
shift := 6 - 2*(x&3)
rows[offset] = (rows[offset] &^ (3 << shift)) | index<<shift
```

The mask clears only the two bits being replaced. For example, four pixels
with indices `0, 1, 2, 0` become `00 01 10 00`, or `0x18`.

Two details make large uniform regions inexpensive:

- `clear(r.rows[:])` sets every pixel to the background and every row filter
  to `0` (None). Long runs of zero bytes compress well.
- Each `0xff` writes four divider pixels at once. The current width and side
  margins are multiples of four, so both ends align with byte boundaries.
  If those dimensions change, revisit the stride and divider alignment.

The row buffer occupies `630 × (1 + 1200/4) = 189,630` bytes, compared with
3,024,000 bytes for the RGBA pixels alone. Neither figure includes the fonts,
glyph masks, compressor, or output buffers.

## Encoding and memory reuse

`encodePNG` passes all rows to `github.com/klauspost/compress/zlib` in one
write. Level 6 balances size and CPU time. In an encoder-only comparison on
the same card, level 9 reduced the PNG from 7,570 to 7,203 bytes but increased
encoding time from 0.36 to 5.37 ms.

The encoder writes the PNG signature followed by four chunks:

| Chunk | Contents |
| --- | --- |
| `IHDR` | Dimensions, bit depth 2, indexed color type 3, no interlacing |
| `PLTE` | Four RGB triples, 12 bytes total |
| `IDAT` | One zlib stream containing the packed scanlines |
| `IEND` | Empty end marker |

Each chunk has a big-endian length and a CRC-32 over its type and payload.
The signature, chunk framing, header, and palette add **81 bytes** to the
compressed stream. Changing only the colors changes `PLTE` and its CRC, not
the compressed pixels.

`sync.OnceValues` shares the parsed fonts. A `sync.Pool` lends each active
render its own font faces, row buffer, zlib writer, and compression buffer.
The final PNG is assembled in a separate, exactly sized slice so returning the
renderer to the pool cannot overwrite a caller's image. The pool may discard
idle renderers during garbage collection; it does not cache finished cards.

## GoBlog integration and versioning

GoBlog keeps the [existing photo selection](../../uiComponents.go). When
`socialImages.enabled` is true, published public and unlisted articles without
a photo in the configured parameter (default `images`) get a generated preview
URL. Inline Markdown and HTML images do not participate in that decision.

The [HTTP handler](../../socialImage.go) hashes `Version` and the input fields
to build a URL at `<post path>.png?v=<hash>`. Rendering the page only computes
the URL. Image requests resolve the post and eligibility before the response
cache middleware handles caching, ETags, headers, and CDN markers. The version
query is part of the cache key, and matching public versions get immutable
cache headers.

**Bump `Version` whenever the same input can produce different PNG bytes.**
Public cards use immutable URLs, so changes to the layout, fonts, default
colors, or encoding need a new cache key.

## Tests and benchmarks

Run from the repository root:

```sh
go test -tags=linux,libsqlite3,sqlite_fts5,gomailnotpl ./pkgs/socialimage
go test -tags=linux,libsqlite3,sqlite_fts5,gomailnotpl -run '^TestSocialImage' .
go test -tags=linux,libsqlite3,sqlite_fts5,gomailnotpl -run '^$' -bench . -benchmem -count=3 ./pkgs/socialimage
```

The [package tests](socialimage_test.go) decode the output with Go's standard
`image/png` decoder. The benchmarks warm up the renderer and then measure
complete renders, including layout, rasterization, compression, and output
allocation. `image-B` is the encoded file size; `B/op` is heap allocation per
render. Neither measures peak process memory.

Example medians from three runs on Linux/amd64, Intel Core i5-1245U, Go 1.27.5:

| Benchmark | Time per render | PNG bytes | Allocations per render |
| --- | ---: | ---: | ---: |
| `BenchmarkShortCard` | 0.40 ms | 2,838 | 4 |
| `BenchmarkRender` | 0.81 ms | 7,626 | 4 |
| `BenchmarkLongCard` | 0.82 ms | 3,384 | 9 |

The long-title case repeats the same word 1,000 times. It exercises truncation
but compresses unusually well. Use the representative title in `BenchmarkRender`
when comparing typical file sizes.
