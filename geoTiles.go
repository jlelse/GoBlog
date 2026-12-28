package main

import (
	"bytes"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"go.goblog.app/app/pkgs/bufferpool"
	"go.goblog.app/app/pkgs/contenttype"
)

func copyHeaders(dst, src http.Header, headers ...string) {
	for _, header := range headers {
		if value := src.Get(header); value != "" {
			dst.Set(header, value)
		}
	}
}

func isRasterTileMediaType(mediaType string) bool {
	switch mediaType {
	case contenttype.PNG, contenttype.JPEG, contenttype.AVIF, "image/webp", "image/gif":
		return true
	}
	return false
}

// tileProxyRoutePattern restricts the raster tile proxy path parameters to a
// simple subdomain label and numeric tile coordinates.
const tileProxyRoutePattern = "/tiles/{s:[a-zA-Z0-9]([a-zA-Z0-9-]{0,30}[a-zA-Z0-9])?}/{z:[0-9]{1,10}}/{x:[0-9]{1,10}}/{y:[0-9]{1,10}}.png"

func (a *goBlog) proxyTiles() http.HandlerFunc {
	tileSource := "https://{s}.tile.openstreetmap.org/{z}/{x}/{y}.png"
	if c := a.cfg.MapTiles; c != nil && c.Source != "" {
		tileSource = c.Source
	}
	// Do not follow redirects, as they could lead to unexpected destinations
	client := noRedirectHTTPClient(a.httpClient)
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		// The route pattern rejects unexpected characters, but chi matches
		// empty segments for regexp params, so reject those here as well.
		subdomain, z, x, y := chi.URLParam(r, "s"), chi.URLParam(r, "z"), chi.URLParam(r, "x"), chi.URLParam(r, "y")
		if subdomain == "" || z == "" || x == "" || y == "" {
			http.NotFound(w, r)
			return
		}
		// Create a new request to proxy to the tile server
		targetURL := strings.NewReplacer(
			"{s}", subdomain,
			"{z}", z,
			"{x}", x,
			"{y}", y,
		).Replace(tileSource)
		proxyRequest, err := http.NewRequestWithContext(r.Context(), http.MethodGet, targetURL, nil) //nolint:gosec
		if err != nil {
			a.serveError(w, r, "", http.StatusInternalServerError)
			return
		}
		// Copy request headers
		copyHeaders(
			proxyRequest.Header, r.Header,
			"Accept-Language",
			"Accept",
			cacheControl,
			"If-Modified-Since",
			"If-None-Match",
		)
		// Do not follow redirects, as they could lead to unexpected destinations
		res, err := client.Do(proxyRequest) //nolint:gosec
		if err != nil {
			http.Error(w, http.StatusText(http.StatusBadGateway), http.StatusBadGateway)
			return
		}
		defer res.Body.Close()
		if res.StatusCode == http.StatusNotModified {
			// Revalidation response, has no body and no content type
			copyHeaders(
				w.Header(), res.Header,
				"Accept-Ranges",
				"Access-Control-Allow-Origin",
				"Age",
				cacheControl,
				"Etag",
				"Expires",
			)
			w.WriteHeader(http.StatusNotModified)
			return
		}
		// Do not relay upstream error bodies or non-image content
		if status := res.StatusCode; status < 200 || status >= 300 {
			if status < 400 || status > 599 {
				status = http.StatusBadGateway
			}
			http.Error(w, http.StatusText(status), status)
			return
		}
		mediaType, _, err := mime.ParseMediaType(res.Header.Get(contentType))
		if err != nil || !isRasterTileMediaType(mediaType) {
			http.Error(w, http.StatusText(http.StatusBadGateway), http.StatusBadGateway)
			return
		}
		// Copy result headers
		copyHeaders(
			w.Header(), res.Header,
			"Accept-Ranges",
			"Access-Control-Allow-Origin",
			"Age",
			cacheControl,
			"Content-Length",
			"Etag",
			"Expires",
		)
		w.Header().Set(contentType, mediaType)
		// Copy result
		w.WriteHeader(res.StatusCode)
		_, _ = io.Copy(w, res.Body)
	}
}

func (a *goBlog) vectorMapEnabled() bool {
	return a.cfg.MapTiles != nil && a.cfg.MapTiles.Vector
}

func (a *goBlog) proxyVectorTiles() http.HandlerFunc {
	const tileHost = "tiles.openfreemap.org"
	// Do not follow redirects, as they could lead to unexpected destinations
	client := noRedirectHTTPClient(a.httpClient)
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		resource := strings.TrimPrefix(r.URL.Path, "/-/maptiles/")
		if resource == "." || !fs.ValidPath(resource) {
			http.NotFound(w, r)
			return
		}
		targetURL := (&url.URL{
			Scheme: "https",
			Host:   tileHost,
			Path:   "/" + resource,
		}).String()
		request, err := http.NewRequestWithContext(r.Context(), http.MethodGet, targetURL, nil)
		if err != nil {
			a.serveError(w, r, "", http.StatusInternalServerError)
			return
		}
		// Do not follow redirects, as they could lead to unexpected destinations
		response, err := client.Do(request) //nolint:gosec
		if err != nil {
			http.Error(w, http.StatusText(http.StatusBadGateway), http.StatusBadGateway)
			return
		}
		defer response.Body.Close()
		if status := response.StatusCode; status < 200 || status >= 300 {
			if status < 400 || status > 599 {
				status = http.StatusBadGateway
			}
			http.Error(w, http.StatusText(status), status)
			return
		}
		mediaType, _, err := mime.ParseMediaType(response.Header.Get(contentType))
		if err != nil {
			http.Error(w, http.StatusText(http.StatusBadGateway), http.StatusBadGateway)
			return
		}
		switch mediaType {
		case contenttype.JSON, contenttype.PNG, "application/x-protobuf", "application/vnd.mapbox-vector-tile":
		default:
			http.Error(w, http.StatusText(http.StatusBadGateway), http.StatusBadGateway)
			return
		}
		if mediaType == contenttype.JSON {
			buf := bufferpool.Get()
			defer bufferpool.Put(buf)
			if _, err := io.Copy(buf, response.Body); err != nil {
				http.Error(w, http.StatusText(http.StatusBadGateway), http.StatusBadGateway)
				return
			}
			body := bytes.ReplaceAll(buf.Bytes(), []byte("https://"+tileHost+"/"), []byte("/-/maptiles/"))
			body = bytes.ReplaceAll(body, []byte("http://"+tileHost+"/"), []byte("/-/maptiles/"))
			copyHeaders(w.Header(), response.Header, cacheControl, "Expires", "Last-Modified")
			w.Header().Set(contentType, contenttype.JSONUTF8)
			w.Header().Set("Content-Length", strconv.Itoa(len(body)))
			w.WriteHeader(response.StatusCode)
			_, _ = w.Write(body)
			return
		}
		copyHeaders(w.Header(), response.Header, cacheControl, "Expires", "Last-Modified", "Content-Length", "Etag")
		w.Header().Set(contentType, mediaType)
		w.WriteHeader(response.StatusCode)
		_, _ = io.Copy(w, response.Body)
	}
}

func (a *goBlog) getMinZoom() int {
	if c := a.cfg.MapTiles; c != nil {
		return c.MinZoom
	}
	return 0
}

func (a *goBlog) getMaxZoom() int {
	if c := a.cfg.MapTiles; c != nil && c.MaxZoom > 0 {
		return c.MaxZoom
	}
	return 19
}

func (a *goBlog) getMapAttribution() string {
	if a.vectorMapEnabled() {
		return `<a href="https://openfreemap.org">OpenFreeMap</a> <a href="https://www.openmaptiles.org/">&copy; OpenMapTiles</a> data from <a href="https://www.openstreetmap.org/copyright">OpenStreetMap</a>`
	}
	if c := a.cfg.MapTiles; c != nil && c.Attribution != "" {
		return c.Attribution
	}
	return `&copy; <a href="https://www.openstreetmap.org/copyright">OpenStreetMap</a> contributors`
}
