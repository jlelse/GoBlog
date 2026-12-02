package main

import (
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/gorilla/handlers"
	rotatelogs "github.com/lestrrat-go/file-rotatelogs"
)

func (a *goBlog) initHTTPLog() (err error) {
	s := a.cfg.Server
	if !s.Logging || s.LogFile == "" {
		return nil
	}
	opts := []rotatelogs.Option{
		rotatelogs.WithLinkName(s.LogFile),
		rotatelogs.WithClock(rotatelogs.UTC),
		rotatelogs.WithMaxAge(30 * 24 * time.Hour),
		rotatelogs.WithRotationTime(24 * time.Hour),
	}
	if s.LogMaxSize > 0 {
		opts = append(opts, rotatelogs.WithRotationSize(int64(s.LogMaxSize)*1024*1024))
	}
	if s.LogMaxFiles > 0 {
		opts = append(opts, rotatelogs.WithHandler(rotatelogs.HandlerFunc(func(e rotatelogs.Event) {
			if ev, ok := e.(*rotatelogs.FileRotatedEvent); ok {
				removeOldLogFiles(s.LogFile+".*", s.LogMaxFiles, ev.CurrentFile())
			}
		})))
	}
	a.logf, err = rotatelogs.New(s.LogFile+".%Y%m%d", opts...)
	return
}

// removeOldLogFiles deletes the oldest files matching pattern until at most maxFiles remain.
// The current file is never deleted.
func removeOldLogFiles(pattern string, maxFiles int, current string) {
	matches, err := filepath.Glob(pattern)
	if err != nil || len(matches) <= maxFiles {
		return
	}
	type logFile struct {
		path    string
		modTime time.Time
	}
	files := make([]logFile, 0, len(matches))
	for _, path := range matches {
		fi, err := os.Stat(path)
		if err != nil {
			continue
		}
		files = append(files, logFile{path: path, modTime: fi.ModTime()})
	}
	if len(files) <= maxFiles {
		return
	}
	slices.SortFunc(files, func(a, b logFile) int {
		return b.modTime.Compare(a.modTime)
	})
	for _, f := range files[maxFiles:] {
		if f.path == current {
			continue
		}
		_ = os.Remove(f.path)
	}
}

func (a *goBlog) logMiddleware(next http.Handler) http.Handler {
	h := handlers.CombinedLoggingHandler(a.logf, next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Remove remote address for privacy
		r.RemoteAddr = ""
		h.ServeHTTP(w, r)
	})
}
