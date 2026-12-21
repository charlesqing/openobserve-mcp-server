package main

import (
	"compress/gzip"
	"net/http"
	"strings"
)

// gzipResponseWriter compresses the response body on the fly. It defers the
// underlying WriteHeader until the first Write so status-only responses (204
// accepted notifications from Streamable HTTP) never advertise a gzip body
// they do not have. Flush is forwarded through gzip so SSE events are still
// delivered immediately.
type gzipResponseWriter struct {
	http.ResponseWriter
	gz          *gzip.Writer
	code        int
	headerAsked bool
	started     bool
}

func (w *gzipResponseWriter) WriteHeader(code int) {
	if w.headerAsked {
		return
	}
	w.headerAsked = true
	w.code = code
	// Do not call the underlying WriteHeader yet: gzip headers must be set
	// before the response line goes out, which happens on first Write.
}

func (w *gzipResponseWriter) start() {
	if w.started {
		return
	}
	h := w.Header()
	h.Del("Content-Length")
	h.Set("Content-Encoding", "gzip")
	h.Add("Vary", "Accept-Encoding")
	code := w.code
	if code == 0 {
		code = http.StatusOK
	}
	w.ResponseWriter.WriteHeader(code)
	w.gz = gzip.NewWriter(w.ResponseWriter)
	w.started = true
}

func (w *gzipResponseWriter) Write(b []byte) (int, error) {
	w.start()
	return w.gz.Write(b)
}

func (w *gzipResponseWriter) Flush() {
	if !w.started {
		w.flushEmpty()
		return
	}
	_ = w.gz.Flush()
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *gzipResponseWriter) flushEmpty() {
	if !w.headerAsked {
		return
	}
	code := w.code
	if code == 0 {
		code = http.StatusOK
	}
	w.ResponseWriter.WriteHeader(code)
	w.headerAsked = false
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Unwrap lets http.ResponseController reach the underlying writer for write
// deadlines, which Streamable HTTP relies on.
func (w *gzipResponseWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *gzipResponseWriter) close() {
	if !w.started {
		w.flushEmpty()
		return
	}
	_ = w.gz.Close()
}

// gzipMiddleware compresses responses only when the client asks for gzip.
// apply is a predicate so callers can restrict compression to selected paths
// (e.g. /mcp only, leaving health probes and metrics untouched).
func gzipMiddleware(apply func(*http.Request) bool, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !apply(r) || !acceptsGzip(r.Header.Get("Accept-Encoding")) {
			next.ServeHTTP(w, r)
			return
		}
		gw := &gzipResponseWriter{ResponseWriter: w}
		defer gw.close()
		next.ServeHTTP(gw, r)
	})
}

func acceptsGzip(header string) bool {
	for _, token := range strings.Split(header, ",") {
		part := strings.TrimSpace(token)
		if part == "gzip" || strings.HasPrefix(part, "gzip;") {
			return true
		}
	}
	return false
}
