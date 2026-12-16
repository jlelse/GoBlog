package httpcompress

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/klauspost/compress/gzip"
	"github.com/klauspost/compress/zstd"
)

func BenchmarkEncodeCacheEntry(b *testing.B) {
	body := bytes.Repeat([]byte("<p>A post with a <a href=\"/\">link</a></p>\n"), 500)
	for _, mode := range []string{"warm", "afterGC"} {
		b.Run(mode, func(b *testing.B) {
			for b.Loop() {
				if mode == "afterGC" {
					b.StopTimer()
					runtime.GC()
					runtime.GC()
					b.StartTimer()
				}
				for _, encoding := range []string{"gzip", "zstd"} {
					if _, err := Encode(encoding, body); err != nil {
						b.Fatal(err)
					}
				}
			}
		})
	}
}

func TestCompressMiddleware(t *testing.T) {
	tests := []struct {
		name           string
		acceptEncoding string
		contentType    string
		body           string
		shouldEncode   bool
	}{
		{
			name:           "No compression",
			acceptEncoding: "",
			contentType:    "text/plain",
			body:           "Hello, World!",
			shouldEncode:   false,
		},
		{
			name:           "Gzip compression",
			acceptEncoding: "gzip",
			contentType:    "text/html",
			body:           "<html><body>Hello, World!</body></html>",
			shouldEncode:   true,
		},
		{
			name:           "Zstd compression",
			acceptEncoding: "zstd",
			contentType:    "application/json",
			body:           `{"message": "Hello, World!"}`,
			shouldEncode:   true,
		},
		{
			name:           "Non-compressible content type",
			acceptEncoding: "gzip,zstd",
			contentType:    "image/jpeg",
			body:           "binary data",
			shouldEncode:   false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", tt.contentType)
				w.WriteHeader(http.StatusOK)
				w.Write([]byte(tt.body))
			})

			compressHandler := CompressMiddleware(handler)

			req := httptest.NewRequest("GET", "http://example.com", nil)
			req.Header.Set("Accept-Encoding", tt.acceptEncoding)
			rec := httptest.NewRecorder()

			compressHandler.ServeHTTP(rec, req)

			resp := rec.Result()
			body, _ := io.ReadAll(resp.Body)

			if resp.StatusCode != http.StatusOK {
				t.Errorf("Expected status %d, got %d", http.StatusOK, resp.StatusCode)
			}

			decompressedBody, err := decompressBody(body, resp.Header.Get("Content-Encoding"))
			if err != nil {
				t.Fatalf("Failed to decompress body: %v", err)
			}

			if string(decompressedBody) != tt.body {
				t.Errorf("Response body doesn't match. Expected %q, got %q", tt.body, string(decompressedBody))
			}

			contentEncoding := resp.Header.Get("Content-Encoding")
			if tt.shouldEncode {
				if contentEncoding == "" {
					t.Errorf("Expected Content-Encoding header to be set for compressible content")
				}
				if resp.Header.Get("Vary") != "Accept-Encoding" {
					t.Errorf("Expected Vary header to be set")
				}
			} else if contentEncoding != "" {
				t.Errorf("Content-Encoding header should not be set for non-compressible content")
			}
		})
	}
}

func TestConcurrentEncode(t *testing.T) {
	for i := range 8 {
		t.Run(strconv.Itoa(i), func(t *testing.T) {
			t.Parallel()
			body := bytes.Repeat([]byte(t.Name()), 1000)
			for _, enc := range []string{"gzip", "zstd"} {
				encoded, err := Encode(enc, body)
				if err != nil {
					t.Fatal(err)
				}
				got, err := decompressBody(encoded, enc)
				if err != nil || !bytes.Equal(got, body) {
					t.Fatalf("%s: invalid encoded response: %v", enc, err)
				}
			}
		})
	}
}

func TestPreencodedResponse(t *testing.T) {
	for _, enc := range []string{"gzip", "zstd"} {
		body := strings.Repeat("first", 200)
		encoded, err := Encode(enc, []byte(body))
		if err != nil {
			t.Fatal(err)
		}
		h := CompressMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/plain")
			w.Header().Set("Content-Encoding", Encoding(w))
			w.Header().Set("Content-Length", strconv.Itoa(len(encoded)))
			w.WriteHeader(http.StatusOK)
			w.Write(encoded)
		}))
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Header.Set("Accept-Encoding", enc)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Header().Get("Content-Encoding") != enc {
			t.Fatalf("%s: wrong Content-Encoding %q", enc, rec.Header().Get("Content-Encoding"))
		}
		if rec.Body.String() != string(encoded) {
			t.Fatalf("%s: body was re-encoded", enc)
		}
		if rec.Header().Get("Vary") != "Accept-Encoding" {
			t.Fatalf("%s: missing Vary", enc)
		}
		got, err := decompressBody(rec.Body.Bytes(), enc)
		if err != nil || string(got) != body {
			t.Fatalf("%s: invalid encoded response: %v", enc, err)
		}
	}
}

func TestEncodingSelection(t *testing.T) {
	for input, want := range map[string]string{
		"gzip, zstd": "zstd", "ZSTD;q=0, Gzip": "gzip",
		"gzip;q=0.8, zstd;q=0.2": "gzip", "gzip;q=0": "",
		"notgzip": "", "*;q=1, zstd;q=0": "gzip", "identity, gzip;q=0.2": "",
	} {
		if got := preferredEncoding([]string{input}); got != want {
			t.Errorf("%s: got %q, want %q", input, got, want)
		}
	}
}

func TestSkipCompression(t *testing.T) {
	for _, tc := range []struct {
		method, existing, byteRange string
		status                      int
	}{
		{"GET", "br", "", 200}, {"GET", "", "bytes=0-9", 206},
		{"GET", "", "", 304}, {"GET", "", "", 204}, {"HEAD", "", "", 200},
	} {
		req := httptest.NewRequest(tc.method, "/", nil)
		req.Header.Set("Accept-Encoding", "gzip")
		req.Header.Set("Range", tc.byteRange)
		rec := httptest.NewRecorder()
		CompressMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			w.Header().Set("Content-Encoding", tc.existing)
			w.WriteHeader(tc.status)
		})).ServeHTTP(rec, req)
		want := tc.existing
		if tc.method == "HEAD" {
			want = "gzip"
		}
		if rec.Body.Len() != 0 || rec.Header().Get("Content-Encoding") != want {
			t.Fatalf("%+v: unexpected body or Content-Encoding", tc)
		}
	}
}

func TestCompressible(t *testing.T) {
	for contentType, want := range map[string]bool{
		"text/html": true, "text/html; charset=utf-8": true, "TEXT/CSS": true,
		"image/png": false, "text/event-stream": false,
	} {
		if got := Compressible(contentType); got != want {
			t.Errorf("%s: got %v, want %v", contentType, got, want)
		}
	}
}

func TestCompressWriterFlushBeforeWrite(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.(http.Flusher).Flush()
		_, _ = w.Write([]byte("data: hello\n\n"))
	})
	req := httptest.NewRequest(http.MethodGet, "http://example.com", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rec := httptest.NewRecorder()

	CompressMiddleware(handler).ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Errorf("Expected status %d, got %d", http.StatusOK, rec.Code)
	}
	if body := rec.Body.String(); body != "data: hello\n\n" {
		t.Errorf("Unexpected body %q", body)
	}
}

func decompressBody(body []byte, encoding string) ([]byte, error) {
	switch encoding {
	case "gzip":
		reader, err := gzip.NewReader(bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		defer reader.Close()
		return io.ReadAll(reader)
	case "zstd":
		reader, err := zstd.NewReader(bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		defer reader.Close()
		return io.ReadAll(reader)
	default:
		return body, nil
	}
}

type unwrappingWriter struct {
	http.ResponseWriter
}

func (w *unwrappingWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func TestEncodingThroughUnwrap(t *testing.T) {
	var got string
	handler := CompressMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = Encoding(&unwrappingWriter{&unwrappingWriter{w}})
		w.WriteHeader(http.StatusNoContent)
	}))
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	handler.ServeHTTP(httptest.NewRecorder(), req)
	if got != "gzip" {
		t.Fatalf("Encoding(w) = %q, want gzip", got)
	}
}

func TestCompressWriterWriteString(t *testing.T) {
	tests := []struct {
		name           string
		method         string
		acceptEncoding string
		contentType    string
		body           string
		shouldEncode   bool
		wantBody       string
	}{
		{
			name:           "uncompressed",
			method:         http.MethodGet,
			acceptEncoding: "gzip",
			contentType:    "image/png",
			body:           "plain body",
			wantBody:       "plain body",
		},
		{
			name:           "gzip",
			method:         http.MethodGet,
			acceptEncoding: "gzip",
			contentType:    "text/html",
			body:           "<html>hello write string</html>",
			shouldEncode:   true,
			wantBody:       "<html>hello write string</html>",
		},
		{
			name:           "zstd",
			method:         http.MethodGet,
			acceptEncoding: "zstd",
			contentType:    "text/html",
			body:           "<html>hello zstd string</html>",
			shouldEncode:   true,
			wantBody:       "<html>hello zstd string</html>",
		},
		{
			name:           "head",
			method:         http.MethodHead,
			acceptEncoding: "gzip",
			contentType:    "text/html",
			body:           "<html>head</html>",
			shouldEncode:   true,
			wantBody:       "",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var wrote int
			var writeErr error
			var stringWriter bool
			handler := CompressMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", tt.contentType)
				sw, ok := w.(io.StringWriter)
				stringWriter = ok
				if !ok {
					return
				}
				wrote, writeErr = sw.WriteString(tt.body)
			}))
			req := httptest.NewRequest(tt.method, "/", nil)
			req.Header.Set("Accept-Encoding", tt.acceptEncoding)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)

			if !stringWriter {
				t.Fatal("compressWriter does not implement io.StringWriter")
			}
			if writeErr != nil {
				t.Fatalf("WriteString error: %v", writeErr)
			}
			if wrote != len(tt.body) {
				t.Fatalf("WriteString wrote %d bytes, want %d", wrote, len(tt.body))
			}
			wantEncoding := ""
			if tt.shouldEncode {
				wantEncoding = tt.acceptEncoding
			}
			if got := rec.Header().Get("Content-Encoding"); got != wantEncoding {
				t.Fatalf("Content-Encoding = %q, want %q", got, wantEncoding)
			}
			body := rec.Body.Bytes()
			if tt.shouldEncode && tt.method != http.MethodHead {
				var err error
				body, err = decompressBody(body, tt.acceptEncoding)
				if err != nil {
					t.Fatalf("decompress body: %v", err)
				}
			}
			if string(body) != tt.wantBody {
				t.Fatalf("body = %q, want %q", body, tt.wantBody)
			}
		})
	}
}

type readerOnly struct {
	data []byte
	off  int
}

func (r *readerOnly) reset(data []byte) {
	r.data = data
	r.off = 0
}

func (r *readerOnly) Read(p []byte) (int, error) {
	if r.off >= len(r.data) {
		return 0, io.EOF
	}
	n := copy(p, r.data[r.off:])
	r.off += n
	return n, nil
}

type errorReader struct {
	data []byte
	err  error
	done bool
}

func (r *errorReader) Read(p []byte) (int, error) {
	if !r.done {
		n := copy(p, r.data)
		r.done = true
		return n, r.err
	}
	return 0, r.err
}

type readerFromTestWriter struct {
	header        http.Header
	status        int
	buf           bytes.Buffer
	readFromCalls int
	readerFromErr error
}

func (w *readerFromTestWriter) Header() http.Header {
	if w.header == nil {
		w.header = make(http.Header)
	}
	return w.header
}

func (w *readerFromTestWriter) Write(p []byte) (int, error) {
	return w.buf.Write(p)
}

func (w *readerFromTestWriter) WriteHeader(code int) {
	w.status = code
}

func (w *readerFromTestWriter) ReadFrom(src io.Reader) (int64, error) {
	w.readFromCalls++
	n, err := w.buf.ReadFrom(src)
	if n > 0 && w.status == 0 {
		w.status = http.StatusOK
	}
	if w.readerFromErr != nil {
		return n, w.readerFromErr
	}
	return n, err
}

func TestCompressWriterReadFromUncompressedDelegates(t *testing.T) {
	body := strings.Repeat("uncompressed body ", 100)
	t.Run("before header", func(t *testing.T) {
		base := &readerFromTestWriter{}
		handler := CompressMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "image/png")
			reader := &readerOnly{}
			reader.reset([]byte(body))
			n, err := io.Copy(w, reader)
			if err != nil {
				t.Fatalf("io.Copy error: %v", err)
			}
			if n != int64(len(body)) {
				t.Fatalf("io.Copy copied %d, want %d", n, len(body))
			}
		}))
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Header.Set("Accept-Encoding", "gzip")
		handler.ServeHTTP(base, req)
		if base.readFromCalls != 1 {
			t.Fatalf("underlying ReadFrom calls = %d, want 1", base.readFromCalls)
		}
		if base.status != http.StatusOK {
			t.Fatalf("status = %d, want 200", base.status)
		}
		if base.buf.String() != body {
			t.Fatalf("body length = %d, want %d", base.buf.Len(), len(body))
		}
	})

	t.Run("after header", func(t *testing.T) {
		base := &readerFromTestWriter{}
		handler := CompressMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "image/png")
			w.WriteHeader(http.StatusOK)
			reader := &readerOnly{}
			reader.reset([]byte(body))
			n, err := io.Copy(w, reader)
			if err != nil {
				t.Fatalf("io.Copy error: %v", err)
			}
			if n != int64(len(body)) {
				t.Fatalf("io.Copy copied %d, want %d", n, len(body))
			}
		}))
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Header.Set("Accept-Encoding", "gzip")
		handler.ServeHTTP(base, req)
		if base.readFromCalls != 1 {
			t.Fatalf("underlying ReadFrom calls = %d, want 1", base.readFromCalls)
		}
		if base.buf.String() != body {
			t.Fatalf("body length = %d, want %d", base.buf.Len(), len(body))
		}
	})

	t.Run("error before data allows later error response", func(t *testing.T) {
		base := &readerFromTestWriter{}
		readErr := errors.New("immediate read error")
		var controllerStatus bool
		handler := CompressMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "image/png")
			_, _ = io.Copy(w, &errorReader{err: readErr})
			http.Error(w, "bad gateway", http.StatusBadGateway)
			controllerStatus = w.Header().Get("Content-Type") == "text/plain; charset=utf-8"
		}))
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Header.Set("Accept-Encoding", "gzip")
		handler.ServeHTTP(base, req)
		if !controllerStatus {
			t.Fatal("http.Error did not set its content type")
		}
		if base.readFromCalls != 1 {
			t.Fatalf("underlying ReadFrom calls = %d, want 1", base.readFromCalls)
		}
		if base.status != http.StatusBadGateway {
			t.Fatalf("status = %d, want 502", base.status)
		}
	})
}

func TestCompressWriterReadFromCompressed(t *testing.T) {
	body := strings.Repeat("compressed body with a reader lacking WriterTo ", 2000)
	for _, encoding := range []string{"gzip", "zstd"} {
		t.Run(encoding, func(t *testing.T) {
			var copied int64
			var copyErr error
			handler := CompressMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/html")
				reader := &readerOnly{}
				reader.reset([]byte(body))
				copied, copyErr = io.Copy(w, reader)
			}))
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.Header.Set("Accept-Encoding", encoding)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if copyErr != nil {
				t.Fatalf("io.Copy error: %v", copyErr)
			}
			if copied != int64(len(body)) {
				t.Fatalf("io.Copy copied %d, want %d", copied, len(body))
			}
			got, err := decompressBody(rec.Body.Bytes(), encoding)
			if err != nil {
				t.Fatalf("decompress body: %v", err)
			}
			if string(got) != body {
				t.Fatalf("decompressed body length = %d, want %d", len(got), len(body))
			}
		})
	}
}

func TestCompressWriterReadFromEmptyAndError(t *testing.T) {
	for _, encoding := range []string{"gzip", "zstd"} {
		t.Run(encoding+"/empty does not commit", func(t *testing.T) {
			base := &plainResponseWriter{}
			var copied int64
			var copyErr error
			handler := CompressMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/html")
				copied, copyErr = io.Copy(w, &readerOnly{})
			}))
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.Header.Set("Accept-Encoding", encoding)
			handler.ServeHTTP(base, req)
			if copyErr != nil || copied != 0 {
				t.Fatalf("io.Copy = (%d, %v), want (0, nil)", copied, copyErr)
			}
			if base.status != 0 {
				t.Fatalf("WriteHeader called with %d for empty source", base.status)
			}
			if got := base.header.Get("Content-Encoding"); got != "" {
				t.Fatalf("Content-Encoding = %q before any write", got)
			}
			if base.body.Len() != 0 {
				t.Fatalf("body length = %d before any write", base.body.Len())
			}
		})

		t.Run(encoding+"/error before data does not commit", func(t *testing.T) {
			readErr := errors.New("source read error")
			base := &plainResponseWriter{}
			var copied int64
			var copyErr error
			handler := CompressMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/html")
				copied, copyErr = io.Copy(w, &errorReader{err: readErr})
			}))
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.Header.Set("Accept-Encoding", encoding)
			handler.ServeHTTP(base, req)
			if copied != 0 || !errors.Is(copyErr, readErr) {
				t.Fatalf("io.Copy = (%d, %v), want (0, %v)", copied, copyErr, readErr)
			}
			if base.status != 0 {
				t.Fatalf("WriteHeader called with %d for empty error source", base.status)
			}
			if got := base.header.Get("Content-Encoding"); got != "" {
				t.Fatalf("Content-Encoding = %q before any write", got)
			}
			if base.body.Len() != 0 {
				t.Fatalf("body length = %d before any write", base.body.Len())
			}
		})

		t.Run(encoding+"/error after data preserves partial body", func(t *testing.T) {
			readErr := errors.New("source read error")
			var copied int64
			var copyErr error
			handler := CompressMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/html")
				copied, copyErr = io.Copy(w, &errorReader{data: []byte("hello"), err: readErr})
			}))
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.Header.Set("Accept-Encoding", encoding)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if !errors.Is(copyErr, readErr) {
				t.Fatalf("io.Copy error = %v, want %v", copyErr, readErr)
			}
			if copied != 5 {
				t.Fatalf("io.Copy copied %d, want 5", copied)
			}
			if got := rec.Header().Get("Content-Encoding"); got != encoding {
				t.Fatalf("Content-Encoding = %q, want %q", got, encoding)
			}
			got, err := decompressBody(rec.Body.Bytes(), encoding)
			if err != nil {
				t.Fatalf("decompress body: %v", err)
			}
			if string(got) != "hello" {
				t.Fatalf("decompressed body = %q, want hello", got)
			}
		})
	}
}

func TestCompressWriterReadFromLazyRealServer(t *testing.T) {
	tests := []struct {
		name       string
		readErr    error
		wantStatus int
		wantBody   string
	}{
		{name: "immediate error followed by 502", readErr: errors.New("immediate read error"), wantStatus: http.StatusBadGateway, wantBody: "bad gateway\n"},
		{name: "empty followed by 500", wantStatus: http.StatusInternalServerError, wantBody: "internal error\n"},
	}
	for _, encoding := range []string{"gzip", "zstd"} {
		for _, tt := range tests {
			t.Run(encoding+"/"+tt.name, func(t *testing.T) {
				handler := CompressMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "text/html")
					var reader io.Reader
					if tt.readErr != nil {
						reader = &errorReader{err: tt.readErr}
					} else {
						reader = &readerOnly{}
					}
					_, _ = io.Copy(w, reader)
					http.Error(w, strings.TrimSuffix(tt.wantBody, "\n"), tt.wantStatus)
				}))
				server := httptest.NewServer(handler)
				defer server.Close()
				transport := &http.Transport{DisableCompression: true}
				defer transport.CloseIdleConnections()
				client := &http.Client{Transport: transport}
				req, err := http.NewRequest(http.MethodGet, server.URL+"/", nil)
				if err != nil {
					t.Fatal(err)
				}
				req.Header.Set("Accept-Encoding", encoding)
				resp, err := client.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				body, err := io.ReadAll(resp.Body)
				if err != nil {
					resp.Body.Close()
					t.Fatal(err)
				}
				if err := resp.Body.Close(); err != nil {
					t.Fatal(err)
				}
				if resp.StatusCode != tt.wantStatus {
					t.Fatalf("status = %d, want %d", resp.StatusCode, tt.wantStatus)
				}
				if got := resp.Header.Get("Content-Encoding"); got != encoding {
					t.Fatalf("Content-Encoding = %q, want %q", got, encoding)
				}
				got, err := decompressBody(body, encoding)
				if err != nil {
					t.Fatalf("decompress body: %v", err)
				}
				if string(got) != tt.wantBody {
					t.Fatalf("body = %q, want %q", got, tt.wantBody)
				}
			})
		}
	}
}

type plainResponseWriter struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (w *plainResponseWriter) Header() http.Header {
	if w.header == nil {
		w.header = make(http.Header)
	}
	return w.header
}

func (w *plainResponseWriter) Write(p []byte) (int, error) {
	return w.body.Write(p)
}

func (w *plainResponseWriter) WriteHeader(code int) {
	w.status = code
}

func TestCompressWriterFlushUnsupportedDoesNotCommit(t *testing.T) {
	base := &plainResponseWriter{}
	handler := CompressMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.(http.Flusher).Flush()
	}))
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	handler.ServeHTTP(base, req)
	if base.status != 0 {
		t.Fatalf("WriteHeader called with %d", base.status)
	}
	if got := base.header.Get("Content-Encoding"); got != "" {
		t.Fatalf("Content-Encoding = %q before any write", got)
	}
	if base.body.Len() != 0 {
		t.Fatalf("body length = %d before any write", base.body.Len())
	}
}

type benchResponseWriter struct {
	header  http.Header
	status  int
	written int
}

func newBenchResponseWriter() *benchResponseWriter {
	return &benchResponseWriter{header: make(http.Header)}
}

func (w *benchResponseWriter) reset() {
	w.status = 0
	w.written = 0
	for key, values := range w.header {
		if key == "Content-Type" {
			continue
		}
		if cap(values) > 0 {
			w.header[key] = values[:0]
		} else {
			delete(w.header, key)
		}
	}
}

func (w *benchResponseWriter) Header() http.Header {
	return w.header
}

func (w *benchResponseWriter) Write(p []byte) (int, error) {
	w.written += len(p)
	return len(p), nil
}

func (w *benchResponseWriter) WriteHeader(code int) {
	w.status = code
}

func (w *benchResponseWriter) WriteString(s string) (int, error) {
	w.written += len(s)
	return len(s), nil
}

func TestCompressWriterAllocations(t *testing.T) {
	t.Run("write string uncompressed", func(t *testing.T) {
		base := newBenchResponseWriter()
		cw := &compressWriter{ResponseWriter: base, encoding: "gzip", writer: base, headerWritten: true}
		body := strings.Repeat("uncompressed", 32)
		run := func() {
			if _, err := cw.WriteString(body); err != nil {
				t.Fatal(err)
			}
		}
		run()
		if allocs := testing.AllocsPerRun(100, run); allocs != 0 {
			t.Fatalf("WriteString allocations = %v, want 0", allocs)
		}
	})

	t.Run("write string gzip", func(t *testing.T) {
		base := newBenchResponseWriter()
		gw := gzipWriterPool.Get().(*gzip.Writer)
		defer gzipWriterPool.Put(gw)
		cw := &compressWriter{ResponseWriter: base, encoding: "gzip", writer: gw, headerWritten: true}
		body := strings.Repeat("compressed", 32)
		run := func() {
			gw.Reset(base)
			if _, err := cw.WriteString(body); err != nil {
				t.Fatal(err)
			}
			if err := gw.Close(); err != nil {
				t.Fatal(err)
			}
			gw.Reset(nil)
		}
		run()
		if allocs := testing.AllocsPerRun(100, run); allocs != 0 {
			t.Fatalf("compressed WriteString allocations = %v, want 0", allocs)
		}
	})

	t.Run("read from gzip fallback", func(t *testing.T) {
		base := newBenchResponseWriter()
		gw := gzipWriterPool.Get().(*gzip.Writer)
		defer gzipWriterPool.Put(gw)
		cw := &compressWriter{ResponseWriter: base, encoding: "gzip", writer: gw, headerWritten: true}
		data := []byte(strings.Repeat("compressed reader data ", 2048))
		reader := &readerOnly{}
		run := func() {
			gw.Reset(base)
			reader.reset(data)
			n, err := cw.ReadFrom(reader)
			if err != nil {
				t.Fatal(err)
			}
			if n != int64(len(data)) {
				t.Fatalf("ReadFrom copied %d, want %d", n, len(data))
			}
			if err := gw.Close(); err != nil {
				t.Fatal(err)
			}
			gw.Reset(nil)
		}
		run()
		if allocs := testing.AllocsPerRun(100, run); allocs != 0 {
			t.Fatalf("ReadFrom allocations = %v, want 0", allocs)
		}
	})

	t.Run("write string zstd", func(t *testing.T) {
		base := newBenchResponseWriter()
		zw := zstdWriterPool.Get().(*zstd.Encoder)
		defer zstdWriterPool.Put(zw)
		cw := &compressWriter{ResponseWriter: base, encoding: "zstd", writer: zw, headerWritten: true}
		body := strings.Repeat("compressed", 32)
		run := func() {
			zw.Reset(base)
			if _, err := cw.WriteString(body); err != nil {
				t.Fatal(err)
			}
			if err := zw.Close(); err != nil {
				t.Fatal(err)
			}
			zw.Reset(nil)
		}
		run()
		if allocs := testing.AllocsPerRun(100, run); allocs != 0 {
			t.Fatalf("compressed WriteString allocations = %v, want 0", allocs)
		}
	})

	t.Run("read from zstd fallback", func(t *testing.T) {
		base := newBenchResponseWriter()
		zw := zstdWriterPool.Get().(*zstd.Encoder)
		defer zstdWriterPool.Put(zw)
		cw := &compressWriter{ResponseWriter: base, encoding: "zstd", writer: zw, headerWritten: true}
		data := []byte(strings.Repeat("compressed reader data ", 2048))
		reader := &readerOnly{}
		run := func() {
			zw.Reset(base)
			reader.reset(data)
			n, err := cw.ReadFrom(reader)
			if err != nil {
				t.Fatal(err)
			}
			if n != int64(len(data)) {
				t.Fatalf("ReadFrom copied %d, want %d", n, len(data))
			}
			if err := zw.Close(); err != nil {
				t.Fatal(err)
			}
			zw.Reset(nil)
		}
		run()
		if allocs := testing.AllocsPerRun(100, run); allocs != 0 {
			t.Fatalf("ReadFrom allocations = %v, want 0", allocs)
		}
	})
}

func BenchmarkCompressMiddlewareWriteString(b *testing.B) {
	body := strings.Repeat("<p>compressed body</p>", 32)
	handler := CompressMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, body)
	}))
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	base := newBenchResponseWriter()
	base.header.Set("Content-Type", "text/html")
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		base.reset()
		handler.ServeHTTP(base, req)
	}
}

func BenchmarkCompressMiddlewareReadFrom(b *testing.B) {
	data := []byte(strings.Repeat("<p>compressed body</p>", 32))
	reader := &readerOnly{}
	handler := CompressMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reader.reset(data)
		_, _ = io.Copy(w, reader)
	}))
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	base := newBenchResponseWriter()
	base.header.Set("Content-Type", "text/html")
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		base.reset()
		handler.ServeHTTP(base, req)
	}
}

func BenchmarkCompressWriterWriteStringDirect(b *testing.B) {
	base := newBenchResponseWriter()
	gw := gzipWriterPool.Get().(*gzip.Writer)
	defer gzipWriterPool.Put(gw)
	cw := &compressWriter{ResponseWriter: base, encoding: "gzip", writer: gw, headerWritten: true}
	body := strings.Repeat("<p>compressed body</p>", 32)
	run := func() {
		gw.Reset(base)
		if _, err := cw.WriteString(body); err != nil {
			b.Fatal(err)
		}
		if err := gw.Close(); err != nil {
			b.Fatal(err)
		}
		gw.Reset(nil)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		run()
	}
}

func BenchmarkCompressWriterReadFromDirect(b *testing.B) {
	base := newBenchResponseWriter()
	gw := gzipWriterPool.Get().(*gzip.Writer)
	defer gzipWriterPool.Put(gw)
	cw := &compressWriter{ResponseWriter: base, encoding: "gzip", writer: gw, headerWritten: true}
	data := []byte(strings.Repeat("<p>compressed body</p>", 32))
	reader := &readerOnly{}
	run := func() {
		gw.Reset(base)
		reader.reset(data)
		if _, err := cw.ReadFrom(reader); err != nil {
			b.Fatal(err)
		}
		if err := gw.Close(); err != nil {
			b.Fatal(err)
		}
		gw.Reset(nil)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		run()
	}
}
