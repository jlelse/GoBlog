package rotatelog

import (
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func testWriter(t *testing.T, path string, opts Options) *Writer {
	t.Helper()
	w, err := New(path, opts)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, w.Close()) })
	return w
}

func (a *logArchive) compressFile(path string) error {
	return a.compressClosed(path, func() string { return "" })
}

func TestInterruptedPublication(t *testing.T) {
	logFile := filepath.Join(t.TempDir(), "access.log")
	now := time.Now().UTC()
	today := logFile + now.Format(".20060102")
	yesterday := logFile + now.AddDate(0, 0, -1).Format(".20060102")
	var archive logArchive
	for _, path := range []string{today, yesterday} {
		require.NoError(t, os.WriteFile(path, []byte("before"), 0640))
		require.NoError(t, archive.compressFile(path))
		require.NoError(t, os.Link(path+".gz", path+".gz.tmp-123"))
		require.NoError(t, os.WriteFile(path, []byte("before"), 0640))
		require.NoError(t, os.Link(path, path+".gz.tmp-123.src"))
	}
	w := testWriter(t, logFile, Options{Compress: true})
	w.now = func() time.Time { return now }
	_, err := io.WriteString(w, "after")
	require.NoError(t, err)
	require.NoError(t, w.Close())
	files, err := filepath.Glob(logFile + ".*")
	require.NoError(t, err)
	require.ElementsMatch(t, []string{yesterday + ".gz", today}, files)
	requireLogContent(t, yesterday+".gz", "before")
	active, err := os.ReadFile(logFile)
	require.NoError(t, err)
	require.Equal(t, "beforeafter", string(active))
}

func TestRotationAfterInterruptedPublication(t *testing.T) {
	logFile := filepath.Join(t.TempDir(), "access.log")
	now := time.Now().UTC()
	path := logFile + now.Format(".20060102")
	tmp := path + ".gz.tmp-123"
	var archive logArchive
	require.NoError(t, os.WriteFile(path, []byte("before"), 0600))
	require.NoError(t, os.Link(path, tmp+".src"))
	require.NoError(t, archive.compressFile(path))
	require.NoError(t, os.Link(path+".gz", tmp))
	require.NoError(t, os.Link(tmp+".src", path))

	w := testWriter(t, logFile, Options{Compress: true})
	w.now = func() time.Time { return now }
	_, err := io.WriteString(w, "after")
	require.NoError(t, err)
	require.NoError(t, w.Rotate())
	require.NoError(t, w.Close())
	files, err := filepath.Glob(logFile + ".*")
	require.NoError(t, err)
	require.ElementsMatch(t, []string{w.CurrentFileName(), path + ".gz"}, files)
	requireLogContent(t, path+".gz", "beforeafter")
}

func TestQueuedPathReusedAfterClockChange(t *testing.T) {
	path := filepath.Join(t.TempDir(), "access.log")
	w := testWriter(t, path, Options{})
	now := time.Now().UTC()
	w.now = func() time.Time { return now }
	_, err := io.WriteString(w, "previous")
	require.NoError(t, err)
	queued := w.CurrentFileName()
	now = now.AddDate(0, 0, 1)
	require.NoError(t, w.Rotate())
	var archive logArchive
	require.NoError(t, archive.compressClosed(queued, w.CurrentFileName))
	now = now.AddDate(0, 0, -1)
	_, err = io.WriteString(w, "new")
	require.NoError(t, err)
	require.Equal(t, queued, w.CurrentFileName())
	require.NoError(t, archive.compressClosed(queued, w.CurrentFileName))
	requireLogContent(t, queued+".gz", "previous")
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, "new", string(data))
}

func requireLogContent(t *testing.T, path, want string) {
	t.Helper()
	f, err := os.Open(path)
	require.NoError(t, err)
	defer f.Close()
	zr, err := gzip.NewReader(f)
	require.NoError(t, err)
	defer zr.Close()
	got, err := io.ReadAll(zr)
	require.NoError(t, err)
	require.Equal(t, want, string(got))
}

func TestRecreatedSource(t *testing.T) {
	for _, marker := range []bool{false, true} {
		t.Run(fmt.Sprintf("marker=%t", marker), func(t *testing.T) {
			logFile := filepath.Join(t.TempDir(), "access.log")
			now := time.Now().UTC()
			path := logFile + now.Format(".20060102")
			tmp := path + ".gz.tmp-123"
			var archive logArchive
			require.NoError(t, os.WriteFile(path, []byte("same"), 0600))
			if marker {
				require.NoError(t, os.Link(path, tmp+".src"))
			}
			require.NoError(t, archive.compressFile(path))
			require.NoError(t, os.Link(path+".gz", tmp))
			published, err := os.Stat(path + ".gz")
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(path, []byte("same"), 0600))
			w := testWriter(t, logFile, Options{Compress: true})
			w.now = func() time.Time { return now }
			_, err = io.WriteString(w, "more")
			require.NoError(t, err)
			require.NoError(t, w.Close())
			files, err := filepath.Glob(logFile + ".*")
			require.NoError(t, err)
			require.ElementsMatch(t, []string{path, path + ".gz"}, files)
			got, err := os.Stat(path + ".gz")
			require.NoError(t, err)
			require.True(t, os.SameFile(published, got))
		})
	}
}

func TestUnsupportedLinkErrors(t *testing.T) {
	for _, err := range []error{errors.ErrUnsupported, os.ErrPermission, syscall.Errno(1), syscall.Errno(18)} {
		assert.True(t, isUnsupportedLinkError(&os.LinkError{Op: "link", Err: err}))
	}
	assert.False(t, isUnsupportedLinkError(&fs.PathError{Op: "open", Err: os.ErrPermission}))
	assert.False(t, isUnsupportedLinkError(&os.LinkError{Op: "link", Err: os.ErrNotExist}))
	assert.False(t, isUnsupportedLinkError(&os.LinkError{Op: "link", Err: errors.New("other")}))
}

func TestRecoveryKeepsOldLogs(t *testing.T) {
	logFile := filepath.Join(t.TempDir(), "access.log")
	now := time.Now().UTC()
	stamp := now.AddDate(-1, 0, 0)
	old := logFile + stamp.Format(".20060102")
	for _, path := range []string{old, old + ".1.gz", logFile + ".backup"} {
		require.NoError(t, os.WriteFile(path, []byte("old"), 0600))
		require.NoError(t, os.Chtimes(path, stamp, stamp))
	}
	today := logFile + now.Format(".20060102")
	require.NoError(t, os.WriteFile(today+"_lock", nil, 0644))
	require.NoError(t, os.Symlink(filepath.Base(today), today+"_symlink"))
	w := testWriter(t, logFile, Options{Compress: true})
	w.now = func() time.Time { return now }
	_, err := io.WriteString(w, "active")
	require.NoError(t, err)
	require.NoError(t, w.Close())
	files, err := filepath.Glob(logFile + ".*")
	require.NoError(t, err)
	require.ElementsMatch(t, []string{today, old + ".gz", old + ".1.gz", logFile + ".backup"}, files)
	requireLogContent(t, old+".gz", "old")
	require.FileExists(t, logFile)
}

func Test_finishLogPublicationRollsBackOnRemovalFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "access.log.20261215")
	// A non-empty directory makes removal fail even when running as root.
	require.NoError(t, os.Mkdir(path, 0700))
	require.NoError(t, os.WriteFile(filepath.Join(path, "entry"), []byte("original"), 0600))
	dest := path + ".1.gz"
	tmp := path + ".gz.tmp-123"
	require.NoError(t, os.WriteFile(path+".gz", []byte("earlier"), 0600))
	require.NoError(t, os.WriteFile(tmp, []byte("new"), 0600))
	require.NoError(t, os.WriteFile(tmp+".src", []byte("original"), 0600))
	require.NoError(t, os.Link(tmp, dest))

	require.Error(t, finishLogPublication(path, dest, tmp))
	require.FileExists(t, filepath.Join(path, "entry"))
	require.FileExists(t, path+".gz")
	require.NoFileExists(t, dest)
	require.NoFileExists(t, tmp)
	require.NoFileExists(t, tmp+".src")
}

func TestRetentionAfterDisablingCompression(t *testing.T) {
	logFile := filepath.Join(t.TempDir(), "access.log")
	now := time.Now().UTC()
	oldest := logFile + now.AddDate(0, 0, -2).Format(".20060102.gz")
	previous := logFile + now.AddDate(0, 0, -1).Format(".20060102")
	for i, path := range []string{oldest, previous, previous + ".gz.tmp-123"} {
		require.NoError(t, os.WriteFile(path, []byte("log"), 0600))
		stamp := now.Add(time.Duration(i-3) * time.Hour)
		require.NoError(t, os.Chtimes(path, stamp, stamp))
	}
	w := testWriter(t, logFile, Options{MaxFiles: 2})
	_, err := io.WriteString(w, "active")
	require.NoError(t, err)
	require.NoError(t, w.Close())
	require.NoFileExists(t, oldest)
	require.FileExists(t, previous)
	require.FileExists(t, w.CurrentFileName())
}

func Test_compressLogFileReusedName(t *testing.T) {
	path := filepath.Join(t.TempDir(), "access.log.20261215")
	require.NoError(t, os.WriteFile(path+".gz", []byte("existing"), 0600))
	require.NoError(t, os.WriteFile(path, []byte("new"), 0600))
	var archive logArchive
	require.NoError(t, archive.compressFile(path))
	got, err := os.ReadFile(path + ".gz")
	require.NoError(t, err)
	assert.Equal(t, "existing", string(got))
	assert.FileExists(t, path+".1.gz")
}

func TestRecoverAndPruneSamePass(t *testing.T) {
	base := filepath.Join(t.TempDir(), "access.log")
	previous := base + ".20260101"
	active := base + ".20260102"
	marker := previous + ".gz.tmp-123.src"
	for _, path := range []string{previous, marker, active} {
		require.NoError(t, os.WriteFile(path, []byte("entry"), 0600))
	}
	var archive logArchive
	archive.removeOldLogFiles(base, 1, func() string { return active })
	require.NoFileExists(t, marker)
	require.NoFileExists(t, previous)
	require.FileExists(t, active)
}

func Test_removeOldLogFiles(t *testing.T) {
	dir := t.TempDir()
	names := []string{"20260101", "20260102.1.2.gz", "20260103.gz", "20260104"}
	for i, name := range names {
		path := filepath.Join(dir, "access.log."+name)
		require.NoError(t, os.WriteFile(path, []byte(name), 0644))
		modTime := time.Now().Add(time.Duration(i) * time.Hour)
		require.NoError(t, os.Chtimes(path, modTime, modTime))
	}

	var archive logArchive
	archive.removeOldLogFiles(filepath.Join(dir, "access.log"), 2, func() string { return filepath.Join(dir, "access.log.20260104") })

	matches, err := filepath.Glob(filepath.Join(dir, "access.log.*"))
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{
		filepath.Join(dir, "access.log.20260103.gz"),
		filepath.Join(dir, "access.log.20260104"),
	}, matches)
}

func Test_removeOldLogFilesRotationDuringScan(t *testing.T) {
	base := filepath.Join(t.TempDir(), "access.log")
	oldest, newest := base+".20260101", base+".20260102"
	require.NoError(t, os.WriteFile(oldest, nil, 0600))
	require.NoError(t, os.WriteFile(newest, nil, 0600))
	stamp := time.Now().Add(-time.Hour)
	require.NoError(t, os.Chtimes(oldest, stamp, stamp))
	current := base + ".20260103"
	var archive logArchive
	closed := archive.removeOldLogFiles(base, 2, func() string {
		require.NoError(t, os.Chtimes(oldest, stamp.Add(2*time.Hour), stamp.Add(2*time.Hour)))
		require.NoError(t, os.WriteFile(current, nil, 0600))
		return current
	})
	require.Equal(t, []string{oldest}, closed)
	require.NoFileExists(t, newest)
}

func Test_removeOldLogFilesEqualTimestamps(t *testing.T) {
	base := filepath.Join(t.TempDir(), "access.log")
	current := base + ".20260101.11"
	stamp := time.Now().Truncate(time.Second)
	for _, path := range []string{base + ".20260101.2.gz", base + ".20260101.10.gz", current} {
		require.NoError(t, os.WriteFile(path, nil, 0600))
		require.NoError(t, os.Chtimes(path, stamp, stamp))
	}
	var archive logArchive
	archive.removeOldLogFiles(base, 2, func() string { return current })
	require.FileExists(t, current)
	require.FileExists(t, base+".20260101.10.gz")
	require.NoFileExists(t, base+".20260101.2.gz")
}

func TestActiveFileChangesDuringMetadataScan(t *testing.T) {
	base := filepath.Join(t.TempDir(), "access.log")
	prev := base + ".20260101"
	next := prev + ".1"
	require.NoError(t, os.WriteFile(prev, []byte("previous"), 0600))
	require.NoError(t, os.WriteFile(next, nil, 0600))
	var archive logArchive
	active := prev
	closed := archive.removeOldLogFiles(base, 1, func() string {
		old := active
		active = next
		return old
	})
	require.Empty(t, closed)
	require.FileExists(t, next)
	require.NoFileExists(t, prev)
}

func Test_removeOldLogFilesKeepsCurrent(t *testing.T) {
	dir := t.TempDir()
	for i, name := range []string{"20260101", "20260102", "20260103"} {
		path := filepath.Join(dir, "access.log."+name)
		require.NoError(t, os.WriteFile(path, []byte(name), 0644))
		modTime := time.Now().Add(time.Duration(i) * time.Hour)
		require.NoError(t, os.Chtimes(path, modTime, modTime))
	}

	current := filepath.Join(dir, "access.log.20260101")
	var archive logArchive
	archive.removeOldLogFiles(filepath.Join(dir, "access.log"), 1, func() string { return dir + "/./access.log.20260101" })

	matches, err := filepath.Glob(filepath.Join(dir, "access.log.*"))
	require.NoError(t, err)
	assert.Equal(t, []string{current}, matches)
}

type logByteCounter int64

func (n *logByteCounter) Write(p []byte) (int, error) {
	*n += logByteCounter(len(p))
	return len(p), nil
}

func BenchmarkLogCompression(b *testing.B) {
	for _, mb := range []int{1, 50} {
		b.Run(fmt.Sprintf("%dMiB", mb), func(b *testing.B) {
			path := filepath.Join(b.TempDir(), "sample")
			var data strings.Builder
			size := mb << 20
			data.Grow(size + 256)
			for i := 0; data.Len() < size; i++ {
				fmt.Fprintf(&data, `- - - [15/Dec/2026:12:%02d:%02d +0000] "GET /posts/%d HTTP/1.1" 200 %d "https://example.com/" "Mozilla/5.0 (X11; Linux x86_64) Firefox/137.0"`+"\n", i/600%60, i/10%60, i%997, 1000+i%7919)
			}
			require.NoError(b, os.WriteFile(path, []byte(data.String()[:size]), 0600))
			src, err := os.Open(path)
			require.NoError(b, err)
			defer src.Close()
			var archive logArchive
			for _, tc := range []struct {
				name     string
				compress func(io.Writer, io.Reader) error
			}{
				{"stdlib", func(dst io.Writer, src io.Reader) error {
					zw := gzip.NewWriter(dst)
					_, err := io.Copy(zw, src)
					return errors.Join(err, zw.Close())
				}},
				{"archive", archive.compress},
			} {
				b.Run(tc.name, func(b *testing.B) {
					b.ReportAllocs()
					b.SetBytes(int64(size))
					var written logByteCounter
					for b.Loop() {
						if _, err := src.Seek(0, io.SeekStart); err != nil {
							b.Fatal(err)
						}
						if err := tc.compress(&written, src); err != nil {
							b.Fatal(err)
						}
					}
					b.ReportMetric(float64(written)/float64(b.N), "compressed-B/op")
				})
			}
		})
	}
}
