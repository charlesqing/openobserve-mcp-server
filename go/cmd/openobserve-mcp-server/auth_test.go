package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/charlesqing/openobserve-mcp-server/internal/audit"
	"github.com/charlesqing/openobserve-mcp-server/internal/metrics"
)

func TestAuthorizeRequest(t *testing.T) {
	cases := []struct {
		name       string
		token      string
		allow      bool
		remote     string
		authHeader string
		want       string
	}{
		{"allow_unauth bypasses", "", true, "10.1.2.3:1234", "", ""},
		{"remote without token forbidden", "", false, "10.1.2.3:1234", "", "forbidden"},
		{"loopback without token allowed", "", false, "127.0.0.1:1234", "", ""},
		{"valid bearer token allowed", "s3cr3t", false, "10.1.2.3:1234", "Bearer s3cr3t", ""},
		{"invalid bearer token rejected", "s3cr3t", false, "127.0.0.1:1234", "Bearer wrong", "unauthorized"},
		{"missing bearer rejected", "s3cr3t", false, "127.0.0.1:1234", "", "unauthorized"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := authorizeRequest(tc.token, tc.allow, tc.remote, tc.authHeader)
			if got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestCoerceArg(t *testing.T) {
	cases := []struct {
		value string
		typ   string
		want  any
	}{
		{"42", "integer", int64(42)},
		{"1797233213000000", "integer", int64(1797233213000000)},
		{"2.5", "number", 2.5},
		{"true", "boolean", true},
		{"false", "boolean", false},
		{"logs", "string", "logs"},
		{"", "string", ""},
		{"not-a-number", "integer", "not-a-number"}, // failed coercion stays text for SDK validation
		{"123", "string", "123"},                    // numeric-looking string stays string when schema says string
	}
	for _, tc := range cases {
		got := coerceArg(tc.value, tc.typ)
		if got != tc.want {
			t.Errorf("coerceArg(%q, %q) = %#v (%T), want %#v (%T)",
				tc.value, tc.typ, got, got, tc.want, tc.want)
		}
	}
}

func TestSchemaArgType(t *testing.T) {
	cases := []struct {
		name string
		prop map[string]any
		want string
	}{
		{"plain type", map[string]any{"type": "integer"}, "integer"},
		{"nullable type array", map[string]any{"type": []any{"null", "integer"}}, "integer"},
		{"nullable type array int first", map[string]any{"type": []any{"integer", "null"}}, "integer"},
		{"pointer anyOf", map[string]any{"anyOf": []any{
			map[string]any{"type": "integer"},
			map[string]any{"type": "null"},
		}}, "integer"},
		{"pointer anyOf null first", map[string]any{"anyOf": []any{
			map[string]any{"type": "null"},
			map[string]any{"type": "boolean"},
		}}, "boolean"},
		{"oneOf string", map[string]any{"oneOf": []any{
			map[string]any{"type": "string"},
		}}, "string"},
		{"anyOf without non-null", map[string]any{"anyOf": []any{
			map[string]any{"type": "null"},
		}}, ""},
		{"unknown shape", map[string]any{"foo": "bar"}, ""},
	}
	for _, tc := range cases {
		if got := schemaArgType(tc.prop); got != tc.want {
			t.Errorf("%s: schemaArgType = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestNormalizeMetricsRoute(t *testing.T) {
	known := map[string]bool{
		"/mcp": true, "/health": true, "/healthz": true, "/stream/health": true,
		"/metrics": true, "/stream/tools": true,
	}
	cases := map[string]string{
		"/mcp":                    "/mcp",
		"/health":                 "/health",
		"/healthz":                "/healthz",
		"/stream/health":          "/stream/health",
		"/metrics":                "/metrics",
		"/stream/tools":           "/stream/tools",
		"/stream/tools/sql":       "/stream/tools",
		"/stream/tools/search":    "/stream/tools",
		"/random-scanner/junk":    "/other",
		"/":                       "/other",
		"/mcp/../admin/../health": "/other",
	}
	for in, want := range cases {
		if got := normalizeMetricsRoute(in, known); got != want {
			t.Errorf("normalizeMetricsRoute(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestValidateBindSecurity(t *testing.T) {
	cases := []struct {
		name    string
		host    string
		token   string
		allow   bool
		wantErr bool
	}{
		{"loopback no token", "127.0.0.1", "", false, false},
		{"localhost no token", "localhost", "", false, false},
		{"ipv6 loopback no token", "::1", "", false, false},
		{"non-loopback no token rejected", "0.0.0.0", "", false, true},
		{"lan no token rejected", "192.0.2.55", "", false, true},
		{"non-loopback with token ok", "0.0.0.0", "s3cr3t", false, false},
		{"non-loopback explicit allow ok", "0.0.0.0", "", true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateBindSecurity(tc.host, tc.token, tc.allow)
			if (err != nil) != tc.wantErr {
				t.Errorf("validateBindSecurity(%q,%q,%v) err=%v, wantErr=%v", tc.host, tc.token, tc.allow, err, tc.wantErr)
			}
		})
	}
}

func TestIsLoopbackHost(t *testing.T) {
	for _, host := range []string{"127.0.0.1", "::1", "localhost", "LOCALHOST", ""} {
		if !isLoopbackHost(host) {
			t.Errorf("expected %q to be loopback", host)
		}
	}
	for _, host := range []string{"0.0.0.0", "192.0.2.55", "example.com"} {
		if isLoopbackHost(host) {
			t.Errorf("expected %q to be non-loopback", host)
		}
	}
}

func TestAuthMiddlewareProtectsMCP(t *testing.T) {
	// Regression for the P0 bug: /mcp must be behind the same auth policy.
	state := &appState{authToken: "s3cr3t"}
	handler := state.authMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	// No token -> 401 even from loopback (token configured = all sources need it).
	req := httptest.NewRequest("POST", "/mcp", nil)
	req.RemoteAddr = "127.0.0.1:1234"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("no-token /mcp = %d, want 401", rec.Code)
	}

	// Valid bearer -> passes through.
	req2 := httptest.NewRequest("POST", "/mcp", nil)
	req2.RemoteAddr = "127.0.0.1:1234"
	req2.Header.Set("Authorization", "Bearer s3cr3t")
	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Errorf("valid-token /mcp = %d, want 200", rec2.Code)
	}

	// No-token config + remote addr -> 403 (fail-closed).
	open := &appState{}
	openHandler := open.authMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	req3 := httptest.NewRequest("POST", "/mcp", nil)
	req3.RemoteAddr = "10.1.2.3:1234"
	rec3 := httptest.NewRecorder()
	openHandler.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusForbidden {
		t.Errorf("remote no-config /mcp = %d, want 403", rec3.Code)
	}

	// Loopback without a token must NOT trust proxy-forwarded requests: a
	// same-host reverse proxy connects over loopback, so without this check
	// every proxied client would bypass auth.
	for name, hdr := range map[string][2]string{
		"X-Forwarded-For": {"X-Forwarded-For", "203.0.113.7"},
		"X-Real-IP":       {"X-Real-IP", "203.0.113.7"},
		"Forwarded":       {"Forwarded", "for=203.0.113.7"},
	} {
		req4 := httptest.NewRequest("POST", "/mcp", nil)
		req4.RemoteAddr = "127.0.0.1:1234"
		req4.Header.Set(hdr[0], hdr[1])
		rec4 := httptest.NewRecorder()
		openHandler.ServeHTTP(rec4, req4)
		if rec4.Code != http.StatusForbidden {
			t.Errorf("proxied loopback no-token (%s) = %d, want 403", name, rec4.Code)
		}
	}
	// A direct loopback client without forwarding headers still works.
	req5 := httptest.NewRequest("POST", "/mcp", nil)
	req5.RemoteAddr = "127.0.0.1:1234"
	rec5 := httptest.NewRecorder()
	openHandler.ServeHTTP(rec5, req5)
	if rec5.Code != http.StatusOK {
		t.Errorf("direct loopback no-token = %d, want 200", rec5.Code)
	}
	// With a token configured, forwarded requests carrying a valid bearer succeed.
	tokState := &appState{authToken: "s3cr3t"}
	tokHandler := tokState.authMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	req6 := httptest.NewRequest("POST", "/mcp", nil)
	req6.RemoteAddr = "127.0.0.1:1234"
	req6.Header.Set("X-Forwarded-For", "203.0.113.7")
	req6.Header.Set("Authorization", "Bearer s3cr3t")
	rec6 := httptest.NewRecorder()
	tokHandler.ServeHTTP(rec6, req6)
	if rec6.Code != http.StatusOK {
		t.Errorf("proxied request with valid token = %d, want 200", rec6.Code)
	}
}

func TestOptionalAuthHealth(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	// Default: health public.
	pub := (&appState{}).optionalAuth(next)
	req := httptest.NewRequest("GET", "/health", nil)
	req.RemoteAddr = "10.1.2.3:1234"
	rec := httptest.NewRecorder()
	pub(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("public health = %d", rec.Code)
	}
	// Opt-in with a token: remote without token = 401.
	prot := (&appState{healthAuth: true, authToken: "s3cr3t"}).optionalAuth(next)
	rec2 := httptest.NewRecorder()
	prot(rec2, req)
	if rec2.Code != http.StatusUnauthorized {
		t.Errorf("protected health = %d, want 401", rec2.Code)
	}
	// Valid token passes.
	req2 := httptest.NewRequest("GET", "/health", nil)
	req2.RemoteAddr = "10.1.2.3:1234"
	req2.Header.Set("Authorization", "Bearer s3cr3t")
	rec3 := httptest.NewRecorder()
	prot(rec3, req2)
	if rec3.Code != http.StatusOK {
		t.Errorf("protected health valid token = %d, want 200", rec3.Code)
	}
}

func TestHealthzAliasPayload(t *testing.T) {
	// /healthz shares the /health handler and the same optionalAuth policy.
	pub := (&appState{}).optionalAuth(http.HandlerFunc(healthHandler))
	rec := httptest.NewRecorder()
	pub(rec, httptest.NewRequest("GET", "/healthz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("public /healthz = %d, want 200", rec.Code)
	}
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("healthz body not JSON: %v (%s)", err, rec.Body.String())
	}
	if body["status"] != "ok" {
		t.Errorf("healthz status = %q, want ok", body["status"])
	}
}

func TestMetricsHandlerDirectRoute(t *testing.T) {
	// /metrics is a direct route with the same optionalAuth policy as /healthz.
	metrics.Default.IncCounter("openobserve_mcp_tool_calls_total",
		map[string]string{"tool": "test_tool", "status": "ok"})
	pub := (&appState{}).optionalAuth(http.HandlerFunc(metricsHandler))
	rec := httptest.NewRecorder()
	pub(rec, httptest.NewRequest("GET", "/metrics", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("public /metrics = %d, want 200", rec.Code)
	}
	if got := rec.Header().Get("Content-Type"); got != metrics.ContentType {
		t.Errorf("Content-Type = %q, want %q", got, metrics.ContentType)
	}
	if !strings.Contains(rec.Body.String(), "openobserve_mcp_tool_calls_total") {
		t.Errorf("metrics body missing series: %s", rec.Body.String())
	}
}

func TestValidateToolArgs(t *testing.T) {
	s := &appState{argTypes: map[string]map[string]string{
		"search_logs": {"sql": "string"},
	}}
	if reason := s.validateToolArgs("search_logs", url.Values{"sql": {"SELECT 1"}}); reason != "" {
		t.Errorf("valid tool rejected: %s", reason)
	}
	if reason := s.validateToolArgs("nonexistent", url.Values{}); reason != "unknown tool" {
		t.Errorf("unknown tool reason = %q", reason)
	}
	// Too many arguments.
	many := url.Values{}
	for i := 0; i < maxToolArgs+1; i++ {
		many[fmt.Sprintf("k%d", i)] = []string{"v"}
	}
	if reason := s.validateToolArgs("search_logs", many); reason != "too many arguments" {
		t.Errorf("many args reason = %q", reason)
	}
	// Oversized value.
	big := url.Values{"sql": {strings.Repeat("x", maxArgValBytes+1)}}
	if reason := s.validateToolArgs("search_logs", big); reason != "argument value too long" {
		t.Errorf("big value reason = %q", reason)
	}
	// Oversized key.
	bigKey := url.Values{strings.Repeat("k", maxArgKeyBytes+1): {"v"}}
	if reason := s.validateToolArgs("search_logs", bigKey); reason != "argument name too long" {
		t.Errorf("big key reason = %q", reason)
	}
}

func TestNewHTTPServerTimeouts(t *testing.T) {
	srv := newHTTPServer("127.0.0.1:0", http.NewServeMux())
	if srv.ReadHeaderTimeout != 10*time.Second {
		t.Errorf("ReadHeaderTimeout = %v", srv.ReadHeaderTimeout)
	}
	if srv.ReadTimeout <= 0 || srv.WriteTimeout <= 0 || srv.IdleTimeout <= 0 {
		t.Errorf("missing timeouts: read=%v write=%v idle=%v", srv.ReadTimeout, srv.WriteTimeout, srv.IdleTimeout)
	}
	if srv.MaxHeaderBytes <= 0 {
		t.Errorf("MaxHeaderBytes = %d", srv.MaxHeaderBytes)
	}
}

func TestRequestMetaMiddleware(t *testing.T) {
	var got audit.Info
	h := requestMetaMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = audit.InfoFromContext(r.Context())
		if r.Header.Get("X-Request-Id") == "" {
			t.Error("request header X-Request-Id not set")
		}
		w.WriteHeader(http.StatusOK)
	}))
	req := httptest.NewRequest("POST", "/mcp", nil)
	req.RemoteAddr = "192.0.2.20:4444"
	req.Header.Set("Mcp-Session-Id", "sess-9")
	req.Header.Set("User-Agent", "test-client")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if got.Transport != "http" || got.RemoteAddr != "192.0.2.20:4444" ||
		got.SessionID != "sess-9" || got.UserAgent != "test-client" || got.RequestID == "" {
		t.Fatalf("audit info = %+v", got)
	}
	if rec.Header().Get("X-Request-Id") != got.RequestID {
		t.Errorf("response X-Request-Id = %q, want %q", rec.Header().Get("X-Request-Id"), got.RequestID)
	}
}

func TestAccessLogMiddlewareJSON(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	h := accessLogMiddleware(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte("hello"))
		}),
		func(r *http.Request) string { return r.URL.Path },
		logger,
	)
	req := httptest.NewRequest("POST", "/mcp", nil)
	req.RemoteAddr = "192.0.2.30:5555"
	req.Header.Set("X-Forwarded-For", "203.0.113.7, 10.0.0.1")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	var entry map[string]any
	if err := json.Unmarshal(buf.Bytes(), &entry); err != nil {
		t.Fatalf("access log not JSON: %v (%s)", err, buf.String())
	}
	if entry["msg"] != "http_request" || entry["route"] != "/mcp" || entry["method"] != "POST" {
		t.Errorf("unexpected log entry: %v", entry)
	}
	if entry["status"] != float64(http.StatusCreated) || entry["bytes"] != float64(len("hello")) {
		t.Errorf("status/bytes = %v/%v", entry["status"], entry["bytes"])
	}
	if entry["remote_addr"] != "203.0.113.7" {
		t.Errorf("remote_addr = %v, want X-Forwarded-For first hop", entry["remote_addr"])
	}
	if _, ok := entry["duration_ms"].(float64); !ok {
		t.Errorf("duration_ms missing: %v", entry)
	}
}

func TestAccessLogHealthAtDebug(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo}))
	h := accessLogMiddleware(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}),
		func(r *http.Request) string { return "/health" },
		logger,
	)
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/health", nil))
	if buf.Len() != 0 {
		t.Errorf("health probe should be logged at debug only, got: %s", buf.String())
	}
}

func TestAccessLogPreservesFlusherAndController(t *testing.T) {
	h := accessLogMiddleware(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			f, ok := w.(http.Flusher)
			if !ok {
				t.Error("ResponseWriter does not implement http.Flusher through access log wrapper")
			} else {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte("chunk"))
				f.Flush()
			}
			// ResponseController must be able to reach the underlying writer
			// through the wrapper (needed for SSE write-deadline clearing).
			if err := http.NewResponseController(w).SetWriteDeadline(time.Time{}); err != nil {
				t.Logf("SetWriteDeadline through wrapper: %v", err)
			}
		}),
		func(r *http.Request) string { return "/stream/tools" },
		slog.New(slog.NewJSONHandler(&bytes.Buffer{}, nil)),
	)
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/stream/tools/search_logs", nil))
}
