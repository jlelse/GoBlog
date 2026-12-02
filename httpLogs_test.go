package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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
}

func initTestHttpLogs(logFile string) (http.Handler, error) {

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

	err := app.initHTTPLog()
	if err != nil {
		return nil, err
	}

	return app.logMiddleware(testHttpHandler()), nil

}

func testHttpHandler() http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		_, _ = rw.Write([]byte("Test"))
	})
}

func Test_httpLogs(t *testing.T) {

	// Init

	logFile := filepath.Join(t.TempDir(), "access.log")
	handler, err := initTestHttpLogs(logFile)

	require.NoError(t, err)

	// Do fake request

	req := httptest.NewRequest(http.MethodGet, "/testpath", nil)
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	// Check response

	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "Test")

	// Check log

	logBytes, err := os.ReadFile(logFile)
	require.NoError(t, err)

	logString := string(logBytes)
	assert.Contains(t, logString, "GET /testpath")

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

	line := []byte(strings.Repeat("x", 1023) + "\n")
	for range 4096 {
		_, err := app.logf.Write(line)
		require.NoError(t, err)
	}

	assert.Eventually(t, func() bool {
		matches, err := filepath.Glob(logFile + ".*")
		require.NoError(t, err)
		if len(matches) != 2 {
			return false
		}
		for _, match := range matches {
			fi, err := os.Stat(match)
			require.NoError(t, err)
			if fi.Size() > 2*1024*1024 {
				return false
			}
		}
		return true
	}, 2*time.Second, 10*time.Millisecond)

	// The symlink still points to an existing file
	_, err := os.Stat(logFile)
	require.NoError(t, err)
}

func Test_removeOldLogFiles(t *testing.T) {
	dir := t.TempDir()
	names := []string{"a", "b", "c", "d"}
	for i, name := range names {
		path := filepath.Join(dir, "access.log."+name)
		require.NoError(t, os.WriteFile(path, []byte(name), 0644))
		modTime := time.Now().Add(time.Duration(i) * time.Hour)
		require.NoError(t, os.Chtimes(path, modTime, modTime))
	}

	removeOldLogFiles(filepath.Join(dir, "access.log.*"), 2, filepath.Join(dir, "access.log.d"))

	matches, err := filepath.Glob(filepath.Join(dir, "access.log.*"))
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{
		filepath.Join(dir, "access.log.c"),
		filepath.Join(dir, "access.log.d"),
	}, matches)
}

func Test_removeOldLogFilesKeepsCurrent(t *testing.T) {
	dir := t.TempDir()
	for i, name := range []string{"a", "b", "c"} {
		path := filepath.Join(dir, "access.log."+name)
		require.NoError(t, os.WriteFile(path, []byte(name), 0644))
		modTime := time.Now().Add(time.Duration(i) * time.Hour)
		require.NoError(t, os.Chtimes(path, modTime, modTime))
	}

	current := filepath.Join(dir, "access.log.a")
	removeOldLogFiles(filepath.Join(dir, "access.log.*"), 1, current)

	matches, err := filepath.Glob(filepath.Join(dir, "access.log.*"))
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{
		filepath.Join(dir, "access.log.a"),
		filepath.Join(dir, "access.log.c"),
	}, matches)
}

func benchmarkHTTPHandler(b *testing.B, handler http.Handler) {
	b.Helper()
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/testpath", nil))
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
