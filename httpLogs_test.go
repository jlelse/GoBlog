package main

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	ws "github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.goblog.app/app/pkgs/httpcompress"
)

func Test_httpLogsConfig(t *testing.T) {
	app := &goBlog{
		cfg: createDefaultTestConfig(t),
	}
	_ = app.initConfig(false)

	assert.Equal(t, false, app.cfg.Server.Logging)
	assert.Equal(t, "data/access.log", app.cfg.Server.LogFile)
	assert.Equal(t, 50, app.cfg.Server.LogMaxSize)
	assert.Equal(t, 30, app.cfg.Server.LogMaxFiles)
	assert.False(t, app.cfg.Server.LogCompress)
}

func initTestHttpLogs(t *testing.T, logFile string) http.Handler {
	t.Helper()

	app := &goBlog{
		cfg: &config{
			Server: &configServer{
				Logging:     true,
				LogFile:     logFile,
				LogMaxSize:  50,
				LogMaxFiles: 30,
			},
		},
	}

	require.NoError(t, app.initHTTPLog())
	t.Cleanup(func() { require.NoError(t, app.logf.Close()) })
	return app.logMiddleware(testHttpHandler())

}

var testHTTPLogsBody = []byte("Test")

func testHttpHandler() http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		_, _ = rw.Write(testHTTPLogsBody)
	})
}

func Test_httpLogs(t *testing.T) {

	// Init

	logFile := filepath.Join(t.TempDir(), "access.log")
	handler := initTestHttpLogs(t, logFile)

	// Do fake request

	req := httptest.NewRequest(http.MethodGet, "/testpath?q=1", nil)
	req.Header.Set("Referer", `https://ref.example/"q"`)
	req.Header.Set("User-Agent", "TestAgent/1.0")
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	// Check response

	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "Test")

	// Check log

	logBytes, err := os.ReadFile(logFile)
	require.NoError(t, err)

	logString := string(logBytes)
	lineRe := regexp.MustCompile(`\A - - \[(\d{2}/[A-Z][a-z]{2}/\d{4}:\d{2}:\d{2}:\d{2} [+-]\d{4})\] "GET /testpath\?q=1 HTTP/1\.1" 200 4 "https://ref\.example/\\"q\\"" "TestAgent/1\.0"\n\z`)
	match := lineRe.FindStringSubmatch(logString)
	require.NotNil(t, match, "unexpected log line %q", logString)
	_, err = time.Parse("02/Jan/2006:15:04:05 -0700", match[1])
	require.NoError(t, err)
	assert.NotContains(t, logString, "192.0.2.1")
	assert.True(t, strings.HasPrefix(logString, " - - ["))

}

func Test_httpLogsWithCompressionAndFlush(t *testing.T) {
	logFile := filepath.Join(t.TempDir(), "access.log")
	app := &goBlog{cfg: &config{Server: &configServer{
		Logging:     true,
		LogFile:     logFile,
		LogMaxSize:  50,
		LogMaxFiles: 30,
	}}}
	require.NoError(t, app.initHTTPLog())
	t.Cleanup(func() { require.NoError(t, app.logf.Close()) })

	handler := app.logMiddleware(httpcompress.CompressMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.(http.Flusher).Flush()
		_, _ = io.WriteString(w, "<html><body>compressed</body></html>")
	})))
	req := httptest.NewRequest(http.MethodGet, "/compressed", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)
	assert.True(t, rec.Flushed)
	assert.Equal(t, "gzip", rec.Header().Get("Content-Encoding"))
	require.NotEmpty(t, rec.Body.Bytes())

	logBytes, err := os.ReadFile(logFile)
	require.NoError(t, err)
	lineRe := regexp.MustCompile(`\A - - \[[^\]]+\] "GET /compressed HTTP/1\.1" 200 (\d+) "" ""\n\z`)
	match := lineRe.FindStringSubmatch(string(logBytes))
	require.NotNil(t, match, "unexpected log line %q", string(logBytes))
	size, err := strconv.Atoi(match[1])
	require.NoError(t, err)
	assert.Equal(t, rec.Body.Len(), size)
}

func Test_httpLogsWrappingCompressWriter(t *testing.T) {
	logFile := filepath.Join(t.TempDir(), "access.log")
	app := &goBlog{cfg: &config{Server: &configServer{
		Logging:     true,
		LogFile:     logFile,
		LogMaxSize:  50,
		LogMaxFiles: 30,
	}}}
	require.NoError(t, app.initHTTPLog())
	t.Cleanup(func() { require.NoError(t, app.logf.Close()) })

	capabilities := make(chan []string, 1)
	encodings := make(chan string, 1)
	flushErrors := make(chan error, 1)
	handler := httpcompress.CompressMiddleware(app.logMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var missing []string
		if _, ok := w.(http.Flusher); !ok {
			missing = append(missing, "Flusher")
		}
		if _, ok := w.(http.Hijacker); !ok {
			missing = append(missing, "Hijacker")
		}
		if _, ok := w.(io.ReaderFrom); !ok {
			missing = append(missing, "ReaderFrom")
		}
		if _, ok := w.(io.StringWriter); !ok {
			missing = append(missing, "StringWriter")
		}
		capabilities <- missing
		encodings <- httpcompress.Encoding(w)

		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, "<html>")
		_, _ = io.Copy(w, strings.NewReader("reverse"))
		_, _ = io.WriteString(w, "</html>")
		flushErrors <- http.NewResponseController(w).Flush()
	})))

	req := httptest.NewRequest(http.MethodGet, "/reverse", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	assert.Empty(t, <-capabilities)
	assert.Equal(t, "gzip", <-encodings)
	require.NoError(t, <-flushErrors)
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "gzip", rec.Header().Get("Content-Encoding"))
	decompressed, err := gzip.NewReader(bytes.NewReader(rec.Body.Bytes()))
	require.NoError(t, err)
	body, err := io.ReadAll(decompressed)
	require.NoError(t, err)
	require.NoError(t, decompressed.Close())
	assert.Equal(t, "<html>reverse</html>", string(body))

	logBytes, err := os.ReadFile(logFile)
	require.NoError(t, err)
	assert.Regexp(t, regexp.MustCompile(`"GET /reverse HTTP/1\.1" 200 \d+ "" ""`), string(logBytes))
}

func Test_httpLogsWebsocketHijack(t *testing.T) {
	logFile := filepath.Join(t.TempDir(), "access.log")
	app := &goBlog{cfg: &config{Server: &configServer{
		Logging:     true,
		LogFile:     logFile,
		LogMaxSize:  50,
		LogMaxFiles: 30,
	}}}
	require.NoError(t, app.initHTTPLog())
	t.Cleanup(func() { require.NoError(t, app.logf.Close()) })

	acceptErr := make(chan error, 1)
	handler := app.logMiddleware(httpcompress.CompressMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := ws.Accept(w, r, nil)
		acceptErr <- err
		if err != nil {
			return
		}
		defer c.CloseNow()
		_ = c.Write(r.Context(), ws.MessageText, []byte("hello"))
	})))
	server := httptest.NewServer(handler)
	defer server.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	dialOpts := &ws.DialOptions{HTTPHeader: http.Header{"Accept-Encoding": []string{"gzip"}}}
	c, _, err := ws.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), dialOpts)
	if err != nil {
		select {
		case acceptErr := <-acceptErr:
			require.NoError(t, acceptErr)
		default:
		}
		require.NoError(t, err)
	}
	defer c.CloseNow()
	select {
	case err := <-acceptErr:
		require.NoError(t, err)
	case <-ctx.Done():
		t.Fatal("timed out waiting for websocket accept")
	}
	_, msg, err := c.Read(ctx)
	require.NoError(t, err)
	assert.Equal(t, "hello", string(msg))
	_ = c.Close(ws.StatusNormalClosure, "")

	require.Eventually(t, func() bool {
		logBytes, err := os.ReadFile(logFile)
		return err == nil && strings.Contains(string(logBytes), `"GET / HTTP/1.1" 101 0 "" `)
	}, 2*time.Second, 10*time.Millisecond)
}

func Test_httpLogsMaxSize(t *testing.T) {
	logFile := filepath.Join(t.TempDir(), "access.log")
	app := &goBlog{cfg: &config{Server: &configServer{
		Logging:     true,
		LogFile:     logFile,
		LogMaxSize:  1,
		LogMaxFiles: 2,
	}}}
	require.NoError(t, app.initHTTPLog())
	t.Cleanup(func() { _ = app.logf.Close() })
	startDay := time.Now().UTC().Format("20060102")

	line := []byte(strings.Repeat("x", 1023) + "\n")
	for range 4096 {
		_, err := app.logf.Write(line)
		require.NoError(t, err)
	}
	if time.Now().UTC().Format("20060102") != startDay {
		t.Skip("UTC date changed during test")
	}

	require.NoError(t, app.logf.Close())
	matches, err := filepath.Glob(logFile + ".*")
	require.NoError(t, err)
	require.Len(t, matches, 2)
	for _, match := range matches {
		fi, err := os.Stat(match)
		require.NoError(t, err)
		require.EqualValues(t, 1<<20, fi.Size())
	}

	// The symlink still points to an existing file
	_, err = os.Stat(logFile)
	require.NoError(t, err)
}

func Test_httpLogsRestartWithFullLog(t *testing.T) {
	logFile := filepath.Join(t.TempDir(), "access.log")
	now := time.Now().UTC()
	dates := []string{
		logFile + now.Format(".20060102"),
		logFile + now.AddDate(0, 0, 1).Format(".20060102"),
	}
	for _, date := range dates {
		require.NoError(t, os.WriteFile(date, make([]byte, 1<<20), 0600))
	}
	app := &goBlog{cfg: &config{Server: &configServer{
		Logging: true, LogFile: logFile, LogMaxSize: 1,
	}}}
	require.NoError(t, app.initHTTPLog())
	t.Cleanup(func() { _ = app.logf.Close() })
	_, err := io.WriteString(app.logf, "new")
	require.NoError(t, err)
	current := app.logf.CurrentFileName()
	require.True(t, strings.HasSuffix(current, ".1"))
	base := strings.TrimSuffix(current, ".1")
	require.Contains(t, dates, base)
	info, err := os.Stat(base)
	require.NoError(t, err)
	require.EqualValues(t, 1<<20, info.Size())
}

func Test_httpLogsCompression(t *testing.T) {
	logFile := filepath.Join(t.TempDir(), "access.log")
	app := &goBlog{cfg: &config{Server: &configServer{
		Logging: true, LogFile: logFile, LogCompress: true, LogMaxFiles: 2,
	}}}
	require.NoError(t, app.initHTTPLog())
	t.Cleanup(func() { _ = app.logf.Close() })

	content := strings.Repeat("GET /testpath HTTP/1.1\n", 1000)
	_, err := io.WriteString(app.logf, content)
	require.NoError(t, err)
	prev := app.logf.CurrentFileName()
	require.NoError(t, os.Chmod(prev, 0640))
	older := time.Now().Add(-time.Hour).Truncate(time.Second)
	require.NoError(t, os.Chtimes(prev, older, older))
	require.NoError(t, app.logf.Rotate())
	_, err = io.WriteString(app.logf, "active")
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		_, err := os.Stat(prev)
		return os.IsNotExist(err)
	}, 2*time.Second, 10*time.Millisecond)

	f, err := os.Open(prev + ".gz")
	require.NoError(t, err)
	defer f.Close()
	info, err := f.Stat()
	require.NoError(t, err)
	assert.True(t, info.ModTime().Equal(older))
	assert.Equal(t, os.FileMode(0640), info.Mode().Perm())
	zr, err := gzip.NewReader(f)
	require.NoError(t, err)
	defer zr.Close()
	got, err := io.ReadAll(zr)
	require.NoError(t, err)
	require.Equal(t, content, string(got))
	active, err := os.ReadFile(logFile)
	require.NoError(t, err)
	require.Equal(t, "active", string(active))

	second := app.logf.CurrentFileName()
	require.NoError(t, app.logf.Rotate())
	require.Eventually(t, func() bool {
		_, oldErr := os.Stat(prev + ".gz")
		_, newErr := os.Stat(second + ".gz")
		return os.IsNotExist(oldErr) && newErr == nil
	}, 2*time.Second, 10*time.Millisecond)
}

func Test_httpLogsCompressionAfterRestart(t *testing.T) {
	logFile := filepath.Join(t.TempDir(), "access.log")
	now := time.Now().UTC()
	today := logFile + now.Format(".20060102")
	dates := []string{
		logFile + now.AddDate(0, 0, -1).Format(".20060102"),
		today,
		logFile + now.AddDate(0, 0, 1).Format(".20060102"),
	}
	generation := today + ".2"
	stale := generation + ".gz.tmp-12345"
	unrelated := logFile + ".backup"
	paths := append(append([]string{}, dates...), generation, stale, unrelated)
	for _, path := range paths {
		require.NoError(t, os.WriteFile(path, []byte("before"), 0600))
	}

	app := &goBlog{cfg: &config{Server: &configServer{
		Logging: true, LogFile: logFile, LogCompress: true,
	}}}
	require.NoError(t, app.initHTTPLog())
	t.Cleanup(func() { _ = app.logf.Close() })
	_, err := io.WriteString(app.logf, "after")
	require.NoError(t, err)
	activePath := app.logf.CurrentFileName()
	require.Contains(t, dates, activePath)

	require.Eventually(t, func() bool {
		if _, err := os.Stat(stale); !os.IsNotExist(err) {
			return false
		}
		if _, err := os.Stat(generation + ".gz"); err != nil {
			return false
		}
		for _, date := range dates {
			if date == activePath {
				continue
			}
			if _, err := os.Stat(date); !os.IsNotExist(err) {
				return false
			}
			if _, err := os.Stat(date + ".gz"); err != nil {
				return false
			}
		}
		return true
	}, 2*time.Second, 10*time.Millisecond)
	require.FileExists(t, unrelated)
	active, err := os.ReadFile(activePath)
	require.NoError(t, err)
	require.Equal(t, "beforeafter", string(active))
}

type benchmarkHTTPWriter struct {
	header  http.Header
	status  int
	written int
}

func newBenchmarkHTTPWriter() *benchmarkHTTPWriter {
	return &benchmarkHTTPWriter{header: make(http.Header)}
}

func (w *benchmarkHTTPWriter) reset() {
	clear(w.header)
	w.status = 0
	w.written = 0
}

func (w *benchmarkHTTPWriter) Header() http.Header {
	return w.header
}

func (w *benchmarkHTTPWriter) Write(p []byte) (int, error) {
	w.written += len(p)
	return len(p), nil
}

func (w *benchmarkHTTPWriter) WriteHeader(code int) {
	w.status = code
}

func (w *benchmarkHTTPWriter) Flush() {}

func (w *benchmarkHTTPWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return nil, nil, http.ErrNotSupported
}

func (w *benchmarkHTTPWriter) ReadFrom(src io.Reader) (int64, error) {
	const n = 4
	w.written += n
	return n, nil
}

func (w *benchmarkHTTPWriter) WriteString(s string) (int, error) {
	w.written += len(s)
	return len(s), nil
}

func benchmarkHTTPHandler(b *testing.B, handler http.Handler) {
	b.Helper()
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		req := httptest.NewRequest(http.MethodGet, "/testpath", nil)
		req.RequestURI = "/testpath"
		req.Header.Set("Referer", "https://example.com/")
		req.Header.Set("User-Agent", "GoBlogTest/1.0")
		w := newBenchmarkHTTPWriter()
		for pb.Next() {
			w.reset()
			handler.ServeHTTP(w, req)
		}
	})
}

func Benchmark_httpLogs(b *testing.B) {
	handler := testHttpHandler()

	b.Run("Without logging", func(b *testing.B) {
		benchmarkHTTPHandler(b, handler)
	})

	for _, tc := range []struct {
		name    string
		maxSize int
	}{
		{name: "With logging", maxSize: 50},
		{name: "With logging - frequent rotation", maxSize: 1},
	} {
		b.Run(tc.name, func(b *testing.B) {
			app := &goBlog{cfg: &config{Server: &configServer{
				Logging:     true,
				LogFile:     filepath.Join(b.TempDir(), "access.log"),
				LogMaxSize:  tc.maxSize,
				LogMaxFiles: 30,
			}}}
			require.NoError(b, app.initHTTPLog())
			b.Cleanup(func() { _ = app.logf.Close() })
			benchmarkHTTPHandler(b, app.logMiddleware(handler))
		})
	}
}
