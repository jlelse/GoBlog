package httpcompress

import (
	"bytes"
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
