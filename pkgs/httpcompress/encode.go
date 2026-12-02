package httpcompress

import (
	"bytes"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/klauspost/compress/gzip"
	"github.com/klauspost/compress/zstd"
)

// Encode compresses body with the given content coding. Handlers can store the
// result next to the plain body and write it when Encoding reports a match.
func Encode(encoding string, body []byte) ([]byte, error) {
	if encoding == "zstd" {
		zw := zstdWriterPool.Get().(*zstd.Encoder)
		defer zstdWriterPool.Put(zw)
		return zw.EncodeAll(body, nil), nil
	}
	var buf bytes.Buffer
	buf.Grow(len(body) / 2)
	gw := gzipWriterPool.Get().(*gzip.Writer)
	gw.Reset(&buf)
	_, err := gw.Write(body)
	closeErr := gw.Close()
	gw.Reset(io.Discard)
	gzipWriterPool.Put(gw)
	if err != nil {
		return nil, err
	}
	if closeErr != nil {
		return nil, closeErr
	}
	return buf.Bytes(), nil
}

// Compressible reports whether the middleware compresses this content type.
func Compressible(contentType string) bool {
	mediaType, _, _ := strings.Cut(contentType, ";")
	return slices.Contains(compressibleTypes, strings.ToLower(strings.TrimSpace(mediaType)))
}

// Encoding returns the content coding negotiated for this response, or "" when
// the response is not compressed. A handler that already holds an encoded body
// should write it with this encoding and set the corresponding Content-Encoding
// header before writing the response.
func Encoding(w http.ResponseWriter) string {
	if cw, ok := w.(interface{ NegotiatedEncoding() string }); ok {
		return cw.NegotiatedEncoding()
	}
	return ""
}
