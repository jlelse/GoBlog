package main

import (
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/go-chi/chi/v5"
	"go.goblog.app/app/pkgs/contenttype"
)

var safeImageExtensions = []string{".jpg", ".jpeg", ".png", ".gif", ".webp", ".avif"}

const (
	mediaFilePath  = "data/media"
	mediaFileRoute = `/{file:[0-9a-fA-F]+(\.[0-9a-zA-Z]+)?}`
)

func (*goBlog) serveMediaFile(w http.ResponseWriter, r *http.Request) {
	filename := chi.URLParam(r, "file")
	f := filepath.Join(mediaFilePath, filename)
	_, err := os.Stat(f) //nolint:gosec
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set(cacheControl, "public,max-age=31536000,immutable")
	w.Header().Set("ETag", `"`+filename+`"`)
	switch strings.ToLower(filepath.Ext(f)) {
	case ".js":
		w.Header().Set(contentType, contenttype.JSUTF8)
	case ".css":
		w.Header().Set(contentType, contenttype.CSSUTF8)
	}
	addCDNCacheableFileHeader(w.Header(), f)
	if !slices.Contains(safeImageExtensions, strings.ToLower(filepath.Ext(f))) {
		w.Header().Set("Content-Disposition", "attachment")
	}
	http.ServeFile(w, r, f) //nolint:gosec
}
