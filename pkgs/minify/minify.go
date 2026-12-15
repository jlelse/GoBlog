// Package minify provides HTML, CSS, and JS minification.
package minify

import (
	"io"
	"sync"

	"github.com/tdewolff/minify/v2"
	mCss "github.com/tdewolff/minify/v2/css"
	mHtml "github.com/tdewolff/minify/v2/html"
	mJs "github.com/tdewolff/minify/v2/js"
	mJson "github.com/tdewolff/minify/v2/json"
	mXml "github.com/tdewolff/minify/v2/xml"
	"go.goblog.app/app/pkgs/contenttype"
)

var getMinifier = sync.OnceValue(func() *minify.M {
	return newMinifier(mCss.Minify)
})

// NewPage skips a second CSS pass for compiled assets, preserving their CSP hashes.
func NewPage(compiled func([]byte) bool) *minify.M {
	return newMinifier(func(m *minify.M, w io.Writer, r io.Reader, params map[string]string) error {
		if buf, ok := r.(interface{ Bytes() []byte }); ok && compiled(buf.Bytes()) {
			_, err := w.Write(buf.Bytes())
			return err
		}
		return mCss.Minify(m, w, r, params)
	})
}

func newMinifier(css minify.MinifierFunc) *minify.M {
	m := minify.New()
	// HTML
	m.AddFunc(contenttype.HTML, (&mHtml.Minifier{
		KeepDocumentTags: true,
	}).Minify)
	// CSS
	m.AddFunc(contenttype.CSS, css)
	// JS
	m.AddFunc(contenttype.JS, mJs.Minify)
	m.AddFunc("application/javascript", mJs.Minify)
	// XML
	m.AddFunc(contenttype.XML, mXml.Minify)
	m.AddFunc(contenttype.RSS, mXml.Minify)
	m.AddFunc(contenttype.ATOM, mXml.Minify)
	// JSON
	m.AddFunc(contenttype.JSON, mJson.Minify)
	m.AddFunc(contenttype.JSONFeed, mJson.Minify)
	m.AddFunc(contenttype.AS, mJson.Minify)
	return m
}

// Get returns the minifier instance.
func Get() *minify.M {
	return getMinifier()
}
