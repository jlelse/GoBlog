package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"io"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	chromahtml "github.com/alecthomas/chroma/v3/formatters/html"
	"github.com/alecthomas/chroma/v3/styles"
	"go.goblog.app/app/pkgs/bufferpool"
	"go.goblog.app/app/pkgs/contenttype"
	"go.goblog.app/app/pkgs/httpcompress"
	"go.goblog.app/app/pkgs/minify"
)

const assetsFolder = "templates/assets"

type assetFile struct {
	contentType  string
	body         []byte
	gzip, zstd   []byte
	sha256base64 string
	etag         string
	cdnType      string
}

func (a *goBlog) initTemplateAssets() error {
	a.pageMinifier = minify.NewPage(func(css []byte) bool {
		for _, name := range []string{"css/styles.css", "css/admin.css"} {
			if af := a.namedAsset(name); af != nil && bytes.Equal(css, af.body) {
				return true
			}
		}
		return false
	})
	a.assetFileNames = map[string]string{}
	a.assetFiles = map[string]*assetFile{}
	a.assetPathSet = map[string]bool{}
	if err := filepath.Walk(assetsFolder, func(path string, info os.FileInfo, _ error) error {
		if info.Mode().IsRegular() {
			// Open file
			file, err := os.Open(path) //nolint:gosec
			if err != nil {
				return err
			}
			// Compile asset and close file
			err = a.compileAsset(strings.TrimPrefix(path, assetsFolder+"/"), file)
			_ = file.Close()
			if err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	// Add syntax highlighting CSS
	if err := a.initChromaCSS(); err != nil {
		return err
	}
	a.initPluginAssets()
	return nil
}

func (a *goBlog) compileAsset(name string, read io.Reader) error {
	ext := path.Ext(name)
	var minType string
	switch ext {
	case ".js":
		minType = contenttype.JS
	case ".css":
		minType = contenttype.CSS
	case ".xml":
		minType = contenttype.XML
	}
	var body []byte
	var err error
	if minType != "" {
		var minBuf bytes.Buffer
		if err = minify.Get().Minify(minType, &minBuf, read); err != nil {
			return err
		}
		body = minBuf.Bytes()
	} else {
		body, err = io.ReadAll(read)
		if err != nil {
			return err
		}
	}
	// File name and hashes
	sum := sha256.Sum256(body)
	sumHex := hex.EncodeToString(sum[:])
	compiledFileName := sumHex + ext
	assetContentType := mime.TypeByExtension(ext)
	switch ext {
	case ".js":
		assetContentType = contenttype.JS
	case ".css":
		assetContentType = contenttype.CSS
	}
	if !strings.Contains(assetContentType, "charset=") {
		assetContentType += contenttype.CharsetUtf8Suffix
	}
	// Save file
	a.assetMu.Lock()
	defer a.assetMu.Unlock()
	af := &assetFile{
		contentType:  assetContentType,
		body:         body,
		sha256base64: base64.StdEncoding.EncodeToString(sum[:]),
		etag:         `"` + sumHex + `"`,
		cdnType:      cdnCacheableType(assetContentType),
	}
	if len(body) >= minCompressedBody && httpcompress.Compressible(assetContentType) {
		af.gzip, _ = httpcompress.Encode("gzip", body)
		af.zstd, _ = httpcompress.Encode("zstd", body)
	}
	a.assetFiles[compiledFileName] = af
	// Save mapping of original file name to compiled file name
	a.assetFileNames[name] = compiledFileName
	// Track compiled asset paths for allowlist checks
	a.assetPathSet["/"+compiledFileName] = true
	// Signal that the assets changed
	a.assetVersion.Add(1)
	return nil
}

// Function for templates
func (a *goBlog) assetFileName(fileName string) string {
	a.assetMu.RLock()
	defer a.assetMu.RUnlock()
	return "/" + a.assetFileNames[fileName]
}

func (a *goBlog) namedAsset(fileName string) *assetFile {
	a.assetMu.RLock()
	defer a.assetMu.RUnlock()
	return a.assetFiles[a.assetFileNames[fileName]]
}

func (a *goBlog) assetFileHash(fileName string) string {
	if af := a.namedAsset(fileName); af != nil {
		return "sha256-" + af.sha256base64
	}
	return ""
}

func (a *goBlog) allAssetPaths() []string {
	a.assetMu.RLock()
	defer a.assetMu.RUnlock()
	paths := make([]string, 0, len(a.assetFileNames))
	for _, name := range a.assetFileNames {
		paths = append(paths, "/"+name)
	}
	return paths
}

func (a *goBlog) compiledAsset(path string) *assetFile {
	a.assetMu.RLock()
	defer a.assetMu.RUnlock()
	return a.assetFiles[strings.TrimPrefix(path, "/")]
}

func (a *goBlog) checkTemplateAssets(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		af := a.compiledAsset(r.URL.Path)
		if af == nil {
			next.ServeHTTP(w, r)
			return
		}
		a.serveAssetFile(w, r, af)
	})
}

// Gets only called by registered paths
func (a *goBlog) serveAsset(w http.ResponseWriter, r *http.Request) {
	af := a.compiledAsset(r.URL.Path)
	if af == nil {
		a.serve404(w, r)
		return
	}
	a.serveAssetFile(w, r, af)
}

func (*goBlog) serveAssetFile(w http.ResponseWriter, r *http.Request, af *assetFile) {
	w.Header().Set(cacheControl, "public,max-age=31536000,immutable")
	w.Header().Set(contentType, af.contentType)
	if af.cdnType != "" {
		w.Header().Set(cdnCacheableHeader, af.cdnType)
	}
	w.Header().Set("ETag", af.etag)
	encoding := httpcompress.Encoding(w)
	// A compressed body is a different representation of the same content, so it
	// uses a weak ETag. ServeContent then sends the same validator on a 304.
	if encoding != "" && httpcompress.Compressible(af.contentType) {
		w.Header().Set("ETag", "W/"+af.etag)
	}
	// Serve the pre-encoded variant for unconditional requests; ServeContent keeps
	// handling range and conditional requests.
	if (r.Method == http.MethodGet || r.Method == http.MethodHead) && r.Header.Get("Range") == "" &&
		r.Header.Get("If-None-Match") == "" && r.Header.Get("If-Modified-Since") == "" {
		var body []byte
		switch encoding {
		case "gzip":
			body = af.gzip
		case "zstd":
			body = af.zstd
		}
		if body != nil {
			w.Header().Set("Content-Encoding", encoding)
			w.Header().Set("Content-Length", strconv.Itoa(len(body)))
			w.WriteHeader(http.StatusOK)
			if r.Method == http.MethodGet {
				_, _ = w.Write(body)
			}
			return
		}
	}
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(af.body))
}

// isAssetPath reports whether the given request path is a compiled asset file path.
func (a *goBlog) isAssetPath(p string) bool {
	a.assetMu.RLock()
	defer a.assetMu.RUnlock()
	return a.assetPathSet[p]
}

func (a *goBlog) initChromaCSS() error {
	chromaPath := "css/chroma.css"
	// Check if file already exists
	if a.namedAsset(chromaPath) != nil {
		return nil
	}
	// Initialize the style
	chromaStyle, err := styles.Get(chromaStyleName).Builder().Build()
	if err != nil {
		return err
	}
	// Generate and minify CSS
	buf := bufferpool.Get()
	defer bufferpool.Put(buf)
	if err := chromahtml.New(chromahtml.ClassPrefix(chromaClassPrefix)).WriteCSS(buf, chromaStyle); err != nil {
		return err
	}
	return a.compileAsset(chromaPath, buf)
}
