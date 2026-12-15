package rotatelog

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/klauspost/compress/gzip"
)

type logArchive struct {
	writer    *gzip.Writer
	buf       []byte
	lastError time.Time
	retry     bool
}

func (a *logArchive) report(err error) {
	a.retry = true
	a.logError(err)
}

func (a *logArchive) logError(err error) {
	if time.Since(a.lastError) >= time.Minute {
		log.Println("Access log maintenance:", err)
		a.lastError = time.Now()
	}
}

var logSuffix = regexp.MustCompile(`^\d{8}(\.\d+)?$`)
var logArchiveSuffix = regexp.MustCompile(`^\d{8}(\.\d+){0,2}\.gz$`)
var logTempSuffix = regexp.MustCompile(`^(\d{8}(?:\.\d+)?)\.gz\.tmp-\d+(\.src)?$`)
var validLinkID = regexp.MustCompile(`^\.\d+$`)

// Recover interrupted publications before reuse. Retry any failed cleanup on rotation.
func (a *logArchive) scan(logFile string, startup bool) []os.DirEntry {
	a.retry = false
	dir, prefix := filepath.Dir(logFile), filepath.Base(logFile)+"."
	entries, err := os.ReadDir(dir)
	if err != nil {
		a.report(err)
		return nil
	}
	rescan := false
	for _, entry := range entries {
		suffix, ok := strings.CutPrefix(entry.Name(), prefix)
		if !ok {
			continue
		}
		if !strings.Contains(suffix, ".gz.tmp-") && (!startup || !strings.Contains(suffix, "_")) {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		if match := logTempSuffix.FindStringSubmatch(suffix); match != nil && entry.Type().IsRegular() {
			rescan = true
			if match[2] == "" {
				err = recoverLogTemp(dir, prefix+match[1], path, entries)
			} else if _, statErr := os.Lstat(strings.TrimSuffix(path, ".src")); os.IsNotExist(statErr) {
				err = os.Remove(path)
			} else {
				if statErr != nil {
					a.report(statErr)
				}
				continue
			}
			if err != nil && !os.IsNotExist(err) {
				a.report(err)
			}
			continue
		}
		if !startup {
			continue
		}
		switch {
		case strings.HasSuffix(suffix, "_lock") && logSuffix.MatchString(strings.TrimSuffix(suffix, "_lock")):
			if info, err := entry.Info(); err != nil || !info.Mode().IsRegular() || info.Size() != 0 {
				continue
			}
		case strings.Contains(suffix, "_symlink"):
			base, id, _ := strings.Cut(suffix, "_symlink")
			if !logSuffix.MatchString(base) || (id != "" && !validLinkID.MatchString(id)) {
				continue
			}
			if target, err := os.Readlink(path); err != nil || target != prefix+base {
				continue
			}
		default:
			continue
		}
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			a.report(err)
		}
	}
	if rescan {
		entries, err = os.ReadDir(dir)
		if err != nil {
			a.report(err)
			return nil
		}
	}
	return entries
}

func recoverLogTemp(dir, base, tmp string, entries []os.DirEntry) error {
	info, err := os.Lstat(tmp)
	if err != nil {
		return err
	}
	path := filepath.Join(dir, base)
	// Both hard links must match. A restart can recreate the same name and content.
	original, err := os.Lstat(tmp + ".src")
	if os.IsNotExist(err) {
		return os.Remove(tmp)
	}
	if err != nil {
		return err
	}
	current, err := os.Lstat(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if !os.SameFile(original, current) {
		return errors.Join(os.Remove(tmp), os.Remove(tmp+".src"))
	}
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), base+".") || !strings.HasSuffix(entry.Name(), ".gz") {
			continue
		}
		dest, err := entry.Info()
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		if !os.SameFile(info, dest) {
			continue
		}
		// The original append-only log is still present. Roll back this publication
		// and let normal rotation compress it again if it is still needed.
		if err := os.Remove(filepath.Join(dir, entry.Name())); err != nil {
			return err
		}
		break
	}
	return errors.Join(os.Remove(tmp), os.Remove(tmp+".src"))
}

func (a *logArchive) compress(dst io.Writer, src io.Reader) error {
	if a.writer == nil {
		a.writer = gzip.NewWriter(dst)
	} else {
		a.writer.Reset(dst)
	}
	if a.buf == nil {
		a.buf = make([]byte, 32*1024)
	}
	// Hide os.File.WriteTo so the copy uses the reusable buffer.
	_, err := io.CopyBuffer(a.writer, struct{ io.Reader }{src}, a.buf)
	return errors.Join(err, a.writer.Close())
}

func (a *logArchive) compressClosed(path string, current func() string) error {
	src, err := os.Open(path)
	if err != nil {
		return err
	}
	closed := false
	defer func() {
		if !closed {
			_ = src.Close()
		}
	}()
	// A scan may already have archived a queued path. Check after opening it
	// in case a clock change allowed the writer to reuse the name.
	if path == current() {
		return nil
	}
	info, err := src.Stat()
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".gz.tmp-*")
	if err != nil {
		return err
	}
	published := false
	defer func() {
		if !published {
			_ = os.Remove(tmp.Name())
			_ = os.Remove(tmp.Name() + ".src")
		}
	}()
	if err := errors.Join(a.compress(tmp, src), tmp.Sync(), tmp.Close()); err != nil {
		return err
	}
	// Close the source before linking or unlinking it; Windows blocks both while open.
	closed = true
	if err := src.Close(); err != nil {
		return err
	}
	if err := os.Link(path, tmp.Name()+".src"); err != nil {
		return err
	}
	marker, err := os.Lstat(tmp.Name() + ".src")
	if err != nil {
		return err
	}
	if !os.SameFile(info, marker) {
		return errors.New("log source changed during compression")
	}
	if err := os.Chmod(tmp.Name(), info.Mode().Perm()); err != nil {
		return err
	}
	if err := os.Chtimes(tmp.Name(), info.ModTime(), info.ModTime()); err != nil {
		return err
	}
	// A restart can reuse a dated filename. Publish without replacing an earlier archive.
	dest := path + ".gz"
	for i := 1; ; i++ {
		err := os.Link(tmp.Name(), dest)
		if err == nil {
			published = true
			err = finishLogPublication(path, dest, tmp.Name())
			if err != nil {
				// Resolve both publication links before retrying any queued path.
				a.retry = true
			}
			return err
		}
		if !os.IsExist(err) {
			return err
		}
		dest = fmt.Sprintf("%s.%d.gz", path, i)
	}
}

func finishLogPublication(path, dest, tmp string) error {
	removed, err := syncAndRemove(path)
	if err != nil {
		if removed {
			// The original is gone, so keep the archive and recovery marker.
			return err
		}
		// If rollback also fails, keep the temporary link for startup recovery.
		if rollbackErr := os.Remove(dest); rollbackErr != nil && !os.IsNotExist(rollbackErr) {
			return errors.Join(err, rollbackErr)
		}
		return errors.Join(err, os.Remove(tmp), os.Remove(tmp+".src"))
	}
	return errors.Join(os.Remove(tmp), os.Remove(tmp+".src"))
}

func syncDir(f *os.File) error {
	err := f.Sync()
	// Some platforms and filesystems cannot sync directories.
	if errors.Is(err, fs.ErrPermission) || errors.Is(err, errors.ErrUnsupported) {
		return nil
	}
	return err
}

func isUnsupportedLinkError(err error) bool {
	var linkErr *os.LinkError
	if !errors.As(err, &linkErr) {
		return false
	}
	if errors.Is(err, errors.ErrUnsupported) || errors.Is(err, fs.ErrPermission) {
		return true
	}
	const (
		windowsInvalidFunction = syscall.Errno(1)
		unixCrossDeviceLink    = syscall.Errno(18)
	)
	var errno syscall.Errno
	if errors.As(err, &errno) {
		// These permanent link failures have no portable sentinel error.
		return errno == windowsInvalidFunction || errno == unixCrossDeviceLink
	}
	return false
}

// Make the archive durable before unlinking the original, then persist the unlink
// before removing the recovery marker.
func syncAndRemove(path string) (bool, error) {
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return false, err
	}
	defer dir.Close()
	if err := syncDir(dir); err != nil {
		return false, err
	}
	if err := os.Remove(path); err != nil {
		return false, err
	}
	if err := syncDir(dir); err != nil {
		return true, err
	}
	return true, nil
}

// Return retained plain logs so compression never processes a file about to be deleted.
func (a *logArchive) removeOldLogFiles(logFile string, maxFiles int, current func() string) []string {
	entries := a.scan(logFile, false)
	return a.prune(logFile, entries, maxFiles, current)
}

func (a *logArchive) prune(logFile string, entries []os.DirEntry, maxFiles int, current func() string) []string {
	dir, prefix := filepath.Dir(logFile), filepath.Base(logFile)+"."
	// Exclude the active file before collecting metadata: its size and timestamp can change.
	var active string
	if current != nil {
		active = filepath.Clean(current())
	}
	type retainedLog struct {
		path    string
		modTime time.Time
		order   [3]int
	}
	var files []retainedLog
	unresolved := make(map[string]bool)
	for _, entry := range entries {
		suffix, ok := strings.CutPrefix(entry.Name(), prefix)
		if !ok {
			continue
		}
		if maxFiles <= 0 && strings.HasSuffix(suffix, ".gz") {
			continue
		}
		if !logSuffix.MatchString(suffix) && !logArchiveSuffix.MatchString(suffix) {
			if match := logTempSuffix.FindStringSubmatch(suffix); match != nil && entry.Type().IsRegular() {
				unresolved[filepath.Join(dir, prefix+match[1])] = true
			}
			continue
		}
		path := filepath.Join(dir, entry.Name())
		if path == active {
			continue
		}
		fi, err := os.Lstat(path)
		if err != nil {
			if !os.IsNotExist(err) {
				a.report(err)
			}
			continue
		}
		if !fi.Mode().IsRegular() {
			continue
		}
		file := retainedLog{path: path, modTime: fi.ModTime()}
		if maxFiles > 0 || current == nil {
			for i, part := range strings.Split(strings.TrimSuffix(suffix, ".gz"), ".") {
				file.order[i], _ = strconv.Atoi(part)
			}
		}
		files = append(files, file)
	}
	if current != nil {
		finalActive := filepath.Clean(current())
		if active != finalActive && active != "" && active != "." {
			if suffix, ok := strings.CutPrefix(filepath.Base(active), prefix); ok &&
				(logSuffix.MatchString(suffix) || logArchiveSuffix.MatchString(suffix)) {
				fi, err := os.Lstat(active)
				if err == nil && fi.Mode().IsRegular() {
					file := retainedLog{path: active, modTime: fi.ModTime()}
					for i, part := range strings.Split(strings.TrimSuffix(suffix, ".gz"), ".") {
						file.order[i], _ = strconv.Atoi(part)
					}
					files = append(files, file)
				} else if err != nil && !os.IsNotExist(err) {
					a.report(err)
				}
			}
		}
		active = finalActive
	}
	if current == nil || (maxFiles > 0 && len(files) >= maxFiles) {
		slices.SortFunc(files, func(a, b retainedLog) int {
			if cmp := b.modTime.Compare(a.modTime); cmp != 0 {
				return cmp
			}
			return slices.Compare(b.order[:], a.order[:])
		})
	}
	kept := 0
	if current != nil {
		kept = 1
	}
	var closed []string
	for _, f := range files {
		if f.path == active || unresolved[f.path] {
			continue
		}
		if maxFiles <= 0 || kept < maxFiles {
			kept++
			if !strings.HasSuffix(f.path, ".gz") {
				closed = append(closed, f.path)
			}
			continue
		}
		if err := os.Remove(f.path); err != nil && !os.IsNotExist(err) {
			a.report(err)
		}
	}
	return closed
}
