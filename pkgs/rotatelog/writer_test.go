package rotatelog

import (
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDailyRotation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "subdir", "access.log")
	w := testWriter(t, path, Options{Compress: true})
	now := time.Date(2026, 12, 31, 18, 59, 59, 0, time.FixedZone("EST", -5*3600))
	w.now = func() time.Time { return now }
	_, err := io.WriteString(w, "yesterday")
	require.NoError(t, err)
	now = now.Add(time.Second)
	_, err = io.WriteString(w, "today")
	require.NoError(t, err)
	require.NoError(t, w.Close())
	requireLogContent(t, path+".20261231.gz", "yesterday")
	target, err := os.Readlink(path)
	require.NoError(t, err)
	require.Equal(t, "access.log.20270101", target)
	got, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, "today", string(got))
}

func TestResumeGenerationAndSizeBoundary(t *testing.T) {
	path := filepath.Join(t.TempDir(), "access.log")
	opts := Options{MaxBytes: 5}
	w := testWriter(t, path, opts)
	for _, line := range []string{"1234", "ab"} {
		_, err := io.WriteString(w, line)
		require.NoError(t, err)
	}
	generation := w.CurrentFileName()
	require.True(t, strings.HasSuffix(generation, ".1"))
	require.NoError(t, w.Close())
	w = testWriter(t, path, opts)
	_, err := io.WriteString(w, "cde")
	require.NoError(t, err)
	require.Equal(t, generation, w.CurrentFileName())
	_, err = io.WriteString(w, "oversized")
	require.NoError(t, err)
	require.NoError(t, w.Close())
	got, err := os.ReadFile(generation)
	require.NoError(t, err)
	require.Equal(t, "abcde", string(got))
	got, err = os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, "oversized", string(got))
}

func TestConcurrentWrites(t *testing.T) {
	path := filepath.Join(t.TempDir(), "access.log")
	w := testWriter(t, path, Options{MaxBytes: 128, Compress: true})
	var wg sync.WaitGroup
	var want []string
	for i := range 8 {
		for j := range 100 {
			want = append(want, fmt.Sprintf("%d:%d", i, j))
		}
		wg.Go(func() {
			for j := range 100 {
				_, err := fmt.Fprintf(w, "%d:%d\n", i, j)
				assert.NoError(t, err)
			}
		})
	}
	wg.Wait()
	require.NoError(t, w.Close())
	files, err := filepath.Glob(path + ".*")
	require.NoError(t, err)
	var got []string
	for _, file := range files {
		f, err := os.Open(file)
		require.NoError(t, err)
		var r io.Reader = f
		if file != w.CurrentFileName() {
			require.True(t, strings.HasSuffix(file, ".gz"))
			zr, err := gzip.NewReader(f)
			require.NoError(t, err)
			r = zr
		}
		data, err := io.ReadAll(r)
		require.NoError(t, err)
		require.NoError(t, f.Close())
		require.LessOrEqual(t, len(data), 128)
		got = append(got, strings.Fields(string(data))...)
	}
	require.ElementsMatch(t, want, got)
}

var errNoSpace = errors.New("no space left on device")

type fullDisk struct{ *os.File }

func (f fullDisk) Write(p []byte) (int, error) {
	n, err := f.File.Write(p[:len(p)/2])
	if err != nil {
		return n, err
	}
	return n, errNoSpace
}

func TestPartialWriteRollback(t *testing.T) {
	f, err := os.OpenFile(filepath.Join(t.TempDir(), "log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	require.NoError(t, err)
	defer f.Close()
	size, err := f.WriteString("first\n")
	require.NoError(t, err)
	n, err := writeEntry(fullDisk{f}, int64(size), []byte("incomplete\n"))
	require.ErrorIs(t, err, errNoSpace)
	require.Zero(t, n)
	_, err = f.WriteString("last\n")
	require.NoError(t, err)
	got, err := os.ReadFile(f.Name())
	require.NoError(t, err)
	require.Equal(t, "first\nlast\n", string(got))
}

func TestCloseBeforeWrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "access.log")
	w := testWriter(t, path, Options{})
	require.NoError(t, w.Close())
	require.ErrorIs(t, w.Rotate(), os.ErrClosed)
	_, err := w.Write([]byte("late"))
	require.ErrorIs(t, err, os.ErrClosed)
	require.NoFileExists(t, path)
}

func TestPreserveUnrelatedFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "access.log")
	require.NoError(t, os.WriteFile(path, []byte("existing"), 0600))
	_, err := New(path, Options{})
	require.Error(t, err)
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, "existing", string(data))
}

func TestExclusiveOwnership(t *testing.T) {
	path := filepath.Join(t.TempDir(), "access.log")
	w := testWriter(t, path, Options{})
	_, err := io.WriteString(w, "a")
	require.NoError(t, err)
	_, err = New(path, Options{})
	require.Error(t, err)
	require.NoError(t, w.Close())
	next := testWriter(t, path, Options{})
	_, err = io.WriteString(next, "b")
	require.NoError(t, err)
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, "ab", string(data))
}

func TestStartupPrunesBeforeFirstWrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "access.log")
	previous := path + ".20260101.3"
	require.NoError(t, os.Symlink(filepath.Base(previous), path))
	stamp := time.Now().Add(-time.Hour)
	for _, file := range []string{previous, path + ".20260102.gz", path + ".20260103"} {
		require.NoError(t, os.WriteFile(file, []byte("history"), 0600))
		stamp = stamp.Add(time.Minute)
		require.NoError(t, os.Chtimes(file, stamp, stamp))
	}
	w := testWriter(t, path, Options{MaxFiles: 2})
	require.Empty(t, w.CurrentFileName())
	require.NoFileExists(t, previous)
	require.FileExists(t, path+".20260103")
	require.FileExists(t, path+".20260102.gz")
	link, err := os.Readlink(path)
	require.NoError(t, err)
	require.Equal(t, "access.log.20260103", link)
}

func TestResumeAfterFailedSymlinkUpdate(t *testing.T) {
	for _, maxFiles := range []int{0, 1} {
		t.Run(fmt.Sprintf("maxFiles=%d", maxFiles), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "access.log")
			now := time.Now().UTC()
			base := path + now.Format(".20060102")
			require.NoError(t, os.WriteFile(base+".3", []byte("old"), 0600))
			require.NoError(t, os.WriteFile(base+".4", []byte("new"), 0600))
			require.NoError(t, os.Symlink(filepath.Base(base)+".3", path))
			w := testWriter(t, path, Options{MaxFiles: maxFiles})
			w.now = func() time.Time { return now }
			if maxFiles > 0 {
				require.NoFileExists(t, base+".3")
			} else {
				require.FileExists(t, base+".3")
			}
			require.FileExists(t, path)
			_, err := io.WriteString(w, " entry")
			require.NoError(t, err)
			require.NoError(t, w.Close())
			require.Equal(t, base+".4", w.CurrentFileName())
			content, err := os.ReadFile(path)
			require.NoError(t, err)
			require.Equal(t, "new entry", string(content))
		})
	}
}

func TestRetryRecoveryWithoutWorker(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "access.log")
	tmp := path + ".20260101.gz.tmp-123"
	require.NoError(t, os.WriteFile(tmp, []byte("partial"), 0600))
	require.NoError(t, os.Chmod(dir, 0300))
	t.Cleanup(func() { _ = os.Chmod(dir, 0700) })
	if _, err := os.ReadDir(dir); err == nil {
		t.Skip("process can read directories without read permission")
	}
	w := testWriter(t, path, Options{})
	require.FileExists(t, tmp)
	require.NoError(t, os.Chmod(dir, 0700))
	_, err := io.WriteString(w, "active")
	require.NoError(t, err)
	require.NoFileExists(t, tmp)
	require.Nil(t, w.work)
}

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

func unreadableOldLog(t *testing.T, path string) (string, *lockedBuffer) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("permission checks are bypassed by root")
	}
	old := path + time.Now().UTC().AddDate(0, 0, -1).Format(".20060102")
	require.NoError(t, os.WriteFile(old, []byte("old"), 0000))
	if f, err := os.Open(old); err == nil {
		_ = f.Close()
		t.Skip("process can read without permissions")
	}
	previousLog := log.Writer()
	logs := &lockedBuffer{}
	log.SetOutput(logs)
	t.Cleanup(func() { log.SetOutput(previousLog) })
	return old, logs
}

func TestCompressionRetryAfterBackoff(t *testing.T) {
	path := filepath.Join(t.TempDir(), "access.log")
	old, logs := unreadableOldLog(t, path)
	w := testWriter(t, path, Options{Compress: true, MaxBytes: 4})
	w.retryDelay = 100 * time.Millisecond
	_, err := io.WriteString(w, "aaaa")
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		return strings.Contains(logs.String(), "Access log maintenance:")
	}, time.Second, time.Millisecond)
	require.NoError(t, os.Chmod(old, 0600))
	require.Eventually(t, func() bool {
		_, gzErr := os.Stat(old + ".gz")
		_, plainErr := os.Stat(old)
		return gzErr == nil && os.IsNotExist(plainErr)
	}, 2*time.Second, 5*time.Millisecond)
}

func TestUnlimitedRetrySkipsDirectoryScan(t *testing.T) {
	path := filepath.Join(t.TempDir(), "access.log")
	old, logs := unreadableOldLog(t, path)
	w := testWriter(t, path, Options{Compress: true, MaxBytes: 4})
	w.retryDelay = 500 * time.Millisecond
	_, err := io.WriteString(w, "aaaa")
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		return strings.Contains(logs.String(), "Access log maintenance:")
	}, time.Second, time.Millisecond)
	require.NoError(t, os.Chmod(old, 0600))
	closed := w.CurrentFileName()
	require.NoError(t, w.Rotate())
	oldDay, err := time.Parse("20060102", strings.TrimPrefix(old, path+"."))
	require.NoError(t, err)
	sentinel := path + oldDay.AddDate(0, 0, -1).Format(".20060102")
	require.NoError(t, os.WriteFile(sentinel, []byte("sentinel"), 0600))
	require.Eventually(t, func() bool {
		for _, plain := range []string{old, closed} {
			if _, err := os.Stat(plain + ".gz"); err != nil {
				return false
			}
			if _, err := os.Stat(plain); !os.IsNotExist(err) {
				return false
			}
		}
		return true
	}, 2*time.Second, 5*time.Millisecond)
	require.NoFileExists(t, sentinel+".gz")
	require.FileExists(t, sentinel)
}

func TestCompressionBackoffDuringRescan(t *testing.T) {
	path := filepath.Join(t.TempDir(), "access.log")
	old, logs := unreadableOldLog(t, path)
	w := testWriter(t, path, Options{Compress: true, MaxBytes: 4, MaxFiles: 3})
	w.retryDelay = time.Hour
	_, err := io.WriteString(w, "aaaa")
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		return strings.Contains(logs.String(), "Access log maintenance:")
	}, time.Second, time.Millisecond)
	require.NoError(t, os.Chmod(old, 0600))
	require.NoError(t, w.Rotate())
	require.Never(t, func() bool {
		_, err := os.Stat(old + ".gz")
		return err == nil
	}, 100*time.Millisecond, 5*time.Millisecond)
	require.FileExists(t, old)
}

func TestUnlimitedCompressionBurst(t *testing.T) {
	path := filepath.Join(t.TempDir(), "access.log")
	w := testWriter(t, path, Options{Compress: true, MaxBytes: 4})
	for i := range 300 {
		_, err := fmt.Fprintf(w, "%04d", i)
		require.NoError(t, err)
	}
	require.NoError(t, w.Close())
	files, err := filepath.Glob(path + ".*.gz")
	require.NoError(t, err)
	require.Len(t, files, 299)
	got, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, "0299", string(got))
}

func TestLinkCollisionDoesNotLoseWrites(t *testing.T) {
	path := filepath.Join(t.TempDir(), "access.log")
	w := testWriter(t, path, Options{})
	now := time.Now().UTC()
	w.now = func() time.Time { return now }
	tmp := path + now.Format(".20060102") + "_symlink"
	require.NoError(t, os.WriteFile(tmp, []byte("unrelated"), 0600))
	_, err := io.WriteString(w, "first")
	require.NoError(t, err)
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, "first", string(data))
	require.NoError(t, os.Remove(path))
	require.NoError(t, os.WriteFile(path, []byte("unrelated"), 0600))
	require.NoError(t, w.Rotate())
	_, err = io.WriteString(w, "second")
	require.NoError(t, err)
	data, err = os.ReadFile(w.CurrentFileName())
	require.NoError(t, err)
	require.Equal(t, "second", string(data))
	for _, file := range []string{tmp, path} {
		data, err = os.ReadFile(file)
		require.NoError(t, err)
		require.Equal(t, "unrelated", string(data))
	}
	require.NoError(t, os.Remove(path))
	_, err = io.WriteString(w, "record")
	require.NoError(t, err)
	data, err = os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, "secondrecord", string(data))
}

func BenchmarkUnlimitedRotation(b *testing.B) {
	for _, history := range []int{0, 10000} {
		b.Run(fmt.Sprintf("%d_archives", history), func(b *testing.B) {
			path := filepath.Join(b.TempDir(), "access.log")
			for i := range history {
				require.NoError(b, os.WriteFile(fmt.Sprintf("%s.20200101.%d.gz", path, i), nil, 0600))
			}
			old := path + ".20200102"
			require.NoError(b, os.WriteFile(old, []byte("warmup"), 0600))
			w, err := New(path, Options{Compress: true, MaxBytes: 128})
			require.NoError(b, err)
			b.Cleanup(func() { _ = w.Close() })
			entry := make([]byte, 128)
			_, err = w.Write(entry)
			require.NoError(b, err)
			require.Eventually(b, func() bool {
				_, err := os.Stat(old)
				return os.IsNotExist(err)
			}, 5*time.Second, time.Millisecond)
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				if _, err := w.Write(entry); err != nil {
					b.Fatal(err)
				}
			}
			require.NoError(b, w.Close())
		})
	}
}
