package metrics

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestStoreCounterAndDuration(t *testing.T) {
	s := NewStore()
	s.IncCounter("openobserve_mcp_tool_calls_total", map[string]string{"tool": "search_logs", "status": "ok"})
	s.IncCounter("openobserve_mcp_tool_calls_total", map[string]string{"tool": "search_logs", "status": "ok"})
	s.IncCounter("openobserve_mcp_tool_calls_total", map[string]string{"tool": "search_logs", "status": "error"})
	s.ObserveDuration("openobserve_mcp_tool_duration_seconds", map[string]string{"tool": "search_logs"}, 1500*time.Millisecond)

	out := s.Render()
	for _, want := range []string{
		`# TYPE openobserve_mcp_tool_calls_total counter`,
		`openobserve_mcp_tool_calls_total{status="error",tool="search_logs"} 1`,
		`openobserve_mcp_tool_calls_total{status="ok",tool="search_logs"} 2`,
		`# TYPE openobserve_mcp_tool_duration_seconds summary`,
		`openobserve_mcp_tool_duration_seconds_sum{tool="search_logs"} 1.5`,
		`openobserve_mcp_tool_duration_seconds_count{tool="search_logs"} 1`,
		`# TYPE openobserve_mcp_tool_duration_seconds_avg gauge`,
		`openobserve_mcp_tool_duration_seconds_avg{tool="search_logs"} 1.5`,
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("rendered output missing %q:\n%s", want, out)
		}
	}
}

func TestStoreHTTPObserve(t *testing.T) {
	s := NewStore()
	s.ObserveHTTPRequest("/mcp", 200, 10*time.Millisecond)
	s.ObserveHTTPRequest("/mcp", 401, 5*time.Millisecond)
	out := s.Render()
	if !strings.Contains(out, `openobserve_mcp_http_requests_total{path="/mcp",status="200"} 1`) {
		t.Fatalf("missing 200 series:\n%s", out)
	}
	if !strings.Contains(out, `openobserve_mcp_http_requests_total{path="/mcp",status="401"} 1`) {
		t.Fatalf("missing 401 series:\n%s", out)
	}
}

func TestMiddlewareRecordsStatus(t *testing.T) {
	s := NewStore()
	handler := s.Middleware("/mcp", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	out := s.Render()
	if !strings.Contains(out, `openobserve_mcp_http_requests_total{path="/mcp",status="401"} 1`) {
		t.Fatalf("middleware did not record 401:\n%s", out)
	}
	if !strings.Contains(out, `openobserve_mcp_http_duration_seconds_count{path="/mcp"} 1`) {
		t.Fatalf("middleware did not record duration:\n%s", out)
	}
}

func TestRenderDeterministic(t *testing.T) {
	s := NewStore()
	s.IncCounter("c", map[string]string{"a": "1", "b": "2"})
	s.IncCounter("c", map[string]string{"b": "2", "a": "1"})
	first := s.Render()
	second := s.Render()
	if first != second {
		t.Fatal("render output not deterministic for identical state")
	}
	if !strings.Contains(first, `c{a="1",b="2"} 2`) {
		t.Fatalf("labels not sorted/grouped correctly:\n%s", first)
	}
}

// deadlineWriter records whether http.ResponseController could reach it.
type deadlineWriter struct {
	http.ResponseWriter
	set bool
}

func (d *deadlineWriter) SetWriteDeadline(time.Time) error {
	d.set = true
	return nil
}

func TestMiddlewarePreservesResponseController(t *testing.T) {
	s := NewStore()
	dw := &deadlineWriter{ResponseWriter: httptest.NewRecorder()}
	h := s.Middleware("/stream/health", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
	}))
	h.ServeHTTP(dw, httptest.NewRequest("GET", "/stream/health", nil))
	if !dw.set {
		t.Fatal("ResponseController could not reach underlying writer through the metrics recorder")
	}
}
