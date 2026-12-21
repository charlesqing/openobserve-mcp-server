package main

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGzipMiddlewareCompressesWhenAsked(t *testing.T) {
	h := gzipMiddleware(func(*http.Request) bool { return true }, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Probe", "yes")
		_, _ = w.Write([]byte(strings.Repeat("log-line ", 200)))
	}))
	req := httptest.NewRequest("GET", "/mcp", nil)
	req.Header.Set("Accept-Encoding", "gzip, deflate")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("missing Content-Encoding: %v", rec.Header())
	}
	if rec.Header().Get("X-Probe") != "yes" {
		t.Error("upstream headers lost")
	}
	if rec.Header().Get("Content-Length") != "" {
		t.Error("stale Content-Length must be removed")
	}
	zr, err := gzip.NewReader(strings.NewReader(rec.Body.String()))
	if err != nil {
		t.Fatalf("gzip reader: %v", err)
	}
	got, err := io.ReadAll(zr)
	if err != nil || string(got) != strings.Repeat("log-line ", 200) {
		t.Fatalf("roundtrip mismatch: %q %v", got, err)
	}
}

func TestGzipMiddlewarePassesThroughWithoutAccept(t *testing.T) {
	h := gzipMiddleware(func(*http.Request) bool { return true }, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("plain"))
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/mcp", nil))
	if rec.Header().Get("Content-Encoding") != "" {
		t.Error("must not gzip without Accept-Encoding: gzip")
	}
	if rec.Body.String() != "plain" {
		t.Errorf("body = %q", rec.Body.String())
	}
}

func TestGzipMiddlewareStatusOnlyResponse(t *testing.T) {
	h := gzipMiddleware(func(*http.Request) bool { return true }, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	req := httptest.NewRequest("POST", "/mcp", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Errorf("status = %d", rec.Code)
	}
	if rec.Header().Get("Content-Encoding") != "" {
		t.Error("204 must not advertise gzip body")
	}
	if rec.Body.Len() != 0 {
		t.Errorf("unexpected body %q", rec.Body.String())
	}
}

func TestGzipMiddlewareFlushDeliversSSEChunks(t *testing.T) {
	h := gzipMiddleware(func(*http.Request) bool { return true }, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("event: first\ndata: 1\n\n"))
		f := w.(http.Flusher)
		f.Flush()
		_, _ = w.Write([]byte("event: second\ndata: 2\n\n"))
		f.Flush()
	}))
	req := httptest.NewRequest("GET", "/mcp", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	zr, err := gzip.NewReader(strings.NewReader(rec.Body.String()))
	if err != nil {
		t.Fatalf("gzip reader: %v", err)
	}
	got, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "event: first") || !strings.Contains(string(got), "event: second") {
		t.Errorf("SSE events missing: %q", got)
	}
}

func TestGzipMiddlewarePathPredicate(t *testing.T) {
	h := gzipMiddleware(func(r *http.Request) bool { return r.URL.Path == "/mcp" }, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("body"))
	}))
	for _, tc := range []struct{ path, want string }{{"/mcp", "gzip"}, {"/healthz", ""}} {
		req := httptest.NewRequest("GET", tc.path, nil)
		req.Header.Set("Accept-Encoding", "gzip")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if got := rec.Header().Get("Content-Encoding"); got != tc.want {
			t.Errorf("%s: Content-Encoding = %q, want %q", tc.path, got, tc.want)
		}
	}
}
