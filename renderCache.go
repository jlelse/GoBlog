package main

import "sync/atomic"

type blogRenderCache struct {
	metaDescription textCache
	headLinks       atomic.Pointer[renderedHeadLinks]
}

type renderedHeadLinks struct {
	title, imageHash, html string
}

type textCache struct {
	value atomic.Pointer[renderedText]
}

type renderedText struct {
	source, text string
}

func (c *textCache) get(source string, render func(string) string) string {
	if source == "" {
		return ""
	}
	if v := c.value.Load(); v != nil && v.source == source {
		return v.text
	}
	text := render(source)
	c.value.Store(&renderedText{source: source, text: text})
	return text
}

func (a *goBlog) renderedBlogTitle(bc *configBlog) string {
	if bc == nil {
		return ""
	}
	return bc.blogSettings().renderedTitle
}
