package httplog

import (
	"bufio"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type baseTestWriter struct {
	header           http.Header
	status           int
	wroteHeader      bool
	writeHeaderCalls []int
	written          int64
	writeN           int
	writeErr         error
}

func newBaseTestWriter() *baseTestWriter {
	return &baseTestWriter{header: make(http.Header)}
}

func (w *baseTestWriter) Header() http.Header {
	return w.header
}

func (w *baseTestWriter) Write(p []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	n := len(p)
	err := error(nil)
	if w.writeN > 0 {
		n = w.writeN
	}
	if w.writeErr != nil {
		err = w.writeErr
	}
	w.written += int64(n)
	return n, err
}

func (w *baseTestWriter) WriteHeader(code int) {
	w.writeHeaderCalls = append(w.writeHeaderCalls, code)
	if !w.wroteHeader && (code >= 200 || code == http.StatusSwitchingProtocols) {
		w.status = code
		w.wroteHeader = true
	}
}

type flusherOnlyTestWriter struct {
	*baseTestWriter
	flushed int
}

func (w *flusherOnlyTestWriter) Flush() {
	w.flushed++
}

type flusherStringTestWriter struct {
	*baseTestWriter
	flushed     int
	stringCalls int
	stringErr   error
}

func (w *flusherStringTestWriter) Flush() {
	w.flushed++
}

func (w *flusherStringTestWriter) WriteString(s string) (int, error) {
	w.stringCalls++
	return len(s), w.stringErr
}

type http1TestWriter struct {
	*baseTestWriter
	flushed       int
	hijacks       int
	hijackErr     error
	readFromCalls int
	readFromN     int64
	readFromErr   error
	stringCalls   int
	stringErr     error
}

func newHTTP1TestWriter() *http1TestWriter {
	return &http1TestWriter{baseTestWriter: newBaseTestWriter()}
}

func (w *http1TestWriter) Flush() {
	w.flushed++
}

func (w *http1TestWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	w.hijacks++
	return nil, nil, w.hijackErr
}

func (w *http1TestWriter) ReadFrom(src io.Reader) (int64, error) {
	w.readFromCalls++
	if w.readFromN != 0 || w.readFromErr != nil {
		return w.readFromN, w.readFromErr
	}
	return io.Copy(io.Discard, src)
}

func (w *http1TestWriter) WriteString(s string) (int, error) {
	w.stringCalls++
	if w.stringErr != nil {
		return 0, w.stringErr
	}
	return len(s), nil
}

type mixedTestWriter struct {
	*baseTestWriter
	flushed   int
	hijacks   int
	hijackErr error
}

func (w *mixedTestWriter) Flush() {
	w.flushed++
}

func (w *mixedTestWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	w.hijacks++
	return nil, nil, w.hijackErr
}

type controllerTestWriter struct {
	*baseTestWriter
	readDeadlines  []time.Time
	writeDeadlines []time.Time
	fullDuplex     int
}

func (w *controllerTestWriter) SetReadDeadline(deadline time.Time) error {
	w.readDeadlines = append(w.readDeadlines, deadline)
	return nil
}

func (w *controllerTestWriter) SetWriteDeadline(deadline time.Time) error {
	w.writeDeadlines = append(w.writeDeadlines, deadline)
	return nil
}

func (w *controllerTestWriter) EnableFullDuplex() error {
	w.fullDuplex++
	return nil
}

type http1ControllerTestWriter struct {
	*http1TestWriter
	readDeadlines  []time.Time
	writeDeadlines []time.Time
	fullDuplex     int
}

func (w *http1ControllerTestWriter) SetReadDeadline(deadline time.Time) error {
	w.readDeadlines = append(w.readDeadlines, deadline)
	return nil
}

func (w *http1ControllerTestWriter) SetWriteDeadline(deadline time.Time) error {
	w.writeDeadlines = append(w.writeDeadlines, deadline)
	return nil
}

func (w *http1ControllerTestWriter) EnableFullDuplex() error {
	w.fullDuplex++
	return nil
}

func TestResponseWriterInterfaceExposure(t *testing.T) {
	check := func(t *testing.T, base http.ResponseWriter, wantMask uint16) {
		t.Helper()
		st := acquireState()
		defer releaseState(st)
		w := st.wrap(base)
		_, hasFlusher := w.(http.Flusher)
		_, hasHijacker := w.(http.Hijacker)
		_, hasReaderFrom := w.(io.ReaderFrom)
		_, hasStringWriter := w.(io.StringWriter)
		var got uint16
		if hasFlusher {
			got |= capFlusher
		}
		if hasHijacker {
			got |= capHijacker
		}
		if hasReaderFrom {
			got |= capReaderFrom
		}
		if hasStringWriter {
			got |= capStringWriter
		}
		assert.Equal(t, wantMask, got)
		assert.Equal(t, base, w.(interface{ Unwrap() http.ResponseWriter }).Unwrap())
	}

	t.Run("minimal", func(t *testing.T) {
		check(t, newBaseTestWriter(), 0)
	})
	t.Run("flusher", func(t *testing.T) {
		check(t, &flusherOnlyTestWriter{baseTestWriter: newBaseTestWriter()}, capFlusher)
	})
	t.Run("flusher and string writer", func(t *testing.T) {
		check(t, &flusherStringTestWriter{baseTestWriter: newBaseTestWriter()}, maskFlusherString)
	})
	t.Run("http1 and compressed style", func(t *testing.T) {
		check(t, newHTTP1TestWriter(), maskHTTP1)
	})
	t.Run("unknown mixed mask falls back to base", func(t *testing.T) {
		check(t, &mixedTestWriter{baseTestWriter: newBaseTestWriter()}, 0)
	})
	t.Run("deadline only falls back to base", func(t *testing.T) {
		check(t, &controllerTestWriter{baseTestWriter: newBaseTestWriter()}, 0)
	})
	t.Run("response recorder", func(t *testing.T) {
		rec := httptest.NewRecorder()
		check(t, rec, maskFlusherString)
	})
}

func TestResponseWriterDelegation(t *testing.T) {
	t.Run("flush", func(t *testing.T) {
		base := newHTTP1TestWriter()
		st := acquireState()
		defer releaseState(st)
		w := st.wrap(base)
		w.(http.Flusher).Flush()
		assert.Equal(t, 1, base.flushed)
	})

	t.Run("flush falls back to flusher implementer", func(t *testing.T) {
		base := &flusherOnlyTestWriter{baseTestWriter: newBaseTestWriter()}
		st := acquireState()
		defer releaseState(st)
		w := st.wrap(base)
		w.(http.Flusher).Flush()
		assert.Equal(t, 1, base.flushed)
	})

	t.Run("hijack", func(t *testing.T) {
		base := newHTTP1TestWriter()
		base.hijackErr = errors.New("hijack error")
		st := acquireState()
		defer releaseState(st)
		w := st.wrap(base)
		_, _, err := w.(http.Hijacker).Hijack()
		assert.ErrorIs(t, err, base.hijackErr)
		assert.Equal(t, 1, base.hijacks)
		assert.Equal(t, http.StatusOK, st.resp.status)
	})

	t.Run("successful hijack defaults status to 101", func(t *testing.T) {
		base := newHTTP1TestWriter()
		st := acquireState()
		defer releaseState(st)
		w := st.wrap(base)
		_, _, err := w.(http.Hijacker).Hijack()
		require.NoError(t, err)
		assert.Equal(t, http.StatusSwitchingProtocols, st.resp.status)
	})

	t.Run("unknown mask is conservative", func(t *testing.T) {
		base := &mixedTestWriter{baseTestWriter: newBaseTestWriter()}
		st := acquireState()
		defer releaseState(st)
		w := st.wrap(base)
		_, ok := w.(http.Flusher)
		assert.False(t, ok)
		_, ok = w.(http.Hijacker)
		assert.False(t, ok)
		_, ok = w.(io.ReaderFrom)
		assert.False(t, ok)
		_, ok = w.(io.StringWriter)
		assert.False(t, ok)
		assert.Equal(t, base, w.(interface{ Unwrap() http.ResponseWriter }).Unwrap())

		rc := http.NewResponseController(w)
		require.NoError(t, rc.Flush())
		assert.Equal(t, 1, base.flushed)
		_, _, err := rc.Hijack()
		require.ErrorIs(t, err, base.hijackErr)
		assert.Equal(t, 1, base.hijacks)
	})

	t.Run("direct string and reader fallbacks", func(t *testing.T) {
		r := &response{rw: newBaseTestWriter(), status: http.StatusOK}
		n, err := r.writeString("hello")
		require.NoError(t, err)
		assert.Equal(t, 5, n)
		m, err := r.readFrom(strings.NewReader("world"))
		require.NoError(t, err)
		assert.EqualValues(t, 5, m)
		assert.EqualValues(t, 10, r.written)
	})
}

func TestResponseController(t *testing.T) {
	t.Run("unwraps for deadline and full duplex", func(t *testing.T) {
		base := &controllerTestWriter{baseTestWriter: newBaseTestWriter()}
		st := acquireState()
		defer releaseState(st)
		w := st.wrap(base)
		rc := http.NewResponseController(w)
		readDeadline := time.Unix(100, 0)
		writeDeadline := time.Unix(200, 0)
		require.NoError(t, rc.SetReadDeadline(readDeadline))
		require.NoError(t, rc.SetWriteDeadline(writeDeadline))
		require.NoError(t, rc.EnableFullDuplex())
		assert.Equal(t, []time.Time{readDeadline}, base.readDeadlines)
		assert.Equal(t, []time.Time{writeDeadline}, base.writeDeadlines)
		assert.Equal(t, 1, base.fullDuplex)
		assert.ErrorIs(t, rc.Flush(), http.ErrNotSupported)
		_, _, err := rc.Hijack()
		assert.ErrorIs(t, err, http.ErrNotSupported)
	})

	t.Run("uses wrapper methods and unwraps deadlines when supported", func(t *testing.T) {
		base := &http1ControllerTestWriter{http1TestWriter: newHTTP1TestWriter()}
		st := acquireState()
		defer releaseState(st)
		w := st.wrap(base)
		rc := http.NewResponseController(w)
		require.NoError(t, rc.Flush())
		assert.Equal(t, 1, base.flushed)
		_, _, err := rc.Hijack()
		require.ErrorIs(t, err, base.hijackErr)
		assert.Equal(t, 1, base.hijacks)
		readDeadline := time.Unix(100, 0)
		writeDeadline := time.Unix(200, 0)
		require.NoError(t, rc.SetReadDeadline(readDeadline))
		require.NoError(t, rc.SetWriteDeadline(writeDeadline))
		require.NoError(t, rc.EnableFullDuplex())
		assert.Equal(t, []time.Time{readDeadline}, base.readDeadlines)
		assert.Equal(t, []time.Time{writeDeadline}, base.writeDeadlines)
		assert.Equal(t, 1, base.fullDuplex)
	})

	t.Run("flusher string writer does not expose hijacker", func(t *testing.T) {
		base := &flusherStringTestWriter{baseTestWriter: newBaseTestWriter()}
		st := acquireState()
		defer releaseState(st)
		w := st.wrap(base)
		rc := http.NewResponseController(w)
		require.NoError(t, rc.Flush())
		assert.Equal(t, 1, base.flushed)
		_, _, err := rc.Hijack()
		assert.ErrorIs(t, err, http.ErrNotSupported)
	})
}

func TestWriteStringCounts(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		base := newHTTP1TestWriter()
		var out syncBuffer
		h := newTestHandler(&out, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n, err := io.WriteString(w, "hello")
			assert.Equal(t, 5, n)
			assert.NoError(t, err)
		}))
		h.ServeHTTP(base, httptest.NewRequest(http.MethodGet, "/string", nil))
		assert.Equal(t, 1, base.stringCalls)
		assert.Contains(t, out.String(), `"GET /string HTTP/1.1" 200 5 `)
	})

	t.Run("error", func(t *testing.T) {
		errString := errors.New("string error")
		base := newHTTP1TestWriter()
		base.stringErr = errString
		var out syncBuffer
		h := newTestHandler(&out, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n, err := io.WriteString(w, "hello")
			assert.Equal(t, 0, n)
			assert.ErrorIs(t, err, errString)
		}))
		h.ServeHTTP(base, httptest.NewRequest(http.MethodGet, "/string-error", nil))
		assert.Equal(t, 1, base.stringCalls)
		assert.Contains(t, out.String(), `"GET /string-error HTTP/1.1" 200 0 `)
	})
}

func TestReadFromCounts(t *testing.T) {
	t.Run("success uses underlying reader from", func(t *testing.T) {
		base := newHTTP1TestWriter()
		var out syncBuffer
		reader := &readerOnly{}
		reader.reset("abcdef")
		h := newTestHandler(&out, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n, err := io.Copy(w, reader)
			require.NoError(t, err)
			assert.EqualValues(t, 6, n)
		}))
		h.ServeHTTP(base, httptest.NewRequest(http.MethodGet, "/readfrom", nil))
		assert.Equal(t, 1, base.readFromCalls)
		assert.Contains(t, out.String(), `"GET /readfrom HTTP/1.1" 200 6 `)
	})

	t.Run("partial error is counted", func(t *testing.T) {
		base := newHTTP1TestWriter()
		base.readFromN = 3
		base.readFromErr = io.ErrUnexpectedEOF
		var out syncBuffer
		reader := &readerOnly{}
		reader.reset("abcdef")
		h := newTestHandler(&out, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n, err := io.Copy(w, reader)
			assert.EqualValues(t, 3, n)
			assert.ErrorIs(t, err, io.ErrUnexpectedEOF)
		}))
		h.ServeHTTP(base, httptest.NewRequest(http.MethodGet, "/readfrom-error", nil))
		assert.Equal(t, 1, base.readFromCalls)
		assert.Contains(t, out.String(), `"GET /readfrom-error HTTP/1.1" 200 3 `)
	})

	t.Run("header commit errors", func(t *testing.T) {
		tests := []struct {
			name       string
			readFromN  int64
			readFrom   error
			input      string
			wantStatus int
		}{
			{
				name:       "content length error commits implicit 200",
				readFrom:   http.ErrContentLength,
				input:      "body",
				wantStatus: http.StatusOK,
			},
			{
				name:       "body not allowed error commits implicit 200",
				readFrom:   http.ErrBodyNotAllowed,
				input:      "body",
				wantStatus: http.StatusOK,
			},
			{
				name:       "empty source does not commit",
				input:      "",
				wantStatus: http.StatusInternalServerError,
			},
			{
				name:       "positive count commits",
				readFromN:  2,
				input:      "body",
				wantStatus: http.StatusOK,
			},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				base := newHTTP1TestWriter()
				base.readFromN = tt.readFromN
				base.readFromErr = tt.readFrom
				var out syncBuffer
				reader := &readerOnly{}
				reader.reset(tt.input)
				h := newTestHandler(&out, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					_, _ = io.Copy(w, reader)
					w.WriteHeader(http.StatusInternalServerError)
				}))
				h.ServeHTTP(base, httptest.NewRequest(http.MethodGet, "/readfrom-status", nil))
				assert.Equal(t, 1, base.readFromCalls)
				assert.Contains(t, out.String(), `"GET /readfrom-status HTTP/1.1" `+strconv.Itoa(tt.wantStatus)+` `)
			})
		}
	})
}

func TestResetDropsLargeBuffer(t *testing.T) {
	r := &response{buf: make([]byte, 0, maxPooledBuffer+1)}
	r.reset()
	assert.Nil(t, r.buf)

	r = &response{buf: make([]byte, 0, maxPooledBuffer)}
	r.reset()
	assert.NotNil(t, r.buf)
	assert.Equal(t, 0, len(r.buf))
	assert.Equal(t, maxPooledBuffer, cap(r.buf))
}

type benchHTTP1Writer struct {
	header  http.Header
	status  int
	written int64
	flushed int
}

func newBenchHTTP1Writer() *benchHTTP1Writer {
	return &benchHTTP1Writer{header: make(http.Header)}
}

func (w *benchHTTP1Writer) reset() {
	clear(w.header)
	w.status = 0
	w.written = 0
	w.flushed = 0
}

func (w *benchHTTP1Writer) Header() http.Header {
	return w.header
}

func (w *benchHTTP1Writer) Write(p []byte) (int, error) {
	w.written += int64(len(p))
	return len(p), nil
}

func (w *benchHTTP1Writer) WriteHeader(code int) {
	w.status = code
}

func (w *benchHTTP1Writer) Flush() {
	w.flushed++
}

func (w *benchHTTP1Writer) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return nil, nil, http.ErrNotSupported
}

func (w *benchHTTP1Writer) ReadFrom(src io.Reader) (int64, error) {
	const n = 4
	w.written += n
	return n, nil
}

func (w *benchHTTP1Writer) WriteString(s string) (int, error) {
	w.written += int64(len(s))
	return len(s), nil
}

func TestResponseCompositionWithRecorder(t *testing.T) {
	var out syncBuffer
	h := newTestHandler(&out, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(http.StatusAccepted)
		_, _ = io.WriteString(w, "accepted")
	}))
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/recorder", strings.NewReader("body"))
	h.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusAccepted, rec.Code)
	assert.Equal(t, "accepted", rec.Body.String())
	assert.Contains(t, out.String(), `"POST /recorder HTTP/1.1" 202 8 `)
}
