package main

import (
	"context"
	"maps"
	"mime"
	"net/http"
	"net/url"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/samber/go-singleflightx"
	"go.goblog.app/app/pkgs/bodylimit"
	"go.goblog.app/app/pkgs/bufferpool"
	c "go.goblog.app/app/pkgs/cache"
	"go.goblog.app/app/pkgs/contenttype"
	"go.goblog.app/app/pkgs/httpcompress"
)

const (
	minCompressedBody = 512
	maxCompressedBody = 1 << 20
)

const (
	cacheLoggedInKey      contextKey = "cacheLoggedIn"
	cacheExpirationKey    contextKey = "cacheExpiration"
	cacheImmutableKey     contextKey = "cacheImmutable"
	publicCacheKey        contextKey = "publicCache"
	cacheControl                     = "Cache-Control"
	immutableCacheControl            = "public,max-age=31536000,immutable"
	cdnCacheableHeader               = "X-GoBlog-Cacheable"
	cdnCacheableHTML                 = "public-html"
	cdnCacheableFeed                 = "public-feed"
	cdnCacheableJSON                 = "public-json"
	cdnCacheableXML                  = "public-xml"
	cdnCacheableText                 = "public-text"
	cdnCacheableImage                = "public-image"
	cdnCacheableAsset                = "public-asset"
)

type cacheGeneration = singleflightx.Group[string, *cacheItem]

func cacheRenderingKeyPresent(w http.ResponseWriter, key string) bool {
	for w != nil {
		if cr, ok := w.(*cacheRecorder); ok {
			if cr.key == key {
				return true
			}
			w = cr.parent
			continue
		}
		unwrapper, ok := w.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			return false
		}
		next := unwrapper.Unwrap()
		if next == w {
			return false
		}
		w = next
	}
	return false
}

type cache struct {
	generation atomic.Pointer[cacheGeneration]
	saveMu     sync.Mutex
	c          *c.Cache[string, *cacheItem]
}

func (a *goBlog) initCache() {
	a.initCacheOnce.Do(func() {
		if a.cfg.Cache != nil && !a.cfg.Cache.Enable {
			return
		}
		a.cache = &cache{
			c: c.New[string, *cacheItem](time.Minute, 40*bodylimit.MB),
		}
		a.cache.generation.Store(new(cacheGeneration))
	})
}

func (a *goBlog) purgeCache() {
	a.initCache()
	a.cache.purge()
	a.clearCacheHooks()
}

func cacheLoggedIn(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := context.WithValue(r.Context(), cacheLoggedInKey, true)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func publicCache(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := context.WithValue(r.Context(), publicCacheKey, true)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (a *goBlog) CacheMiddleware(next http.Handler) http.Handler {
	a.initCache()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if a.cache == nil || a.cache.c == nil || !isCacheable(r) || a.shouldSkipLoggedIn(r) {
			next.ServeHTTP(w, r)
			return
		}

		key := generateCacheKey(r)
		if cacheRenderingKeyPresent(w, key) {
			next.ServeHTTP(w, r)
			return
		}
		generation := a.cache.generation.Load()
		ci, _, _ := generation.Do(key, func() (*cacheItem, error) {
			return a.cache.getOrCreateCache(generation, key, w, next, r), nil
		})

		a.serveCachedResponse(w, r, ci)
	})
}

func isCacheable(r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	// Skip parsing the query string if it cannot contain the cache parameter.
	if !rawQueryMayContain(r, "cache") {
		return true
	}
	cacheParam := r.URL.Query().Get("cache")
	return cacheParam != "0" && cacheParam != "false"
}

func (a *goBlog) shouldSkipLoggedIn(r *http.Request) bool {
	if cli, ok := r.Context().Value(cacheLoggedInKey).(bool); ok && cli {
		setLoggedIn(r, false)
		return false
	}
	return a.isLoggedIn(r)
}

func generateCacheKey(r *http.Request) string {
	altAddress, _ := r.Context().Value(altAddressKey).(string)
	asRequest, _ := r.Context().Value(asRequestKey).(bool)
	torUsed, _ := r.Context().Value(torUsedKey).(bool)
	escapedPath := r.URL.EscapedPath()
	if altAddress == "" && !asRequest && !torUsed && r.URL.RawQuery == "" {
		return escapedPath
	}

	buf := bufferpool.Get()
	defer bufferpool.Put(buf)
	// Special cases
	if altAddress != "" {
		buf.WriteString(altAddress)
		buf.WriteByte('-')
	}
	if asRequest {
		buf.WriteString("as-")
	}
	if torUsed {
		buf.WriteString("tor-")
	}
	// Add cache URL
	buf.WriteString(escapedPath)
	if r.URL.RawQuery != "" {
		if query := r.URL.Query(); len(query) > 0 {
			buf.WriteByte('?')
			keys := make([]string, 0, len(query))
			for k := range query {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for i, k := range keys {
				keyEscaped := url.QueryEscape(k)
				for j, val := range query[k] {
					if i > 0 || j > 0 {
						buf.WriteByte('&')
					}
					buf.WriteString(keyEscaped)
					buf.WriteByte('=')
					buf.WriteString(url.QueryEscape(val))
				}
			}
		}
	}

	return buf.String()
}

func (a *goBlog) serveCachedResponse(w http.ResponseWriter, r *http.Request, ci *cacheItem) {
	header := w.Header()
	maps.Copy(header, ci.header)
	header.Set("ETag", ci.eTag)
	header.Del(cdnCacheableHeader)
	if canStoreResponse(header) {
		if immutable, _ := r.Context().Value(cacheImmutableKey).(bool); immutable {
			header.Set(cacheControl, immutableCacheControl)
		} else {
			header.Set(cacheControl, "public,no-cache")
		}
		public, _ := r.Context().Value(publicCacheKey).(bool)
		if public && ci.code == http.StatusOK && canCacheRequestOnCDN(r) {
			addCDNCacheableHeader(header, header.Get(contentType))
		}
	}

	encoding := ""
	if header.Get("Content-Encoding") == "" {
		encoding = httpcompress.Encoding(w)
	}

	// A 304 has no body, but its validator must match the one the 200 would send.
	if ci.code == http.StatusOK && etagMatches(r.Header.Values("If-None-Match"), ci.eTag) {
		if encoding != "" && httpcompress.Compressible(header.Get(contentType)) {
			header.Set("ETag", "W/"+ci.eTag)
		}
		w.WriteHeader(http.StatusNotModified)
		return
	}

	body := ci.body
	if encoding != "" {
		var encoded []byte
		switch encoding {
		case "zstd":
			encoded = ci.zstd
		case "gzip":
			encoded = ci.gzip
		}
		if encoded != nil {
			body = encoded
			header.Set("Content-Encoding", encoding)
			header.Set("ETag", "W/"+ci.eTag)
		}
	}
	if ci.code == http.StatusOK {
		header.Set("Content-Length", strconv.Itoa(len(body)))
	}
	w.WriteHeader(ci.code)
	_, _ = w.Write(body)
}

func (c *cache) getOrCreateCache(generation *cacheGeneration, key string, w http.ResponseWriter, next http.Handler, r *http.Request) *cacheItem {
	if rItem, ok := c.c.Get(key); ok {
		return rItem
	}

	// Remove original timeout, add new one
	withoutCancelCtx := context.WithoutCancel(r.Context())
	newCancelCtx, cancel := context.WithTimeout(withoutCancelCtx, 5*time.Minute)
	defer cancel()

	cr := r.Clone(newCancelCtx)
	removeConditionalHeaders(cr)

	rec := newCacheRecorder(key, w)
	next.ServeHTTP(rec, cr)
	item := rec.finish()

	item.expiration, _ = cr.Context().Value(cacheExpirationKey).(int)
	removeProblematicHeaders(item.header)

	if canStoreResponse(item.header) {
		c.saveCache(generation, key, item)
	}

	return item
}

var (
	conditionalHeaders = [...]string{"If-Modified-Since", "If-Unmodified-Since", "If-None-Match", "If-Match", "If-Range", "Range"}
	problematicHeaders = [...]string{"Accept-Ranges", "ETag", "Last-Modified"}
)

func removeConditionalHeaders(r *http.Request) {
	for _, h := range conditionalHeaders {
		r.Header.Del(h)
	}
}

func removeProblematicHeaders(header http.Header) {
	for _, h := range problematicHeaders {
		header.Del(h)
	}
}

func canCacheRequestOnCDN(r *http.Request) bool {
	return len(r.Header.Values("Cookie")) == 0 && len(r.Header.Values("Authorization")) == 0
}

func addCDNCacheableHeader(header http.Header, contentType string) {
	if cacheable := cdnCacheableType(contentType); cacheable != "" {
		header.Set(cdnCacheableHeader, cacheable)
	}
}

func addCDNCacheableFileHeader(header http.Header, fileName string) {
	if cacheable := cdnCacheableType(mime.TypeByExtension(filepath.Ext(fileName))); cacheable != "" {
		header.Set(cdnCacheableHeader, cacheable)
		return
	}
	header.Set(cdnCacheableHeader, cdnCacheableAsset)
}

func cdnCacheableType(contentType string) string {
	mediaType, _, _ := strings.Cut(contentType, ";")
	switch mediaType = strings.TrimSpace(mediaType); mediaType {
	case contenttype.HTML:
		return cdnCacheableHTML
	case contenttype.RSS, contenttype.ATOM, contenttype.JSONFeed:
		return cdnCacheableFeed
	case contenttype.JSON, "application/jrd+json":
		return cdnCacheableJSON
	case contenttype.XML, "application/xml", "application/opensearchdescription+xml", "application/xrd+xml":
		return cdnCacheableXML
	case contenttype.Text:
		return cdnCacheableText
	case contenttype.CSS, contenttype.JS, "application/javascript":
		return cdnCacheableAsset
	default:
		if strings.HasPrefix(mediaType, "image/") {
			return cdnCacheableImage
		}
		return ""
	}
}

func etagMatches(ifNoneMatch []string, eTag string) bool {
	eTag = strings.TrimPrefix(eTag, "W/")
	for _, value := range ifNoneMatch {
		for tag := range strings.SplitSeq(value, ",") {
			tag = strings.TrimSpace(tag)
			if tag == "*" || strings.TrimPrefix(tag, "W/") == eTag {
				return true
			}
		}
	}
	return false
}

func canStoreResponse(header http.Header) bool {
	if len(header.Values("Set-Cookie")) > 0 {
		return false
	}
	for _, value := range header.Values(cacheControl) {
		if containsStrings(strings.ToLower(value), "no-store", "private", "no-cache") {
			return false
		}
	}
	return true
}

func (c *cache) saveCache(generation *cacheGeneration, key string, item *cacheItem) {
	ttl := 6 * time.Hour
	if item.expiration > 0 {
		ttl = time.Duration(item.expiration) * time.Second
	}
	if len(item.body) >= minCompressedBody && len(item.body) <= maxCompressedBody &&
		httpcompress.Compressible(item.header.Get(contentType)) {
		item.gzip, _ = httpcompress.Encode("gzip", item.body)
		item.zstd, _ = httpcompress.Encode("zstd", item.body)
	}
	cost := item.cost()
	c.saveMu.Lock()
	defer c.saveMu.Unlock()
	if generation == c.generation.Load() {
		c.c.Set(key, item, ttl, cost)
	}
}

func (c *cache) purge() {
	if c == nil || c.c == nil {
		return
	}
	c.saveMu.Lock()
	defer c.saveMu.Unlock()
	c.c.Clear()
	// New requests must neither join nor cache renders from before the purge.
	c.generation.Store(new(cacheGeneration))
}

func (a *goBlog) defaultCacheExpiration() int {
	if a.cfg.Cache != nil {
		return a.cfg.Cache.Expiration
	}
	return 0
}
