package main

import (
	"io"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"

	"go.goblog.app/app/pkgs/contenttype"
)

func (a *goBlog) serveFs(f fs.FS, basePath string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		fileName := strings.TrimPrefix(r.URL.Path, basePath)
		file, err := f.Open(fileName)
		if err != nil {
			a.serve404(w, r)
			return
		}
		switch ext := path.Ext(fileName); ext {
		case ".js":
			w.Header().Set(contentType, contenttype.JSUTF8)
		case ".css":
			w.Header().Set(contentType, contenttype.CSSUTF8)
		default:
			if ct := mime.TypeByExtension(ext); ct != "" {
				w.Header().Set(contentType, ct)
			}
		}
		addCDNCacheableFileHeader(w.Header(), fileName)
		_, _ = io.Copy(w, file)
		_ = file.Close()
	}
}
