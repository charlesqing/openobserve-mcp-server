// http.go implements the "http" subcommand of openobserve-mcp-server: it
// serves the OpenObserve MCP server over Streamable HTTP.
package main

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/charlesqing/openobserve-mcp-server/internal/audit"
	"github.com/charlesqing/openobserve-mcp-server/internal/metrics"
	"github.com/charlesqing/openobserve-mcp-server/internal/tools"
	"github.com/charlesqing/openobserve-mcp-server/internal/version"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	defaultHost = "127.0.0.1"
	defaultPort = 8000

	// SSE tool endpoint bounds (P1 hardening).
	maxToolArgs    = 64
	maxArgKeyBytes = 128
	maxArgValBytes = 64 << 10 // 64 KiB accommodates complex SQL
	shutdownGrace  = 30 * time.Second
	probeTimeout   = 5 * time.Second
)

type appState struct {
	server      *mcp.Server
	provider    *tools.Provider
	registry    *tools.Registry
	caller      *mcp.ClientSession
	argTypes    map[string]map[string]string // tool -> argument -> JSON schema type
	authToken   string
	allowUnauth bool
	healthAuth  bool
}

// runHTTP runs the Streamable HTTP transport. args are the arguments after
// the "http" subcommand (may be empty).
// normalizeMetricsRoute bounds the path label cardinality: any request path
// outside the known routes (scanner noise, typos, random URLs) collapses to
// "/other" so it cannot grow the metrics maps without limit.
func normalizeMetricsRoute(path string, known map[string]bool) string {
	if strings.HasPrefix(path, "/stream/tools/") {
		return "/stream/tools"
	}
	if known[path] {
		return path
	}
	return "/other"
}

func runHTTP(args []string) {
	fs := flag.NewFlagSet("http", flag.ExitOnError)
	host := fs.String("host", envOr("OO_HTTP_HOST", defaultHost), "bind host")
	port := fs.Int("port", intEnvOr("OO_HTTP_PORT", defaultPort), "bind port")
	path := fs.String("path", envOr("OO_HTTP_MCP_PATH", "/mcp"), "MCP mount path")
	stateless := fs.Bool("stateless", envFlag("OO_HTTP_STATELESS"), "stateless sessions")
	showVersion := fs.Bool("version", false, "print version and exit")
	fs.Parse(args)
	if *showVersion {
		fmt.Println("openobserve-mcp-server", version.String())
		return
	}
	// ServeMux requires a rooted pattern; normalize so a value like
	// OO_HTTP_MCP_PATH=mcp does not panic at registration.
	if !strings.HasPrefix(*path, "/") {
		*path = "/" + *path
	}

	authToken := strings.TrimSpace(os.Getenv("OO_HTTP_AUTH_TOKEN"))
	allowUnauth := envFlag("OO_HTTP_ALLOW_UNAUTH")
	// Fail closed at startup: a non-loopback bind with no auth would expose
	// every tool on /mcp to the network. Refuse to start rather than serve naked.
	if err := validateBindSecurity(*host, authToken, allowUnauth); err != nil {
		slog.Error("refusing to start", "err", err)
		os.Exit(1)
	}
	if authToken == "" && !allowUnauth {
		slog.Warn("no OO_HTTP_AUTH_TOKEN configured: only direct loopback clients are accepted; proxy-forwarded requests are rejected")
	}

	state, err := buildState(*stateless)
	if err != nil {
		slog.Error("failed to initialise server", "err", err)
		os.Exit(1)
	}
	defer state.caller.Close()

	// Tool-level deadline override (default 120s, see tools.ToolTimeout).
	applyToolTimeoutOverride()
	// Best-effort startup probe, logged to stderr only. A failure must not
	// abort startup: the server may be launched before config is provisioned.
	probeCtx, probeCancel := context.WithTimeout(context.Background(), probeTimeout)
	orgs, probeErr := state.provider.Probe(probeCtx)
	probeCancel()
	if probeErr != nil {
		slog.Warn("startup probe failed: backend unreachable", "err", probeErr)
	} else {
		slog.Info("startup probe OK", "organizations", len(orgs))
	}
	state.authToken = authToken
	state.allowUnauth = allowUnauth
	state.healthAuth = envFlag("OO_HTTP_HEALTH_AUTH")

	mux := http.NewServeMux()
	handler := mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server {
		return state.server
	}, &mcp.StreamableHTTPOptions{Stateless: *stateless})
	// P0: every endpoint that can execute tools goes behind the same auth policy.
	mux.Handle(*path, state.authMiddleware(handler))
	mux.HandleFunc("/health", state.optionalAuth(healthHandler))
	// /healthz is a compatibility alias for the Zabbix template convention
	// (same payload as /health). Both routes share the optionalAuth policy.
	mux.HandleFunc("/healthz", state.optionalAuth(healthHandler))
	mux.HandleFunc("/stream/health", state.optionalAuth(sseHealthHandler))
	mux.Handle("/stream/tools/", state.authMiddleware(http.HandlerFunc(state.streamToolHandler)))

	// /metrics: Prometheus text exposition, off by default via
	// OO_HTTP_METRICS_OFF=true. Auth follows the health-endpoint policy so
	// remote scrapes can be protected with OO_HTTP_HEALTH_AUTH=true.
	metricsEnabled := !envFlag("OO_HTTP_METRICS_OFF")
	if metricsEnabled {
		// Same direct registration and optionalAuth policy as /healthz.
		mux.HandleFunc("/metrics", state.optionalAuth(metricsHandler))
	}

	addr := fmt.Sprintf("%s:%d", *host, *port)
	slog.Info("OpenObserve MCP HTTP server listening", "addr", addr, "mcp_path", *path)

	// Known routes for bounded metric/access-log labels. Anything outside
	// this set (scanner noise, typos) collapses to "/other".
	knownRoutes := map[string]bool{
		*path: true, "/health": true, "/healthz": true, "/stream/health": true,
		"/metrics": true, "/stream/tools": true,
	}
	routeOf := func(r *http.Request) string {
		return normalizeMetricsRoute(r.URL.Path, knownRoutes)
	}

	// Handler chain (outermost first): access log → request metadata →
	// metrics → mux. Request metadata injects the correlation id and audit
	// Info into the context so tool calls from /stream/tools can be tied
	// back to the HTTP request that triggered them.
	var rootHandler http.Handler = mux
	if metricsEnabled {
		inner := rootHandler
		rootHandler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			metrics.Default.Middleware(routeOf(r), inner).ServeHTTP(w, r)
		})
	}
	rootHandler = requestMetaMiddleware(rootHandler)
	rootHandler = accessLogMiddleware(rootHandler, routeOf, slog.Default())
	srv := newHTTPServer(addr, rootHandler)

	// P0: graceful shutdown so in-flight tool calls / SSE streams finish.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.ListenAndServe() }()

	select {
	case err := <-serveErr:
		if err != nil && err != http.ErrServerClosed {
			slog.Error("http server failed", "err", err)
			// os.Exit skips defers; flush the audit sink before dying.
			state.caller.Close()
			os.Exit(1)
		}
	case <-ctx.Done():
		slog.Info("shutting down gracefully", "grace", shutdownGrace.String())
		shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownGrace)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			slog.Error("graceful shutdown failed, forcing close", "err", err)
			_ = srv.Close()
		}
	}
}

// validateBindSecurity fails closed: binding beyond loopback with neither a
// token nor an explicit opt-out would expose all tools. Reject it at startup.
func validateBindSecurity(host, token string, allowUnauth bool) error {
	if allowUnauth || token != "" || isLoopbackHost(host) {
		return nil
	}
	return fmt.Errorf("non-loopback host %q requires OO_HTTP_AUTH_TOKEN (or OO_HTTP_ALLOW_UNAUTH=true for trusted networks)", host)
}

func isLoopbackHost(host string) bool {
	h := strings.TrimSpace(host)
	if h == "" || strings.EqualFold(h, "localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// newHTTPServer centralizes all timeouts. WriteTimeout is deliberately large
// because SSE handlers clear their write deadline via ResponseController.
func newHTTPServer(addr string, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       60 * time.Second,
		WriteTimeout:      5 * time.Minute,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    1 << 20, // 1 MiB
	}
}

// logRoute bounds the route label used in auth-denial logs: tool stream
// paths collapse to their prefix so an attacker cannot spray unique paths
// into the logs.
func logRoute(path string) string {
	if strings.HasPrefix(path, "/stream/tools/") {
		return "/stream/tools"
	}
	return path
}

// clientIP returns the best-effort caller address for logs and audit. When
// running behind a reverse proxy, X-Forwarded-For / X-Real-IP is preferred;
// otherwise the TCP peer address is used.
//
// Trust model: these headers are attacker-controllable, so the value is
// observability-only — authentication never depends on it, and unauthenticated
// proxied requests are already rejected by the forwarded-header 403 check.
func clientIP(r *http.Request) string {
	if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
		if i := strings.IndexByte(xff, ','); i >= 0 {
			xff = xff[:i]
		}
		if xff = strings.TrimSpace(xff); xff != "" {
			return xff
		}
	}
	if xri := strings.TrimSpace(r.Header.Get("X-Real-IP")); xri != "" {
		return xri
	}
	return r.RemoteAddr
}

// requestMetaMiddleware assigns a correlation id per request and attaches
// audit metadata (transport, client address, request/session id) to the
// context. The X-Request-Id header is also placed on the request so MCP
// tool calls over Streamable HTTP (whose context is created by the SDK, not
// derived from this request) can recover it via CallToolRequest.Extra.
func requestMetaMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := audit.NewRequestID()
		r.Header.Set("X-Request-Id", id)
		w.Header().Set("X-Request-Id", id)
		info := audit.Info{
			Transport:  "http",
			RemoteAddr: clientIP(r),
			RequestID:  id,
			SessionID:  r.Header.Get("Mcp-Session-Id"),
			UserAgent:  r.UserAgent(),
		}
		next.ServeHTTP(w, r.WithContext(audit.WithInfo(r.Context(), info)))
	})
}

// logRecorder captures status and response size for access logs. Flush and
// Unwrap keep SSE streaming and ResponseController deadlines working through
// the wrapper.
type logRecorder struct {
	http.ResponseWriter
	status      int
	bytes       int
	wroteHeader bool
}

func (r *logRecorder) WriteHeader(code int) {
	if r.wroteHeader {
		return
	}
	r.status = code
	r.wroteHeader = true
	r.ResponseWriter.WriteHeader(code)
}

func (r *logRecorder) Write(b []byte) (int, error) {
	if !r.wroteHeader {
		r.WriteHeader(http.StatusOK)
	}
	n, err := r.ResponseWriter.Write(b)
	r.bytes += n
	return n, err
}

func (r *logRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

func (r *logRecorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// accessLogMiddleware emits one structured log line per HTTP request:
// method, normalized route, status, duration_ms, bytes, client address,
// request_id and user agent. Health and metrics probes log at debug level so
// routine scraping does not flood the log; everything else logs at info.
func accessLogMiddleware(next http.Handler, routeOf func(*http.Request) string, logger *slog.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &logRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		route := routeOf(r)
		attrs := []any{
			"method", r.Method,
			"route", route,
			"status", rec.status,
			"duration_ms", float64(time.Since(start).Microseconds()) / 1000,
			"bytes", rec.bytes,
			"remote_addr", clientIP(r),
			"request_id", rec.Header().Get("X-Request-Id"),
			"user_agent", r.UserAgent(),
		}
		if route == "/health" || route == "/healthz" || route == "/metrics" {
			logger.Debug("http_request", attrs...)
		} else {
			logger.Info("http_request", attrs...)
		}
	})
}

func buildState(stateless bool) (*appState, error) {
	server, provider, registry := tools.CreateServer()
	// In-memory client session lets the plain-HTTP SSE endpoint invoke real tools.
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	// Start the server first: client.Connect performs an initialize round-trip
	// that needs the server peer already reading from its transport.
	go func() {
		_ = server.Run(context.Background(), serverTransport)
	}()
	clientImpl := &mcp.Implementation{Name: "openobserve-mcp-server-internal", Version: version.String()}
	clientSession, err := mcp.NewClient(clientImpl, nil).Connect(context.Background(), clientTransport, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create internal client session: %w", err)
	}
	// Cache each tool's argument types so the plain-HTTP SSE endpoint can coerce
	// query strings (always text) into the integer/float/bool types the tool
	// schemas require. Without this, numeric args fail schema validation.
	argTypes, err := discoverArgTypes(context.Background(), clientSession)
	if err != nil {
		return nil, fmt.Errorf("failed to discover tool schemas: %w", err)
	}
	return &appState{
		server:   server,
		provider: provider,
		registry: registry,
		caller:   clientSession,
		argTypes: argTypes,
		// authToken / allowUnauth / healthAuth are set by runHTTP right after
		// buildState returns (single source of truth, no duplicate env reads).
	}, nil
}

// schemaArgType resolves the JSON-schema type of a single property. It
// handles the shapes the SDK generates: a plain "type" string, a "type"
// array for nullable pointers (e.g. *int renders as ["null","integer"]),
// and anyOf/oneOf variants; the first non-null type wins. Returns "" when
// the type cannot be determined — the value then stays as-is and the SDK
// reports any mismatch.
func schemaArgType(prop map[string]any) string {
	firstNonNull := func(v any) string {
		if t, ok := v.(string); ok {
			return t
		}
		if arr, ok := v.([]any); ok {
			for _, item := range arr {
				if t, ok := item.(string); ok && t != "null" {
					return t
				}
			}
		}
		return ""
	}
	if t := firstNonNull(prop["type"]); t != "" {
		return t
	}
	for _, key := range []string{"anyOf", "oneOf"} {
		variants, ok := prop[key].([]any)
		if !ok {
			continue
		}
		for _, v := range variants {
			vm, ok := v.(map[string]any)
			if !ok {
				continue
			}
			if t := firstNonNull(vm["type"]); t != "" && t != "null" {
				return t
			}
		}
	}
	return ""
}

// discoverArgTypes reads each tool's inputSchema and returns argument types.
func discoverArgTypes(ctx context.Context, session *mcp.ClientSession) (map[string]map[string]string, error) {
	result, err := session.ListTools(ctx, nil)
	if err != nil {
		return nil, err
	}
	out := map[string]map[string]string{}
	for _, tool := range result.Tools {
		types := map[string]string{}
		schema, _ := tool.InputSchema.(map[string]any)
		props, _ := schema["properties"].(map[string]any)
		for name, raw := range props {
			if pm, ok := raw.(map[string]any); ok {
				if t := schemaArgType(pm); t != "" {
					types[name] = t
				}
			}
		}
		out[tool.Name] = types
	}
	return out, nil
}

// coerceArg converts a query-string value to the type declared by the tool
// schema. Conversion failures leave the value as-is so the SDK reports the
// validation error (never silently change semantics).
func coerceArg(value string, jsonType string) any {
	switch jsonType {
	case "integer":
		if n, err := strconv.ParseInt(value, 10, 64); err == nil {
			return n
		}
	case "number":
		if f, err := strconv.ParseFloat(value, 64); err == nil {
			return f
		}
	case "boolean":
		if b, err := strconv.ParseBool(value); err == nil {
			return b
		}
	}
	return value
}

func healthHandler(w http.ResponseWriter, r *http.Request) {
	// Minimal surface: no version/build details exposed to unauthenticated callers.
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
}

// metricsHandler renders the Prometheus text exposition. It is registered as a
// direct route with the same optionalAuth policy as /health and /healthz.
func metricsHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", metrics.ContentType)
	_, _ = io.WriteString(w, metrics.Default.Render())
}

func sseHealthHandler(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	// SSE is long-lived; the server's WriteTimeout must not cut it off.
	disableWriteTimeout(w)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	seq := 0
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
			seq++
			payload, _ := json.Marshal(map[string]any{"status": "ok", "seq": seq, "ts": time.Now().Unix()})
			fmt.Fprintf(w, "event: heartbeat\ndata: %s\n\n", payload)
			flusher.Flush()
		}
	}
}

// disableWriteTimeout opts a streaming response out of the server-level
// WriteTimeout. Best-effort: Request.Body/ResponseController are available on
// all supported Go versions; a failure just means the default timeout applies.
func disableWriteTimeout(w http.ResponseWriter) {
	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
}

// authMiddleware applies the S2 fail-closed policy to any protected handler,
// including the standard /mcp endpoint (which can invoke every tool).
func (s *appState) authMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if denied := s.authorize(r); denied != "" {
			status := http.StatusUnauthorized
			if denied == "forbidden" {
				status = http.StatusForbidden
			}
			slog.Warn("auth_denied",
				"route", logRoute(r.URL.Path),
				"reason", denied,
				"remote_addr", clientIP(r),
				"request_id", audit.InfoFromContext(r.Context()).RequestID,
				"user_agent", r.UserAgent())
			writeJSON(w, status, map[string]any{"error": denied})
			return
		}
		next.ServeHTTP(w, r)
	})
}

// optionalAuth leaves health probes public by default (OO_HTTP_HEALTH_AUTH
// opts into protecting them too). Same policy, reused for consistency.
func (s *appState) optionalAuth(next http.HandlerFunc) http.HandlerFunc {
	if !s.healthAuth {
		return next
	}
	return s.authMiddleware(next).ServeHTTP
}

// validateToolArgs enforces explicit bounds on the SSE demo endpoint: a
// tool-name allowlist (the registered tools) plus argument count/key/value caps.
// Returns "" when valid, otherwise a stable error message.
func (s *appState) validateToolArgs(toolName string, query url.Values) string {
	if _, known := s.argTypes[toolName]; !known || toolName == "" {
		return "unknown tool"
	}
	if len(query) > maxToolArgs {
		return "too many arguments"
	}
	for key, values := range query {
		if len(key) > maxArgKeyBytes {
			return "argument name too long"
		}
		for _, value := range values {
			if len(value) > maxArgValBytes {
				return "argument value too long"
			}
		}
	}
	return ""
}

// streamToolHandler invokes a tool over the in-process registry and streams
// the result as SSE. Running in-process (instead of through the internal MCP
// session) keeps the caller's context intact, so cancellation and audit
// metadata (request id, remote address) reach the tool handler.
// Authentication is enforced by authMiddleware before this runs.
func (s *appState) streamToolHandler(w http.ResponseWriter, r *http.Request) {
	toolName := strings.TrimPrefix(r.URL.Path, "/stream/tools/")
	query := r.URL.Query()
	if reason := s.validateToolArgs(toolName, query); reason != "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": reason})
		return
	}
	types := s.argTypes[toolName]
	args := map[string]any{}
	for k, v := range query {
		if _, known := types[k]; !known {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "unknown argument " + k})
			return
		}
		if len(v) > 0 {
			args[k] = coerceArg(v[0], types[k])
		}
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	disableWriteTimeout(w)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	writeSSE(w, flusher, "tool_start", map[string]any{"tool": toolName, "arguments": args})

	result, err := s.registry.Call(r.Context(), toolName, args)
	if err != nil {
		writeSSE(w, flusher, "tool_result", map[string]any{
			"isError": true,
			"content": []any{err.Error()},
		})
	} else {
		text, _ := json.Marshal(result)
		writeSSE(w, flusher, "tool_result", map[string]any{
			"isError":           false,
			"content":           []any{string(text)},
			"structuredContent": result,
		})
	}
	writeSSE(w, flusher, "tool_end", map[string]any{"tool": toolName})
}

func (s *appState) authorize(r *http.Request) string {
	if denied := authorizeRequest(s.authToken, s.allowUnauth, r.RemoteAddr, r.Header.Get("Authorization")); denied != "" {
		return denied
	}
	// A reverse proxy on the same host connects from a loopback address, so
	// without a token every proxied client would otherwise be trusted as
	// local. Refuse forwarded requests when no token is configured — this
	// makes the loopback-only default fail closed behind a proxy instead of
	// silently exposing every tool to the network.
	if s.authToken == "" && !s.allowUnauth && hasForwardedHeaders(r.Header) {
		return "forbidden"
	}
	return ""
}

// hasForwardedHeaders reports whether the request carries proxy forwarding
// headers (the signal that a reverse proxy, not a local MCP client, is the
// caller).
func hasForwardedHeaders(h http.Header) bool {
	return strings.TrimSpace(h.Get("X-Forwarded-For")) != "" ||
		strings.TrimSpace(h.Get("X-Real-IP")) != "" ||
		strings.TrimSpace(h.Get("Forwarded")) != ""
}

// authorizeRequest is the pure S2 policy: returns "", "unauthorized", or "forbidden".
func authorizeRequest(token string, allowUnauth bool, remoteAddr, authHeader string) string {
	if allowUnauth {
		return ""
	}
	if token != "" {
		scheme, supplied, _ := strings.Cut(authHeader, " ")
		if strings.EqualFold(scheme, "bearer") && tokenEqual(supplied, token) {
			return ""
		}
		return "unauthorized"
	}
	if isLoopback(remoteAddr) {
		return ""
	}
	return "forbidden"
}

// tokenEqual compares two bearer tokens in constant time. Both sides are
// first reduced to SHA-256 digests so the comparison cost and observable
// behavior never depend on the input lengths (subtle.ConstantTimeCompare
// returns early for length mismatches, which leaks the configured token's
// length to an attacker probing the endpoint).
func tokenEqual(supplied, configured string) bool {
	sup := sha256.Sum256([]byte(strings.TrimSpace(supplied)))
	cfg := sha256.Sum256([]byte(configured))
	return subtle.ConstantTimeCompare(sup[:], cfg[:]) == 1
}

func isLoopback(remote string) bool {
	host, _, err := net.SplitHostPort(remote)
	if err != nil {
		host = remote
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func writeSSE(w http.ResponseWriter, f http.Flusher, event string, data any) {
	payload, _ := json.Marshal(data)
	fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, payload)
	f.Flush()
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func envOr(name, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(name)); v != "" {
		return v
	}
	return fallback
}

func intEnvOr(name string, fallback int) int {
	v := strings.TrimSpace(os.Getenv(name))
	if v == "" {
		return fallback
	}
	var n int
	if _, err := fmt.Sscanf(v, "%d", &n); err != nil || n <= 0 {
		return fallback
	}
	return n
}

func envFlag(name string) bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv(name)))
	return v == "1" || v == "true" || v == "yes" || v == "on"
}
