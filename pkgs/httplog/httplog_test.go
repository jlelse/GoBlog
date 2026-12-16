package httplog

import (
	"bytes"
	"fmt"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var fixedTime = time.Date(2026, time.December, 16, 12, 34, 56, 0, time.FixedZone("TEST", 2*60*60))

const fixedTimestamp = "16/Dec/2026:12:34:56 +0200"

type syncBuffer struct {
	mu     sync.Mutex
	buf    bytes.Buffer
	writes int
}

func (w *syncBuffer) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.writes++
	return w.buf.Write(p)
}

func (w *syncBuffer) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}

func (w *syncBuffer) Writes() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.writes
}

func newTestHandler(out io.Writer, next http.Handler) http.Handler {
	return &loggingHandler{out: out, next: next, now: func() time.Time { return fixedTime }}
}

func runTestRequest(t *testing.T, next http.Handler, req *http.Request) (string, *baseTestWriter) {
	t.Helper()
	var out syncBuffer
	w := newBaseTestWriter()
	newTestHandler(&out, next).ServeHTTP(w, req)
	return out.String(), w
}

func TestCombinedLogFormat(t *testing.T) {
	var out syncBuffer
	h := newTestHandler(&out, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte("hello"))
	}))
	req := httptest.NewRequest(http.MethodPost, "http://alice@example.com/path?q=1", nil)
	req.RequestURI = `/path?q=%22x%22&y=a\b`
	req.RemoteAddr = "192.0.2.1:1234"
	req.Header.Set("Referer", `https://ref.example/"a\b`)
	req.Header.Set("User-Agent", "Agent\x80/1.0")

	h.ServeHTTP(newBaseTestWriter(), req)

	const want = " - alice [" + fixedTimestamp + "] \"POST /path?q=%22x%22&y=a\\\\b HTTP/1.1\" 201 5 \"https://ref.example/\\\"a\\\\b\" \"Agent\\x80/1.0\"\n"
	assert.Equal(t, want, out.String())
	assert.Equal(t, 1, out.Writes())
}

func TestCombinedLogRequestFields(t *testing.T) {
	tests := []struct {
		name   string
		setup  func(*http.Request)
		mutate func(*http.Request)
		next   func(http.ResponseWriter, *http.Request)
		want   string
	}{
		{
			name: "defaults with non-empty remote addr ignored",
			setup: func(r *http.Request) {
				r.RemoteAddr = "[2001:db8::1]:443"
				r.RequestURI = "/testpath"
				r.Header.Set("User-Agent", "TestAgent")
			},
			next: func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("Test")) },
			want: ` - - [` + fixedTimestamp + `] "GET /testpath HTTP/1.1" 200 4 "" "TestAgent"` + "\n",
		},
		{
			name: "http2 connect uses host",
			setup: func(r *http.Request) {
				r.Proto = "HTTP/2.0"
				r.ProtoMajor = 2
				r.ProtoMinor = 0
				r.Method = http.MethodConnect
				r.Host = "example.com:443"
				r.RequestURI = "/ignored"
			},
			want: ` - - [` + fixedTimestamp + `] "CONNECT example.com:443 HTTP/2.0" 200 0 "" ""` + "\n",
		},
		{
			name: "empty request uri uses original url",
			setup: func(r *http.Request) {
				r.RequestURI = ""
				r.URL = &url.URL{
					Scheme:   "https",
					Host:     "example.com",
					User:     url.User("bob"),
					Path:     "/orig path",
					RawQuery: "x=1",
				}
			},
			mutate: func(r *http.Request) {
				r.URL = &url.URL{Path: "/changed"}
				r.Method = http.MethodPut
			},
			want: ` - bob [` + fixedTimestamp + `] "PUT /orig%20path?x=1 HTTP/1.1" 200 0 "" ""` + "\n",
		},
		{
			name: "empty username falls back to dash",
			setup: func(r *http.Request) {
				r.URL = &url.URL{User: url.User(""), Path: "/empty-user"}
				r.RequestURI = "/empty-user"
			},
			want: ` - - [` + fixedTimestamp + `] "GET /empty-user HTTP/1.1" 200 0 "" ""` + "\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			if tt.setup != nil {
				tt.setup(req)
			}
			next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tt.mutate != nil {
					tt.mutate(r)
				}
				if tt.next != nil {
					tt.next(w, r)
				}
			})
			got, _ := runTestRequest(t, next, req)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestTimestampCapturedBeforeHandler(t *testing.T) {
	now := fixedTime
	var out syncBuffer
	h := &loggingHandler{
		out: &out,
		next: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			now = now.Add(time.Hour)
			_, _ = w.Write([]byte("x"))
		}),
		now: func() time.Time { return now },
	}
	req := httptest.NewRequest(http.MethodGet, "/clock", nil)
	h.ServeHTTP(newBaseTestWriter(), req)
	assert.Equal(t, ` - - [`+fixedTimestamp+`] "GET /clock HTTP/1.1" 200 1 "" ""`+"\n", out.String())
}

func TestNilURLRequest(t *testing.T) {
	req := &http.Request{
		Method:     http.MethodGet,
		Proto:      "HTTP/1.1",
		ProtoMajor: 1,
		ProtoMinor: 1,
		Header:     make(http.Header),
	}
	var out syncBuffer
	h := newTestHandler(&out, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	h.ServeHTTP(newBaseTestWriter(), req)
	assert.Equal(t, ` - - [`+fixedTimestamp+`] "GET / HTTP/1.1" 200 2 "" ""`+"\n", out.String())
}

func TestAppendQuoted(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"plain", "hello world", "hello world"},
		{"valid replacement rune", "\uFFFD", "\uFFFD"},
		{"quote and backslash", "\"\\", `\"\\`},
		{"unicode printable", "ü😀", "ü😀"},
		{"invalid utf8 byte ff", string([]byte{0xff}), `\xff`},
		{"invalid utf8 byte 80", string([]byte{0x80}), `\x80`},
		{"invalid utf8 followed by ascii", string([]byte{0xc3, '('}), `\xc3(`},
		{"bell", "\a", `\a`},
		{"backspace", "\b", `\b`},
		{"form feed", "\f", `\f`},
		{"newline", "\n", `\n`},
		{"carriage return", "\r", `\r`},
		{"tab", "\t", `\t`},
		{"vertical tab", "\v", `\v`},
		{"nul", "\x00", `\x00`},
		{"other control", "\x1f", `\x1f`},
		{"del", "\x7f", `\u007f`},
		{"non printable c1", "\u0085", `\u0085`},
		{"non printable line separator", "\u2028", `\u2028`},
		{"non printable above bmp", "\U0010ffff", `\U0010ffff`},
		{"multiple", "a\"b\\c\nd\x00ü", "a\\\"b\\\\c\\nd\\x00ü"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := appendQuoted(nil, tt.in)
			assert.Equal(t, tt.want, string(got))
		})
	}
}

func TestStatusSemantics(t *testing.T) {
	tests := []struct {
		name       string
		next       func(http.ResponseWriter)
		wantStatus int
		wantCalls  []int
	}{
		{
			name:       "default status",
			next:       func(w http.ResponseWriter) {},
			wantStatus: http.StatusOK,
		},
		{
			name:       "explicit status",
			next:       func(w http.ResponseWriter) { w.WriteHeader(http.StatusNotFound) },
			wantStatus: http.StatusNotFound,
			wantCalls:  []int{http.StatusNotFound},
		},
		{
			name: "informational followed by final",
			next: func(w http.ResponseWriter) {
				w.WriteHeader(http.StatusEarlyHints)
				w.WriteHeader(http.StatusCreated)
				_, _ = w.Write([]byte("x"))
			},
			wantStatus: http.StatusCreated,
			wantCalls:  []int{http.StatusEarlyHints, http.StatusCreated},
		},
		{
			name: "informational only keeps implicit 200",
			next: func(w http.ResponseWriter) {
				w.WriteHeader(http.StatusEarlyHints)
			},
			wantStatus: http.StatusOK,
			wantCalls:  []int{http.StatusEarlyHints},
		},
		{
			name: "switching protocols is final",
			next: func(w http.ResponseWriter) {
				w.WriteHeader(http.StatusSwitchingProtocols)
			},
			wantStatus: http.StatusSwitchingProtocols,
			wantCalls:  []int{http.StatusSwitchingProtocols},
		},
		{
			// net/http ignores a second WriteHeader after the final status is sent.
			name: "duplicate write header keeps first final status",
			next: func(w http.ResponseWriter) {
				w.WriteHeader(http.StatusOK)
				w.WriteHeader(http.StatusNotFound)
			},
			wantStatus: http.StatusOK,
			wantCalls:  []int{http.StatusOK, http.StatusNotFound},
		},
		{
			// A write commits the implicit 200 status before a later WriteHeader.
			name: "write header after write keeps implicit 200",
			next: func(w http.ResponseWriter) {
				_, _ = w.Write([]byte("body"))
				w.WriteHeader(http.StatusInternalServerError)
			},
			wantStatus: http.StatusOK,
			wantCalls:  []int{http.StatusOK, http.StatusInternalServerError},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, w := runTestRequest(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				tt.next(w)
			}), httptest.NewRequest(http.MethodGet, "/status", nil))
			assert.Equal(t, tt.wantCalls, w.writeHeaderCalls)
			assert.Contains(t, got, fmt.Sprintf(`" %d `, tt.wantStatus))
		})
	}
}

func TestWritePartialAndError(t *testing.T) {
	errWrite := fmt.Errorf("write error")
	base := newBaseTestWriter()
	base.writeN = 2
	base.writeErr = errWrite
	var out syncBuffer
	h := newTestHandler(&out, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n, err := w.Write([]byte("hello"))
		assert.Equal(t, 2, n)
		assert.ErrorIs(t, err, errWrite)
	}))
	h.ServeHTTP(base, httptest.NewRequest(http.MethodGet, "/partial", nil))
	assert.Contains(t, out.String(), `"GET /partial HTTP/1.1" 200 2 `)
}

func TestOutputWriteErrorIgnoredAndSingleWrite(t *testing.T) {
	out := &errorOutput{}
	h := newTestHandler(out, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	h.ServeHTTP(newBaseTestWriter(), httptest.NewRequest(http.MethodGet, "/err", nil))
	assert.Equal(t, 1, out.writes)
	assert.Error(t, out.err)
}

type errorOutput struct {
	writes int
	err    error
}

func (w *errorOutput) Write(p []byte) (int, error) {
	w.writes++
	w.err = fmt.Errorf("output failure")
	return 0, w.err
}

func TestMultipartFormCleanup(t *testing.T) {
	newMultipartRequest := func(t *testing.T) *http.Request {
		t.Helper()
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		fw, err := mw.CreateFormFile("file", "test.bin")
		require.NoError(t, err)
		_, err = fw.Write(bytes.Repeat([]byte("x"), 1024))
		require.NoError(t, err)
		require.NoError(t, mw.Close())
		req := httptest.NewRequest(http.MethodPost, "/upload", &body)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		return req
	}

	t.Run("removes temporary files", func(t *testing.T) {
		var tempPath string
		var out syncBuffer
		h := newTestHandler(&out, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			require.NoError(t, r.ParseMultipartForm(1))
			fh := r.MultipartForm.File["file"][0]
			f, err := fh.Open()
			require.NoError(t, err)
			file, ok := f.(*os.File)
			require.True(t, ok)
			tempPath = file.Name()
			require.NoError(t, f.Close())
		}))
		h.ServeHTTP(newBaseTestWriter(), newMultipartRequest(t))
		_, err := os.Stat(tempPath)
		assert.True(t, os.IsNotExist(err))
		assert.Contains(t, out.String(), `"POST /upload HTTP/1.1" 200 0 `)
	})

	t.Run("remove error skips log line", func(t *testing.T) {
		var out syncBuffer
		h := newTestHandler(&out, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			require.NoError(t, r.ParseMultipartForm(1))
			fh := r.MultipartForm.File["file"][0]
			f, err := fh.Open()
			require.NoError(t, err)
			file, ok := f.(*os.File)
			require.True(t, ok)
			tempPath := file.Name()
			require.NoError(t, f.Close())
			require.NoError(t, os.Remove(tempPath))
			require.NoError(t, os.Mkdir(tempPath, 0700))
			require.NoError(t, os.WriteFile(filepath.Join(tempPath, "keep"), []byte("x"), 0600))
			t.Cleanup(func() { _ = os.RemoveAll(tempPath) })
		}))
		h.ServeHTTP(newBaseTestWriter(), newMultipartRequest(t))
		assert.Empty(t, out.String())
	})
}

func TestPanicDoesNotLogAndPoolRecovers(t *testing.T) {
	var out syncBuffer
	h := newTestHandler(&out, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/panic" {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("partial"))
			panic("boom")
		}
		_, _ = w.Write([]byte("ok"))
	}))

	func() {
		defer func() {
			assert.Equal(t, "boom", recover())
		}()
		h.ServeHTTP(newBaseTestWriter(), httptest.NewRequest(http.MethodGet, "/panic", nil))
	}()
	assert.Empty(t, out.String())

	req := httptest.NewRequest(http.MethodGet, "/after", nil)
	h.ServeHTTP(newBaseTestWriter(), req)
	assert.Equal(t, ` - - [`+fixedTimestamp+`] "GET /after HTTP/1.1" 200 2 "" ""`+"\n", out.String())
}

func TestPanicRecoveredInsideHandlerLogs500(t *testing.T) {
	var out syncBuffer
	h := newTestHandler(&out, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if recover() != nil {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte("error"))
			}
		}()
		panic("boom")
	}))
	h.ServeHTTP(newBaseTestWriter(), httptest.NewRequest(http.MethodGet, "/recovered", nil))
	assert.Contains(t, out.String(), `"GET /recovered HTTP/1.1" 500 5 `)
}

func TestConcurrentRequests(t *testing.T) {
	const workers = 16
	const perWorker = 50
	var out syncBuffer
	h := newTestHandler(&out, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/status") {
			w.WriteHeader(http.StatusTeapot)
			return
		}
		_, _ = w.Write([]byte("abc"))
	}))

	var wg sync.WaitGroup
	for i := range workers {
		wg.Go(func() {
			path := fmt.Sprintf("/req/%d", i)
			if i%2 == 0 {
				path += "/status"
			}
			req := httptest.NewRequest(http.MethodGet, path, nil)
			req.RequestURI = path
			w := newHTTP1TestWriter()
			for range perWorker {
				h.ServeHTTP(w, req)
			}
		})
	}
	wg.Wait()

	lines := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
	require.Len(t, lines, workers*perWorker)
	assert.Equal(t, workers*perWorker, out.Writes())
	lineRe := regexp.MustCompile(`^ - - \[` + regexp.QuoteMeta(fixedTimestamp) + `\] "(?:GET /req/\d+(?:/status)? HTTP/1\.1)" (?:200 3|418 0) "" ""$`)
	counts := make(map[string]int)
	for _, line := range lines {
		require.Regexp(t, lineRe, line)
		for i := range workers {
			path := fmt.Sprintf("/req/%d", i)
			if i%2 == 0 {
				path += "/status"
			}
			if strings.Contains(line, `"GET `+path+` `) {
				counts[path]++
				break
			}
		}
	}
	require.Len(t, counts, workers)
	for i := range workers {
		path := fmt.Sprintf("/req/%d", i)
		if i%2 == 0 {
			path += "/status"
		}
		assert.Equal(t, perWorker, counts[path], path)
	}
}

func TestCombinedLoggingZeroAllocs(t *testing.T) {
	var testBody = []byte("Test")
	tests := []struct {
		name       string
		newHandler func() http.Handler
	}{
		{
			name: "write",
			newHandler: func() http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.WriteHeader(http.StatusOK)
					_, _ = w.Write(testBody)
				})
			},
		},
		{
			name: "write string",
			newHandler: func() http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					_, _ = io.WriteString(w, "Test")
				})
			},
		},
		{
			name: "read from",
			newHandler: func() http.Handler {
				reader := &benchReader{}
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					reader.reset()
					_, _ = io.Copy(w, reader)
				})
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out discardWriter
			h := newTestHandler(&out, tt.newHandler())
			req := httptest.NewRequest(http.MethodGet, "http://alice@example.com/testpath?q=1", nil)
			req.RequestURI = "/testpath?q=1"
			req.Header.Set("Referer", "https://example.com/")
			req.Header.Set("User-Agent", "GoBlogTest/1.0")
			w := newBenchHTTP1Writer()
			run := func() {
				w.reset()
				h.ServeHTTP(w, req)
			}
			run()
			assert.Equal(t, 0.0, testing.AllocsPerRun(100, run))
		})
	}
}

type discardWriter struct{}

func (discardWriter) Write(p []byte) (int, error) {
	return len(p), nil
}

type benchReader struct {
	off int
}

func (r *benchReader) reset() {
	r.off = 0
}

func (r *benchReader) Read(p []byte) (int, error) {
	const data = "Test"
	if r.off >= len(data) {
		return 0, io.EOF
	}
	n := copy(p, data[r.off:])
	r.off += n
	return n, nil
}

func BenchmarkCombinedLoggingHandler(b *testing.B) {
	var testBody = []byte("Test")
	handlers := []struct {
		name string
		next http.Handler
	}{
		{
			name: "Write",
			next: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write(testBody)
			}),
		},
		{
			name: "WriteString",
			next: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.WriteString(w, "Test")
			}),
		},
		{
			name: "ReadFrom",
			next: func() http.Handler {
				reader := &benchReader{}
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					reader.reset()
					_, _ = io.Copy(w, reader)
				})
			}(),
		},
	}
	for _, tc := range handlers {
		b.Run(tc.name, func(b *testing.B) {
			var out discardWriter
			h := newTestHandler(&out, tc.next)
			req := httptest.NewRequest(http.MethodGet, "http://alice@example.com/testpath?q=1", nil)
			req.RequestURI = "/testpath?q=1"
			req.Header.Set("Referer", "https://example.com/")
			req.Header.Set("User-Agent", "GoBlogTest/1.0")
			w := newBenchHTTP1Writer()
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				w.reset()
				h.ServeHTTP(w, req)
			}
		})
	}
}

func BenchmarkCombinedLoggingHandlerParallel(b *testing.B) {
	var testBody = []byte("Test")
	var out discardWriter
	h := newTestHandler(&out, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(testBody)
	}))
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		req := httptest.NewRequest(http.MethodGet, "http://alice@example.com/testpath?q=1", nil)
		req.RequestURI = "/testpath?q=1"
		req.Header.Set("Referer", "https://example.com/")
		req.Header.Set("User-Agent", "GoBlogTest/1.0")
		w := newBenchHTTP1Writer()
		for pb.Next() {
			w.reset()
			h.ServeHTTP(w, req)
		}
	})
}

func TestRealServerCapabilityMasks(t *testing.T) {
	serverMask := func(t *testing.T, enableHTTP2, withLogger bool) (uint16, int) {
		t.Helper()
		masks := make(chan uint16, 1)
		protos := make(chan int, 1)
		next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			masks <- capabilityMask(w)
			protos <- r.ProtoMajor
			w.WriteHeader(http.StatusNoContent)
		})
		var h http.Handler = next
		var out syncBuffer
		if withLogger {
			h = newTestHandler(&out, next)
		}
		srv := httptest.NewUnstartedServer(h)
		srv.EnableHTTP2 = enableHTTP2
		srv.Config.ErrorLog = log.New(io.Discard, "", 0)
		if enableHTTP2 {
			srv.StartTLS()
		} else {
			srv.Start()
		}
		t.Cleanup(srv.Close)
		resp, err := srv.Client().Get(srv.URL + "/")
		require.NoError(t, err)
		require.NoError(t, resp.Body.Close())
		return <-masks, <-protos
	}

	tests := []struct {
		name     string
		enableH2 bool
		proto    int
		wantMask uint16
	}{
		{name: "http1", enableH2: false, proto: 1, wantMask: maskHTTP1},
		{name: "http2", enableH2: true, proto: 2, wantMask: maskFlusherString},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rawMask, rawProto := serverMask(t, tt.enableH2, false)
			loggedMask, loggedProto := serverMask(t, tt.enableH2, true)
			require.Equal(t, tt.proto, rawProto)
			require.Equal(t, tt.proto, loggedProto)
			assert.Equal(t, tt.wantMask, rawMask)
			assert.Equal(t, rawMask, loggedMask)
		})
	}
}

func TestReadFromHeaderCommitRealServer(t *testing.T) {
	tests := []struct {
		name       string
		body       string
		wantStatus int
	}{
		{name: "content length error commits implicit 200", body: "body", wantStatus: http.StatusOK},
		{name: "empty source does not commit", body: "", wantStatus: http.StatusInternalServerError},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out syncBuffer
			reader := &readerOnly{}
			reader.reset(tt.body)
			readFromUsed := make(chan bool, 1)
			h := newTestHandler(&out, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Length", "0")
				rf, ok := w.(io.ReaderFrom)
				if ok {
					_, _ = rf.ReadFrom(reader)
				}
				readFromUsed <- ok
				w.WriteHeader(http.StatusInternalServerError)
			}))
			srv := httptest.NewUnstartedServer(h)
			srv.Config.ErrorLog = log.New(io.Discard, "", 0)
			srv.Start()
			defer srv.Close()
			resp, err := srv.Client().Get(srv.URL + "/")
			require.NoError(t, err)
			require.NoError(t, resp.Body.Close())
			require.True(t, <-readFromUsed)
			require.Greater(t, reader.reads, 0)
			assert.Equal(t, tt.wantStatus, resp.StatusCode)
			wantFragment := fmt.Sprintf(`"GET / HTTP/1.1" %d 0 `, tt.wantStatus)
			require.Eventually(t, func() bool {
				return strings.Contains(out.String(), wantFragment)
			}, 2*time.Second, 10*time.Millisecond)
		})
	}
}

type readerOnly struct {
	data  string
	off   int
	reads int
}

func (r *readerOnly) reset(data string) {
	r.data = data
	r.off = 0
	r.reads = 0
}

func (r *readerOnly) Read(p []byte) (int, error) {
	r.reads++
	if r.off >= len(r.data) {
		return 0, io.EOF
	}
	n := copy(p, r.data[r.off:])
	r.off += n
	return n, nil
}
