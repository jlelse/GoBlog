// Package rotatelog writes daily UTC logs with size rotation and background retention.
package rotatelog

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gofrs/flock"
)

type Options struct {
	MaxBytes int64 // Zero disables size rotation. A single write is never split.
	MaxFiles int   // Includes the active file. Zero disables the count limit.
	Compress bool
}

// Writer owns one log path. Writes and rotations are safe for concurrent callers.
type Writer struct {
	path    string
	opts    Options
	now     func() time.Time
	lock    *flock.Flock
	archive logArchive

	mu          sync.Mutex
	file        *os.File
	day         int64
	nextDay     int64
	nextGen     int
	resume      string
	size        int64
	closed      bool
	linkPending bool
	lastError   time.Time
	retryDelay  time.Duration
	work        chan struct{}
	done        chan struct{}
	pending     []string
	rescan      bool
}

func New(path string, opts Options) (*Writer, error) {
	if path == "" {
		return nil, fmt.Errorf("empty log path")
	}
	path = filepath.Clean(path)
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return nil, err
	}
	if err := checkLink(path); err != nil {
		return nil, err
	}
	// Keep the lock inode across restarts. Closing the lock releases ownership.
	lockPath := filepath.Join(filepath.Dir(path), "."+filepath.Base(path)+".lock")
	lock := flock.New(lockPath, flock.SetPermissions(0600))
	locked, err := lock.TryLock()
	if err != nil {
		_ = lock.Close()
		return nil, fmt.Errorf("lock log %s: %w", path, err)
	}
	if !locked {
		_ = lock.Close()
		return nil, fmt.Errorf("lock log %s: already locked", path)
	}
	w := &Writer{path: path, opts: opts, now: time.Now, lock: lock, retryDelay: time.Minute}
	entries := w.archive.scan(path, true)
	target, _ := os.Readlink(path)
	if suffix, ok := strings.CutPrefix(target, filepath.Base(path)+"."); ok && logSuffix.MatchString(suffix) {
		w.resume = filepath.Join(filepath.Dir(path), target)
	}
	if opts.MaxFiles > 0 || w.resume != "" {
		// Reclaim excess history even when the disk is too full for the first write.
		plain := w.archive.prune(path, entries, opts.MaxFiles, nil)
		if w.resume != "" {
			w.repairLink(plain)
		}
	}
	return w, nil
}

// A failed symlink update may have left an older generation marked active.
func (w *Writer) repairLink(plain []string) {
	if len(plain) == 0 {
		if _, err := os.Lstat(w.resume); os.IsNotExist(err) {
			w.resume = ""
			if err := os.Remove(w.path); err != nil && !os.IsNotExist(err) {
				w.report(err)
			}
		}
		return
	}
	if w.resume != plain[0] {
		w.resume = plain[0]
		if err := replaceLink(w.path, w.resume); err != nil {
			w.report(err)
		}
	}
}

func checkLink(path string) error {
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSymlink == 0 {
			return fmt.Errorf("refusing to replace non-symlink %s", path)
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	return nil
}

func (w *Writer) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return 0, os.ErrClosed
	}
	if len(p) == 0 {
		return 0, nil
	}
	now := w.now().UTC()
	var n int
	var err error
	if w.file == nil || w.day != now.Unix()/86400 || w.full(w.size, len(p)) {
		n, err = w.rotate(now, p)
	} else {
		n, err = writeEntry(w.file, w.size, p)
		w.size += int64(n)
		if w.linkPending && err == nil {
			w.updateLink()
		}
	}
	if err != nil {
		w.report(err)
	}
	return n, err
}

type appendFile interface {
	Write([]byte) (int, error)
	Truncate(int64) error
}

func writeEntry(f appendFile, size int64, p []byte) (int, error) {
	n, err := f.Write(p)
	if err != nil && n > 0 {
		if truncateErr := f.Truncate(size); truncateErr != nil {
			return n, errors.Join(err, truncateErr)
		}
		return 0, err
	}
	return n, err
}

// HTTP logging middleware does not propagate writer errors.
func (w *Writer) report(err error) {
	if time.Since(w.lastError) >= time.Minute {
		log.Printf("Access log %s: %v", w.path, err)
		w.lastError = time.Now()
	}
}

func (w *Writer) full(size int64, incoming int) bool {
	return w.opts.MaxBytes > 0 && size > 0 && (size >= w.opts.MaxBytes || int64(incoming) > w.opts.MaxBytes-size)
}

func (w *Writer) CurrentFileName() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.file == nil {
		return ""
	}
	return w.file.Name()
}

func (w *Writer) Rotate() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return os.ErrClosed
	}
	_, err := w.rotate(w.now().UTC(), nil)
	return err
}

// Only the first open may resume an existing file. Closed logs belong to the worker.
func (w *Writer) openNext(now time.Time, incoming int) (*os.File, int, int64, error) {
	base := w.path + now.Format(".20060102")
	day := now.Unix() / 86400
	gen := 0
	if w.file == nil {
		if suffix, ok := strings.CutPrefix(w.resume, base+"."); ok {
			if n, err := strconv.Atoi(suffix); err == nil && n > 0 {
				gen = n
			}
		}
	} else if day == w.nextDay {
		gen = w.nextGen
	}
	for {
		name := base
		if gen != 0 {
			name += "." + strconv.Itoa(gen)
		}
		var size int64
		flags := os.O_WRONLY | os.O_APPEND | os.O_CREATE | os.O_EXCL
		if w.file == nil {
			if info, err := os.Lstat(name); err == nil {
				if !info.Mode().IsRegular() || w.full(info.Size(), incoming) {
					gen++
					continue
				}
				flags = os.O_WRONLY | os.O_APPEND
				size = info.Size()
			} else if !os.IsNotExist(err) {
				return nil, 0, 0, err
			}
		}
		f, err := os.OpenFile(name, flags, 0644)
		if os.IsExist(err) {
			gen++
			continue
		}
		return f, gen, size, err
	}
}

func (w *Writer) rotate(now time.Time, p []byte) (int, error) {
	f, gen, size, err := w.openNext(now, len(p))
	if err != nil {
		return 0, err
	}
	// A maintenance scan may already have seen this name, even if the write fails.
	w.nextDay, w.nextGen = now.Unix()/86400, gen+1
	n, err := writeEntry(f, size, p)
	if err != nil {
		_ = f.Close()
		if size == 0 && n == 0 {
			_ = os.Remove(f.Name())
		}
		return n, err
	}
	var previous string
	if w.file != nil {
		previous = w.file.Name()
		if closeErr := w.file.Close(); closeErr != nil {
			w.report(closeErr)
		}
	}
	w.file, w.day, w.size = f, w.nextDay, size+int64(n)
	w.updateLink()
	if w.opts.Compress || w.opts.MaxFiles > 0 {
		w.schedule(previous)
	} else if w.archive.retry {
		w.archive.scan(w.path, true)
	}
	return n, err
}

func (w *Writer) updateLink() {
	err := replaceLink(w.path, w.file.Name())
	w.linkPending = err != nil
	if err != nil {
		w.report(err)
	}
}

func replaceLink(path, name string) error {
	if err := checkLink(path); err != nil {
		return err
	}
	tmp := name + "_symlink"
	for i := 1; ; i++ {
		err := os.Symlink(filepath.Base(name), tmp)
		if err == nil {
			break
		}
		if !os.IsExist(err) {
			return err
		}
		tmp = name + "_symlink." + strconv.Itoa(i)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// With unlimited retention only the newly closed files need compression.
func (w *Writer) schedule(previous string) {
	if previous == "" || w.opts.MaxFiles > 0 {
		w.pending = nil
		w.rescan = true
	} else if !w.rescan {
		w.pending = append(w.pending, previous)
	}
	if w.work == nil {
		w.work = make(chan struct{}, 1)
		w.done = make(chan struct{})
		go w.maintain()
	}
	select {
	case w.work <- struct{}{}:
	default:
	}
}

func (w *Writer) maintain() {
	defer close(w.done)
	defer w.lock.Close()
	compress := w.opts.Compress
	var retryCompression time.Time
	var retryPaths []string
	var retryTimer *time.Timer
	var retryC <-chan time.Time
	stopRetry := func() {
		if retryTimer != nil {
			if !retryTimer.Stop() {
				select {
				case <-retryTimer.C:
				default:
				}
			}
			retryC = nil
		}
	}
	armRetry := func(delay time.Duration) {
		if retryTimer == nil {
			retryTimer = time.NewTimer(delay)
		} else {
			if !retryTimer.Stop() {
				select {
				case <-retryTimer.C:
				default:
				}
			}
			retryTimer.Reset(delay)
		}
		retryC = retryTimer.C
	}
	defer func() {
		if retryTimer != nil {
			retryTimer.Stop()
		}
	}()
	for {
		fired := false
		select {
		case _, ok := <-w.work:
			if !ok {
				stopRetry()
				return
			}
		case <-retryC:
			fired = true
		}
		w.mu.Lock()
		closed, rescan := w.pending, w.rescan
		w.pending, w.rescan = nil, false
		w.mu.Unlock()
		armBackoff := func() {
			if retryCompression.IsZero() {
				delay := w.retryDelay
				if delay <= 0 {
					delay = time.Minute
				}
				retryCompression = time.Now().Add(delay)
				armRetry(delay)
			}
		}
		retryDue := fired || (!retryCompression.IsZero() && !time.Now().Before(retryCompression))
		if retryDue {
			stopRetry()
			retryCompression = time.Time{}
			if w.opts.MaxFiles > 0 {
				rescan = true
			} else if !w.archive.retry {
				closed = append(closed, retryPaths...)
				retryPaths = nil
			}
		}
		if !compress && w.opts.MaxFiles <= 0 {
			if w.archive.retry {
				w.archive.scan(w.path, false)
			}
			if !retryCompression.IsZero() {
				stopRetry()
				retryCompression = time.Time{}
			}
			retryPaths = nil
			continue
		}
		if rescan || w.archive.retry {
			scanned := w.archive.removeOldLogFiles(w.path, w.opts.MaxFiles, w.CurrentFileName)
			if w.archive.retry {
				if w.opts.MaxFiles <= 0 {
					retryPaths = append(retryPaths, closed...)
				}
				closed = nil
				armBackoff()
			} else {
				closed = scanned
				retryPaths = nil
			}
		}
		if !compress {
			continue
		}
		if !retryCompression.IsZero() {
			if w.opts.MaxFiles <= 0 {
				retryPaths = append(retryPaths, closed...)
			}
			continue
		}
		for _, path := range closed {
			if err := w.archive.compressClosed(path, w.CurrentFileName); err != nil && !os.IsNotExist(err) {
				w.archive.logError(err)
				if isUnsupportedLinkError(err) {
					compress = false
					stopRetry()
					retryCompression = time.Time{}
					retryPaths = nil
					break
				}
				if w.opts.MaxFiles <= 0 {
					retryPaths = append(retryPaths, path)
				}
				armBackoff()
				if w.archive.retry {
					break
				}
			}
		}
	}
}

// Close drains pending maintenance and leaves the active log in plain text.
func (w *Writer) Close() error {
	w.mu.Lock()
	var err error
	if !w.closed {
		w.closed = true
		if w.file != nil {
			err = w.file.Close()
		}
		if w.work != nil {
			close(w.work)
		} else {
			err = errors.Join(err, w.lock.Close())
		}
	}
	done := w.done
	w.mu.Unlock()
	if done != nil {
		<-done
	}
	return err
}
