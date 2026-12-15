package main

import (
	"cmp"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/araddon/dateparse"
	"github.com/jlelse/feeds"
	"go.goblog.app/app/pkgs/bufferpool"
	"go.goblog.app/app/pkgs/contenttype"
)

type feedType string

const (
	noFeed      feedType = ""
	rssFeed     feedType = "rss"
	atomFeed    feedType = "atom"
	jsonFeed    feedType = "json"
	minRssFeed  feedType = "min.rss"
	minAtomFeed feedType = "min.atom"
	minJSONFeed feedType = "min.json"
)

func (a *goBlog) GetBlogFeedPath(blog, feed string) (string, error) {
	if blog == "" {
		blog = a.cfg.DefaultBlog
	}
	bc, ok := a.cfg.Blogs[blog]
	if !ok {
		return "", fmt.Errorf("blog %q does not exist", blog)
	}
	switch feedType(feed) {
	case rssFeed, atomFeed, jsonFeed, minRssFeed, minAtomFeed, minJSONFeed:
	default:
		return "", fmt.Errorf("unsupported feed type %q", feed)
	}
	return bc.getRelativePath("") + "." + feed, nil
}

func (a *goBlog) generateFeed(blog string, f feedType, w http.ResponseWriter, r *http.Request, posts []*post, title, description, path, query string) {
	now := time.Now()
	settings := a.cfg.Blogs[blog].blogSettings()
	if title == "" {
		title = settings.renderedTitle
	} else {
		title = a.renderMdTitle(title)
	}
	description = cmp.Or(description, settings.description)
	feed := &feeds.Feed{
		Title:       title,
		Description: description,
		Link:        &feeds.Link{Href: a.getFullAddress(path) + query},
		Created:     now,
		Author: &feeds.Author{
			Name:  a.cfg.User.Name,
			Email: a.cfg.User.Email,
		},
		Image: &feeds.Image{
			Url: a.profileImagePath(profileImageFormatJPEG, 0),
		},
	}
	fallbackTitle := rawQueryMayContain(r, "fallbacktitle") && r.URL.Query().Has("fallbacktitle")
	for _, p := range posts {
		buf := bufferpool.Get()
		switch f {
		case minRssFeed, minAtomFeed, minJSONFeed:
			a.minFeedHTML(buf, p)
		default:
			a.feedHTML(buf, p)
		}
		itemTitle := p.RenderedTitle
		var summary string
		if fallbackTitle {
			itemTitle, summary = a.postTitleAndSummary(p, true)
		} else {
			summary = a.postSummary(p)
		}
		feed.Add(&feeds.Item{
			Title:       itemTitle,
			Link:        &feeds.Link{Href: a.fullPostURL(p)},
			Description: summary,
			Id:          p.Path,
			Content:     buf.String(),
			Created:     noError(dateparse.ParseLocal(p.Published)),
			Updated:     noError(dateparse.ParseLocal(p.Updated)),
			Tags:        sortedStrings(p.Parameters[a.cfg.Micropub.CategoryParam]),
		})
		bufferpool.Put(buf)
	}
	var feedWriteFunc func(w io.Writer) error
	var feedMediaType string
	switch f {
	case rssFeed, minRssFeed:
		feedMediaType = contenttype.RSS
		feedWriteFunc = feed.WriteRss
	case atomFeed, minAtomFeed:
		feedMediaType = contenttype.ATOM
		feedWriteFunc = feed.WriteAtom
	case jsonFeed, minJSONFeed:
		feedMediaType = contenttype.JSONFeed
		feedWriteFunc = feed.WriteJSON
	default:
		a.serve404(w, r)
		return
	}
	a.respondWithMinified(w, r, feedMediaType, feedMediaType+contenttype.CharsetUtf8Suffix, feedWriteFunc)
}
