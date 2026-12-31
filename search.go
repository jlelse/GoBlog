package main

import (
	"context"
	"encoding/base64"
	"net/http"
	"path"
	"strings"

	"github.com/go-chi/chi/v5"
)

const defaultSearchPath = "/search"
const searchPlaceholder = "{search}"

func (a *goBlog) serveSearch(w http.ResponseWriter, r *http.Request) {
	servePath := r.Context().Value(pathKey).(string)
	err := r.ParseForm() //nolint:gosec
	if err != nil {
		a.serveError(w, r, err.Error(), http.StatusBadRequest)
		return
	}
	if q := r.Form.Get("q"); q != "" {
		// Trim query
		q = strings.TrimSpace(q)
		// Redirect to results
		http.Redirect(w, r, path.Join(servePath, searchEncode(q)), http.StatusFound)
		return
	}
	a.render(w, r, a.renderSearch, &renderData{
		Canonical: a.getFullAddress(servePath),
	})
}

func (a *goBlog) serveSearchResult(w http.ResponseWriter, r *http.Request) {
	searchParamValue, decodedSearch := searchQuery(chi.URLParam(r, "search"))
	if decodedSearch == "" {
		a.serveError(w, r, "Invalid search query", http.StatusBadRequest)
		return
	}
	// Serve index
	a.serveIndex(w, r.WithContext(context.WithValue(r.Context(), indexConfigKey, &indexConfig{
		path:   r.Context().Value(pathKey).(string) + "/" + searchParamValue,
		search: decodedSearch,
	})))
}

func searchQuery(encoded string) (canonical, query string) {
	raw := searchDecode(encoded)
	query = strings.TrimSpace(raw)
	if query != raw || strings.ContainsAny(encoded, "\r\n") {
		return searchEncode(query), query
	}
	return encoded, query
}

func searchEncode(search string) string {
	return base64.URLEncoding.EncodeToString([]byte(search))
}

var strictSearchEncoding = base64.URLEncoding.Strict()

func searchDecode(encoded string) string {
	db, err := strictSearchEncoding.DecodeString(encoded)
	if err != nil {
		return ""
	}
	return string(db)
}
