package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"go.goblog.app/app/pkgs/contenttype"
	"go.goblog.app/app/pkgs/socialimage"
)

const socialImageBasePath = "/social-image"

func (a *goBlog) socialImagesEnabled() bool {
	return a.cfg != nil && a.cfg.SocialImages != nil && a.cfg.SocialImages.Enabled
}

func (a *goBlog) socialImagesEnabledForPost(p *post) bool {
	if p == nil || !a.socialImagesEnabled() {
		return false
	}
	return p.Status == statusPublished && (p.Visibility == visibilityPublic || p.Visibility == visibilityUnlisted)
}

func (a *goBlog) socialImageData(p *post, title string) socialimage.Data {
	si := a.cfg.SocialImages
	data := socialimage.Data{
		Title:           title,
		BlogTitle:       a.renderMdTitle(a.getBlogFromPost(p).Title),
		Domain:          getHost(a.cfg.Server.PublicAddress),
		BackgroundColor: si.BackgroundColor,
		TextColor:       si.TextColor,
		AccentColor:     si.AccentColor,
	}
	if published := toLocalTime(p.Published); !published.IsZero() {
		data.Header = published.Format(time.DateOnly)
	}
	return data
}

func socialImageHash(data socialimage.Data) string {
	h := sha256.New()
	for _, s := range []string{
		socialimage.Version,
		data.Title,
		data.Header,
		data.BlogTitle,
		data.Domain,
		data.BackgroundColor,
		data.TextColor,
		data.AccentColor,
	} {
		_, _ = h.Write([]byte(s))
		_, _ = h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil)[:8])
}

func (a *goBlog) socialImageURL(p *post, title string) string {
	hash := socialImageHash(a.socialImageData(p, title))
	u := &url.URL{Path: socialImageBasePath + "/" + hash + p.Path + ".png"}
	return a.getFullAddress(u.EscapedPath())
}

func (a *goBlog) serveSocialImage(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, socialImageBasePath+"/")
	hash, rawPath, ok := strings.Cut(rest, "/")
	if !ok || len(hash) != 16 || !strings.HasSuffix(rawPath, ".png") {
		http.NotFound(w, r)
		return
	}
	postPath := "/" + strings.TrimSuffix(rawPath, ".png")
	p, err := a.getPostContext(r.Context(), postPath)
	if err != nil && !errors.Is(err, errPostNotFound) {
		a.error("Failed to get post for social image", "err", err, "path", postPath)
		a.serveError(w, r, "", http.StatusInternalServerError)
		return
	}
	if err != nil || !a.socialImagesEnabledForPost(p) || len(a.photoLinks(p)) != 0 {
		http.NotFound(w, r)
		return
	}
	data := a.socialImageData(p, a.titleOrFallback(p))
	if hash != socialImageHash(data) {
		http.NotFound(w, r)
		return
	}
	etag := `"` + hash + `"`
	notModified := etagMatches(r.Header.Values("If-None-Match"), etag)
	var img []byte
	if !notModified {
		img, err = a.getSocialImageBytes(hash, data)
		if err != nil {
			a.error("Failed to generate social image", "err", err, "path", postPath)
			a.serveError(w, r, "Failed to generate social image", http.StatusInternalServerError)
			return
		}
	}
	header := w.Header()
	header.Set("ETag", etag)
	header.Del(cdnCacheableHeader)
	if a.isPrivate() || p.Visibility != visibilityPublic || !canStoreResponse(header) {
		header.Set(cacheControl, "private,no-store")
	} else {
		header.Set(cacheControl, immutableCacheControl)
		if !notModified && canCacheRequestOnCDN(r) && p.Path != a.getRelativePath(p.Blog, "") {
			addCDNCacheableHeader(header, contenttype.PNG)
		}
	}
	if notModified {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	header.Set(contentType, contenttype.PNG)
	header.Set("Content-Length", strconv.Itoa(len(img)))
	_, _ = w.Write(img) //nolint:gosec // only locally encoded PNG bytes, never HTML
}

func (a *goBlog) getSocialImageBytes(hash string, data socialimage.Data) ([]byte, error) {
	a.initCache()
	if a.cache == nil {
		return socialimage.Render(data)
	}
	key := "social-image:" + hash
	item, err, _ := a.cache.g.Do(key, func() (*cacheItem, error) {
		if cached, ok := a.cache.c.Get(key); ok {
			return cached, nil
		}
		generated, err := socialimage.Render(data)
		if err != nil {
			return nil, err
		}
		item := &cacheItem{body: generated}
		a.cache.c.Set(key, item, 0, item.cost())
		return item, nil
	})
	if err != nil {
		return nil, err
	}
	return item.body, nil
}
