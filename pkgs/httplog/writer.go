package httplog

import (
	"bufio"
	"errors"
	"io"
	"net"
	"net/http"
	"sync"
)

const (
	capFlusher uint16 = 1 << iota
	capHijacker
	capReaderFrom
	capStringWriter
)

const (
	maskFlusherString = capFlusher | capStringWriter
	maskHTTP1         = capFlusher | capHijacker | capReaderFrom | capStringWriter
)

const maxPooledBuffer = 8 << 10

type response struct {
	rw          http.ResponseWriter
	status      int
	written     int64
	wroteHeader bool
	buf         []byte
}

func (r *response) Header() http.Header {
	return r.rw.Header()
}

func (r *response) Write(p []byte) (int, error) {
	n, err := r.rw.Write(p)
	r.written += int64(n)
	r.wroteHeader = true
	return n, err
}

func (r *response) WriteHeader(code int) {
	r.rw.WriteHeader(code)
	if !r.wroteHeader && (code >= 200 || code == http.StatusSwitchingProtocols) {
		r.status = code
		r.wroteHeader = true
	}
}

func (r *response) Unwrap() http.ResponseWriter {
	return r.rw
}

func (r *response) flush() {
	if f, ok := r.rw.(http.Flusher); ok {
		f.Flush()
		r.wroteHeader = true
	}
}

func (r *response) hijack() (net.Conn, *bufio.ReadWriter, error) {
	h, ok := r.rw.(http.Hijacker)
	if !ok {
		return nil, nil, http.ErrNotSupported
	}
	conn, rw, err := h.Hijack()
	if err == nil && !r.wroteHeader {
		r.status = http.StatusSwitchingProtocols
		r.wroteHeader = true
	}
	return conn, rw, err
}

func (r *response) readFrom(src io.Reader) (int64, error) {
	if rf, ok := r.rw.(io.ReaderFrom); ok {
		n, err := rf.ReadFrom(src)
		r.written += n
		if n > 0 || errors.Is(err, http.ErrContentLength) || errors.Is(err, http.ErrBodyNotAllowed) {
			r.wroteHeader = true
		}
		return n, err
	}
	return io.Copy(writerOnly{r}, src)
}

func (r *response) writeString(s string) (int, error) {
	if sw, ok := r.rw.(io.StringWriter); ok {
		n, err := sw.WriteString(s)
		r.written += int64(n)
		r.wroteHeader = true
		return n, err
	}
	return io.WriteString(writerOnly{r}, s)
}

func (r *response) reset() {
	r.rw = nil
	r.status = 0
	r.written = 0
	r.wroteHeader = false
	if cap(r.buf) > maxPooledBuffer {
		r.buf = nil
	} else {
		r.buf = r.buf[:0]
	}
}

type writerOnly struct {
	w io.Writer
}

func (w writerOnly) Write(p []byte) (int, error) {
	return w.w.Write(p)
}

type flusherResponse struct {
	*response
}

func (w flusherResponse) Flush() {
	w.flush()
}

type flusherStringResponse struct {
	*response
}

func (w flusherStringResponse) Flush() {
	w.flush()
}

func (w flusherStringResponse) WriteString(s string) (int, error) {
	return w.writeString(s)
}

type http1Response struct {
	*response
}

func (w http1Response) Flush() {
	w.flush()
}

func (w http1Response) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return w.hijack()
}

func (w http1Response) ReadFrom(src io.Reader) (int64, error) {
	return w.readFrom(src)
}

func (w http1Response) WriteString(s string) (int, error) {
	return w.writeString(s)
}

type state struct {
	resp          response
	flusher       flusherResponse
	flusherString flusherStringResponse
	http1         http1Response
}

var statePool = sync.Pool{New: func() any {
	s := &state{}
	s.flusher.response = &s.resp
	s.flusherString.response = &s.resp
	s.http1.response = &s.resp
	s.resp.buf = make([]byte, 0, 512)
	return s
}}

func acquireState() *state {
	return statePool.Get().(*state)
}

func releaseState(s *state) {
	s.resp.reset()
	statePool.Put(s)
}

func (s *state) wrap(w http.ResponseWriter) http.ResponseWriter {
	s.resp.rw = w
	s.resp.status = http.StatusOK
	s.resp.written = 0
	s.resp.wroteHeader = false
	s.resp.buf = s.resp.buf[:0]
	// Match curated capability sets exactly. Unknown combinations fall back to
	// the base response, which keeps Unwrap for http.ResponseController.
	switch capabilityMask(w) {
	case 0:
		return &s.resp
	case capFlusher:
		return &s.flusher
	case maskFlusherString:
		return &s.flusherString
	case maskHTTP1:
		return &s.http1
	default:
		return &s.resp
	}
}

func capabilityMask(w http.ResponseWriter) uint16 {
	var mask uint16
	if _, ok := w.(http.Flusher); ok {
		mask |= capFlusher
	}
	if _, ok := w.(http.Hijacker); ok {
		mask |= capHijacker
	}
	if _, ok := w.(io.ReaderFrom); ok {
		mask |= capReaderFrom
	}
	if _, ok := w.(io.StringWriter); ok {
		mask |= capStringWriter
	}
	return mask
}
