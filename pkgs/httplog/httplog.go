// Package httplog provides an Apache Combined Log Format middleware with
// steady-state zero allocations per request after pool warm-up and an always
// empty host field.
package httplog

import (
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"
	"unicode/utf8"
)

const timeLayout = "02/Jan/2006:15:04:05 -0700"

type loggingHandler struct {
	out  io.Writer
	next http.Handler
	now  func() time.Time
}

// CombinedLoggingHandler returns a handler that wraps next and writes requests
// to out in Apache Combined Log Format.
func CombinedLoggingHandler(out io.Writer, next http.Handler) http.Handler {
	return &loggingHandler{out: out, next: next, now: time.Now}
}

func (h *loggingHandler) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	start := h.now()
	var urlSnap url.URL
	if req.URL != nil {
		urlSnap = *req.URL
	}
	st := acquireState()
	defer releaseState(st)
	wrapped := st.wrap(w)
	h.next.ServeHTTP(wrapped, req)
	if req.MultipartForm != nil {
		if err := req.MultipartForm.RemoveAll(); err != nil {
			return
		}
	}
	st.resp.buf = appendCombinedLogLine(st.resp.buf[:0], req, urlSnap, start, st.resp.status, st.resp.written)
	_, _ = h.out.Write(st.resp.buf)
}

// Formatting and escaping follow github.com/gorilla/handlers' Apache Combined
// Log Format implementation (Copyright (c) 2013 The Gorilla Authors, BSD-3-Clause,
// see LICENSE.gorilla).
func appendCombinedLogLine(buf []byte, req *http.Request, urlSnap url.URL, ts time.Time, status int, size int64) []byte {
	buf = appendCommonLogLine(buf, req, urlSnap, ts, status, size)
	buf = append(buf, ` "`...)
	buf = appendQuoted(buf, req.Referer())
	buf = append(buf, `" "`...)
	buf = appendQuoted(buf, req.UserAgent())
	buf = append(buf, '"', '\n')
	return buf
}

func appendCommonLogLine(buf []byte, req *http.Request, urlSnap url.URL, ts time.Time, status int, size int64) []byte {
	username := "-"
	if urlSnap.User != nil {
		if name := urlSnap.User.Username(); name != "" {
			username = name
		}
	}

	uri := req.RequestURI
	if req.ProtoMajor == 2 && req.Method == "CONNECT" {
		uri = req.Host
	}
	if uri == "" {
		uri = urlSnap.RequestURI()
	}

	buf = append(buf, " - "...)
	buf = append(buf, username...)
	buf = append(buf, " ["...)
	buf = ts.AppendFormat(buf, timeLayout)
	buf = append(buf, `] "`...)
	buf = append(buf, req.Method...)
	buf = append(buf, ' ')
	buf = appendQuoted(buf, uri)
	buf = append(buf, ' ')
	buf = append(buf, req.Proto...)
	buf = append(buf, `" `...)
	buf = strconv.AppendInt(buf, int64(status), 10)
	buf = append(buf, ' ')
	buf = strconv.AppendInt(buf, size, 10)
	return buf
}

const lowerhex = "0123456789abcdef"

func appendQuoted(buf []byte, s string) []byte {
	for len(s) > 0 {
		r := rune(s[0])
		width := 1
		if r >= utf8.RuneSelf {
			r, width = utf8.DecodeRuneInString(s)
		}
		if width == 1 && r == utf8.RuneError {
			buf = append(buf, `\x`...)
			buf = append(buf, lowerhex[s[0]>>4], lowerhex[s[0]&0xF])
			s = s[width:]
			continue
		}
		if r == '"' || r == '\\' {
			buf = append(buf, '\\', byte(r))
			s = s[width:]
			continue
		}
		if strconv.IsPrint(r) {
			buf = utf8.AppendRune(buf, r)
			s = s[width:]
			continue
		}
		switch r {
		case '\a':
			buf = append(buf, `\a`...)
		case '\b':
			buf = append(buf, `\b`...)
		case '\f':
			buf = append(buf, `\f`...)
		case '\n':
			buf = append(buf, `\n`...)
		case '\r':
			buf = append(buf, `\r`...)
		case '\t':
			buf = append(buf, `\t`...)
		case '\v':
			buf = append(buf, `\v`...)
		default:
			switch {
			case r < ' ':
				buf = append(buf, `\x`...)
				buf = append(buf, lowerhex[s[0]>>4], lowerhex[s[0]&0xF])
			case r < 0x10000:
				buf = append(buf, `\u`...)
				for shift := 12; shift >= 0; shift -= 4 {
					buf = append(buf, lowerhex[r>>uint(shift)&0xF])
				}
			default:
				buf = append(buf, `\U`...)
				for shift := 28; shift >= 0; shift -= 4 {
					buf = append(buf, lowerhex[r>>uint(shift)&0xF])
				}
			}
		}
		s = s[width:]
	}
	return buf
}
