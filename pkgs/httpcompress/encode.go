package httpcompress

import (
	"bytes"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/klauspost/compress/gzip"
	"github.com/klauspost/compress/zstd"
)

// Keep one encoder per format across garbage collections. Concurrent calls
// can still borrow additional encoders from the streaming writer pools.
var (
	idleZstd atomic.Pointer[zstd.Encoder]
	idleGzip atomic.Pointer[gzip.Writer]
)

// Encode compresses body with the given content coding. Handlers can store the
// result next to the plain body and write it when Encoding reports a match.
func Encode(encoding string, body []byte) ([]byte, error) {
	if encoding == "zstd" {
		zw := idleZstd.Swap(nil)
		if zw == nil {
			zw = zstdWriterPool.Get().(*zstd.Encoder)
		}
		encoded := zw.EncodeAll(body, nil)
		if !idleZstd.CompareAndSwap(nil, zw) {
			zstdWriterPool.Put(zw)
		}
		return encoded, nil
	}
	var buf bytes.Buffer
	buf.Grow(len(body) / 2)
	gw := idleGzip.Swap(nil)
	if gw == nil {
		gw = gzipWriterPool.Get().(*gzip.Writer)
	}
	gw.Reset(&buf)
	_, err := gw.Write(body)
	closeErr := gw.Close()
	gw.Reset(io.Discard)
	if !idleGzip.CompareAndSwap(nil, gw) {
		gzipWriterPool.Put(gw)
	}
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
	for w != nil {
		if cw, ok := w.(interface{ NegotiatedEncoding() string }); ok {
			return cw.NegotiatedEncoding()
		}
		unwrapper, ok := w.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			break
		}
		w = unwrapper.Unwrap()
	}
	return ""
}
