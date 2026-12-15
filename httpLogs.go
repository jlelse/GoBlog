package main

import (
	"net/http"
	"time"

	"github.com/gorilla/handlers"
	"go.goblog.app/app/pkgs/rotatelog"
)

func (a *goBlog) initHTTPLog() (err error) {
	s := a.cfg.Server
	if !s.Logging || s.LogFile == "" {
		return nil
	}
	a.logf, err = rotatelog.New(s.LogFile, rotatelog.Options{
		MaxBytes: int64(s.LogMaxSize) << 20,
		MaxFiles: s.LogMaxFiles,
		Compress: s.LogCompress,
	})
	return err
}

func (a *goBlog) closeHTTPLog() {
	a.logCloseOnce.Do(func() {
		if a.logf == nil {
			return
		}
		closed := make(chan error, 1)
		go func() { closed <- a.logf.Close() }()
		select {
		case err := <-closed:
			if err != nil {
				a.error("Failed to close access log", "err", err)
			}
		case <-time.After(5 * time.Second):
			a.error("Access log maintenance timed out; will resume on startup")
		}
	})
}

func (a *goBlog) logMiddleware(next http.Handler) http.Handler {
	h := handlers.CombinedLoggingHandler(a.logf, next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Remove remote address for privacy
		r.RemoteAddr = ""
		h.ServeHTTP(w, r)
	})
}
