// Package httpcompress provides HTTP response compression middleware.
package httpcompress

import (
	"bufio"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"unsafe"

	"github.com/klauspost/compress/gzip"
	"github.com/klauspost/compress/zstd"
	"go.goblog.app/app/pkgs/contenttype"
)

var (
	zstdWriterPool = sync.Pool{
		New: func() any {
			w, _ := zstd.NewWriter(nil, zstd.WithEncoderConcurrency(1))
			return w
		},
	}
	gzipWriterPool = sync.Pool{
		New: func() any {
			w, _ := gzip.NewWriterLevel(nil, gzip.DefaultCompression)
			return w
		},
	}
	compressWriterPool = sync.Pool{
		New: func() any {
			return &compressWriter{}
		},
	}
	copyBufferPool = sync.Pool{
		New: func() any {
			buf := make([]byte, 32<<10)
			return &buf
		},
	}
	// Global list of compressible content types
	compressibleTypes = []string{
		contenttype.AS,
		contenttype.ATOM,
		contenttype.CSS,
		contenttype.HTML,
		contenttype.JS,
		"application/javascript",
		contenttype.JSON,
		contenttype.JSONFeed,
		contenttype.LDJSON,
		contenttype.RSS,
		contenttype.Text,
		contenttype.XML,
		"application/opensearchdescription+xml",
		"application/jrd+json",
		"application/xrd+xml",
	}
)

// CompressMiddleware returns HTTP middleware that compresses responses. Handlers
// that already hold an encoded body can avoid recompression by writing it with
// the encoding returned by Encoding.
func CompressMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Add("Vary", "Accept-Encoding")
		encoding := preferredEncoding(r.Header.Values("Accept-Encoding"))
		if encoding == "" || r.Header.Get("Range") != "" {
			next.ServeHTTP(w, r)
			return
		}

		cw := compressWriterPool.Get().(*compressWriter)
		cw.ResponseWriter = w
		cw.encoding = encoding
		cw.head = r.Method == http.MethodHead
		defer func() {
			_ = cw.Close()
			*cw = compressWriter{}
			compressWriterPool.Put(cw)
		}()
		next.ServeHTTP(cw, r)
	})
}

func preferredEncoding(values []string) string {
	gzipQ, zstdQ := -1.0, -1.0
	var identityQ, wildcardQ float64
	for _, value := range values {
		for token := range strings.SplitSeq(value, ",") {
			name, params, hasParams := strings.Cut(strings.TrimSpace(token), ";")
			q := 1.0
			if hasParams {
				k, v, ok := strings.Cut(strings.TrimSpace(params), "=")
				var err error
				q, err = strconv.ParseFloat(v, 64)
				if !ok || !strings.EqualFold(k, "q") || err != nil || !(q >= 0 && q <= 1) {
					continue
				}
			}
			switch strings.ToLower(strings.TrimSpace(name)) {
			case "gzip":
				gzipQ = q
			case "zstd":
				zstdQ = q
			case "identity":
				identityQ = q
			case "*":
				wildcardQ = q
			}
		}
	}
	if zstdQ < 0 {
		zstdQ = wildcardQ
	}
	if gzipQ < 0 {
		gzipQ = wildcardQ
	}
	if zstdQ > 0 && zstdQ >= gzipQ && zstdQ >= identityQ {
		return "zstd"
	}
	if gzipQ > 0 && gzipQ >= identityQ {
		return "gzip"
	}
	return ""
}

type compressWriter struct {
	http.ResponseWriter
	encoding            string
	writer              io.Writer
	headerWritten, head bool
	uncompressed        bool
}

// NegotiatedEncoding implements the interface used by Encoding.
func (cw *compressWriter) NegotiatedEncoding() string {
	return cw.encoding
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (cw *compressWriter) Unwrap() http.ResponseWriter {
	return cw.ResponseWriter
}

func canCompress(header http.Header, status int) bool {
	switch status {
	case http.StatusNoContent, http.StatusResetContent, http.StatusNotModified, http.StatusPartialContent:
		return false
	}
	if header.Get("Content-Encoding") != "" || header.Get("Content-Range") != "" {
		return false
	}
	return Compressible(header.Get("Content-Type"))
}

func (cw *compressWriter) WriteHeader(statusCode int) {
	if cw.headerWritten {
		return
	}
	if statusCode >= 100 && statusCode < 200 {
		cw.ResponseWriter.WriteHeader(statusCode)
		return
	}
	header := cw.Header()
	if !canCompress(header, statusCode) {
		cw.writer = cw.ResponseWriter
		cw.uncompressed = true
	} else {
		header.Set("Content-Encoding", cw.encoding)
		header.Del("Content-Length")
		if tag := header.Get("ETag"); strings.HasPrefix(tag, `"`) {
			header.Set("ETag", "W/"+tag)
		}
		if cw.head {
			cw.writer = io.Discard
		}
	}

	cw.ResponseWriter.WriteHeader(statusCode)
	cw.headerWritten = true
}

func (cw *compressWriter) Write(p []byte) (int, error) {
	if !cw.headerWritten {
		cw.WriteHeader(http.StatusOK)
	}
	if cw.writer == nil {
		cw.startStream()
	}
	return cw.writer.Write(p)
}

func (cw *compressWriter) WriteString(s string) (int, error) {
	if !cw.headerWritten {
		cw.WriteHeader(http.StatusOK)
	}
	if cw.writer == nil {
		cw.startStream()
	}
	if sw, ok := cw.writer.(io.StringWriter); ok {
		return sw.WriteString(s)
	}
	// The read-only view relies on Write not retaining p (the io.Writer contract)
	// and on gzip.Writer/zstd.Encoder copying input synchronously, avoiding []byte(s).
	return cw.writer.Write(unsafe.Slice(unsafe.StringData(s), len(s)))
}

func (cw *compressWriter) ReadFrom(src io.Reader) (int64, error) {
	if cw.headerWritten {
		if cw.uncompressed {
			if rf, ok := cw.ResponseWriter.(io.ReaderFrom); ok {
				return rf.ReadFrom(src)
			}
		}
		return cw.copyReadFrom(src)
	}
	if !canCompress(cw.Header(), http.StatusOK) {
		if rf, ok := cw.ResponseWriter.(io.ReaderFrom); ok {
			n, err := rf.ReadFrom(src)
			if n > 0 || errors.Is(err, http.ErrContentLength) || errors.Is(err, http.ErrBodyNotAllowed) {
				cw.writer = cw.ResponseWriter
				cw.headerWritten = true
				cw.uncompressed = true
			}
			return n, err
		}
	}
	return cw.copyReadFrom(src)
}

func (cw *compressWriter) copyReadFrom(src io.Reader) (int64, error) {
	buf := copyBufferPool.Get().(*[]byte)
	defer copyBufferPool.Put(buf)
	b := *buf
	var written int64
	for {
		nr, readErr := src.Read(b)
		if nr > 0 {
			nw, writeErr := cw.Write(b[:nr])
			if nw > 0 {
				written += int64(nw)
			}
			if writeErr != nil {
				return written, writeErr
			}
			if nr != nw {
				return written, io.ErrShortWrite
			}
		}
		if readErr != nil {
			if readErr == io.EOF {
				return written, nil
			}
			return written, readErr
		}
	}
}

func (cw *compressWriter) startStream() {
	if cw.encoding == "zstd" {
		zw := zstdWriterPool.Get().(*zstd.Encoder)
		zw.Reset(cw.ResponseWriter)
		cw.writer = zw
	} else {
		gw := gzipWriterPool.Get().(*gzip.Writer)
		gw.Reset(cw.ResponseWriter)
		cw.writer = gw
	}
}

func (cw *compressWriter) Close() (err error) {
	if cw.headerWritten && cw.writer == nil {
		cw.startStream()
	}
	if cw.writer != nil {
		if zw, ok := cw.writer.(*zstd.Encoder); ok {
			err = zw.Close()
			zw.Reset(nil)
			zstdWriterPool.Put(zw)
		} else if gw, ok := cw.writer.(*gzip.Writer); ok {
			err = gw.Close()
			gw.Reset(nil)
			gzipWriterPool.Put(gw)
		}
		cw.writer = nil
	}
	return err
}

// Flush implements the http.Flusher interface.
func (cw *compressWriter) Flush() {
	f, ok := cw.ResponseWriter.(http.Flusher)
	if !ok {
		return
	}
	if !cw.headerWritten {
		cw.WriteHeader(http.StatusOK)
	}
	if cw.writer == nil {
		cw.startStream()
	}
	if flusher, ok := cw.writer.(interface{ Flush() error }); ok {
		_ = flusher.Flush()
	}
	f.Flush()
}

// Hijack implements the http.Hijacker interface.
func (cw *compressWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if hj, ok := cw.ResponseWriter.(http.Hijacker); ok {
		return hj.Hijack()
	}
	return nil, nil, http.ErrNotSupported
}
