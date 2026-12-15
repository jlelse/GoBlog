package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"go.goblog.app/app/pkgs/contenttype"
	"go.goblog.app/app/pkgs/socialimage"
)

const (
	socialImageSuffix                  = ".png"
	socialImageVersionParam            = "v"
	socialImageRequestKey   contextKey = "socialImageRequest"
)

type socialImageRequest struct {
	post             *post
	title, blogTitle string
}

func (a *goBlog) socialImagesEnabled() bool {
	return a.cfg != nil && a.cfg.SocialImages != nil && a.cfg.SocialImages.Enabled
}

func (a *goBlog) socialImagesEnabledForPost(p *post) bool {
	if p == nil || !a.socialImagesEnabled() {
		return false
	}
	return p.Status == statusPublished && (p.Visibility == visibilityPublic || p.Visibility == visibilityUnlisted)
}

func (a *goBlog) socialImageData(p *post, title, blogTitle string) socialimage.Data {
	si := a.cfg.SocialImages
	data := socialimage.Data{
		Title:           title,
		BlogTitle:       blogTitle,
		Domain:          a.cfg.Server.publicHostPort,
		BackgroundColor: si.BackgroundColor,
		TextColor:       si.TextColor,
		AccentColor:     si.AccentColor,
	}
	if published := toLocalTime(p.Published); !published.IsZero() {
		data.Header = published.Format(time.DateOnly)
	}
	return data
}

func appendSocialImageHashField(buf []byte, s string) []byte {
	buf = append(buf, s...)
	return append(buf, 0)
}

func socialImageHash(data socialimage.Data) string {
	hash := socialImageHashBytes(data)
	return string(hash[:])
}

func socialImageHashBytes(data socialimage.Data) (hash [16]byte) {
	var input [2048]byte
	buf := input[:0]
	buf = appendSocialImageHashField(buf, socialimage.Version)
	buf = appendSocialImageHashField(buf, data.Title)
	buf = appendSocialImageHashField(buf, data.Header)
	buf = appendSocialImageHashField(buf, data.BlogTitle)
	buf = appendSocialImageHashField(buf, data.Domain)
	buf = appendSocialImageHashField(buf, data.BackgroundColor)
	buf = appendSocialImageHashField(buf, data.TextColor)
	buf = appendSocialImageHashField(buf, data.AccentColor)
	sum := sha256.Sum256(buf)
	hex.Encode(hash[:], sum[:8])
	return hash
}

func (a *goBlog) socialImageHashForPost(p *post, title, blogTitle string) (hash [16]byte) {
	si := a.cfg.SocialImages
	var input [2048]byte
	buf := input[:0]
	buf = appendSocialImageHashField(buf, socialimage.Version)
	buf = appendSocialImageHashField(buf, title)
	if published := toLocalTime(p.Published); !published.IsZero() {
		buf = published.AppendFormat(buf, time.DateOnly)
	}
	buf = append(buf, 0)
	buf = appendSocialImageHashField(buf, blogTitle)
	buf = appendSocialImageHashField(buf, a.cfg.Server.publicHostPort)
	buf = appendSocialImageHashField(buf, si.BackgroundColor)
	buf = appendSocialImageHashField(buf, si.TextColor)
	buf = appendSocialImageHashField(buf, si.AccentColor)
	sum := sha256.Sum256(buf)
	hex.Encode(hash[:], sum[:8])
	return hash
}

func (a *goBlog) socialImageURL(p *post, title, blogTitle string) string {
	hash := a.socialImageHashForPost(p, title, blogTitle)
	u := url.URL{Path: p.Path}
	escapedPath := u.EscapedPath()
	baseAddress := strings.TrimSuffix(a.cfg.Server.PublicAddress, "/")
	var sb strings.Builder
	sb.Grow(len(baseAddress) + len(escapedPath) + len(socialImageSuffix) + len(socialImageVersionParam) + 2 + len(hash))
	sb.WriteString(baseAddress)
	sb.WriteString(escapedPath)
	sb.WriteString(socialImageSuffix)
	sb.WriteByte('?')
	sb.WriteString(socialImageVersionParam)
	sb.WriteByte('=')
	sb.Write(hash[:])
	return sb.String()
}

func (a *goBlog) socialImageMiddleware(next, fallback http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		postPath, ok := strings.CutSuffix(r.URL.Path, socialImageSuffix)
		if !ok || postPath == "" {
			fallback.ServeHTTP(w, r)
			return
		}
		p, err := a.getPostContext(r.Context(), postPath)
		if err != nil && !errors.Is(err, errPostNotFound) {
			a.error("Failed to get post for social image", "err", err, "path", postPath)
			a.serveError(w, r, "", http.StatusInternalServerError)
			return
		}
		if err != nil || !a.socialImagesEnabledForPost(p) || len(a.photoLinks(p)) != 0 {
			fallback.ServeHTTP(w, r)
			return
		}
		request := &socialImageRequest{
			post:      p,
			title:     a.titleOrFallback(p),
			blogTitle: a.renderedBlogTitle(a.getBlogFromPost(p)),
		}
		ctx := context.WithValue(r.Context(), socialImageRequestKey, request)
		if p.Visibility == visibilityPublic && !a.isPrivate() {
			ctx = context.WithValue(ctx, cacheLoggedInKey, true)
			hash := a.socialImageHashForPost(p, request.title, request.blogTitle)
			if r.URL.Query().Get(socialImageVersionParam) == string(hash[:]) {
				ctx = context.WithValue(ctx, cacheImmutableKey, true)
			}
			if p.Path != a.getRelativePath(p.Blog, "") {
				ctx = context.WithValue(ctx, publicCacheKey, true)
			}
		}
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (a *goBlog) serveSocialImage(w http.ResponseWriter, r *http.Request) {
	request, _ := r.Context().Value(socialImageRequestKey).(*socialImageRequest)
	if request == nil {
		http.NotFound(w, r)
		return
	}
	img, err := socialimage.Render(a.socialImageData(request.post, request.title, request.blogTitle))
	if err != nil {
		a.error("Failed to generate social image", "err", err, "path", request.post.Path)
		a.serveError(w, r, "Failed to generate social image", http.StatusInternalServerError)
		return
	}
	w.Header().Set(contentType, contenttype.PNG)
	_, _ = w.Write(img) //nolint:gosec // only locally encoded PNG bytes, never HTML
}
