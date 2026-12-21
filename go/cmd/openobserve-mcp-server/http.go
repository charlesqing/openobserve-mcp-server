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
	"os"
	"os/signal"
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

	shutdownGrace = 30 * time.Second
	probeTimeout  = 5 * time.Second
)

type appState struct {
	server      *mcp.Server
	provider    *tools.Provider
	authToken   string
	allowUnauth bool
	healthAuth  bool
}

// normalizeMetricsRoute bounds the path label cardinality: any request path
// outside the known routes (scanner noise, typos, random URLs) collapses to
// "/other" so it cannot grow the metrics maps without limit.
func normalizeMetricsRoute(path string, known map[string]bool) string {
	if known[path] {
		return path
	}
	return "/other"
}

// runHTTP runs the Streamable HTTP transport. args are the arguments after
// the "http" subcommand (may be empty).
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

	state := buildState()
	defer audit.Close()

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
	// /healthz is the canonical health probe route (Zabbix template convention).
	mux.HandleFunc("/healthz", state.optionalAuth(healthHandler))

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
		*path: true, "/healthz": true, "/metrics": true,
	}
	routeOf := func(r *http.Request) string {
		return normalizeMetricsRoute(r.URL.Path, knownRoutes)
	}

	// Handler chain (outermost first): access log → request metadata →
	// metrics → gzip → mux. Request metadata injects the correlation id and
	// audit Info into the context so audit records can be tied back to the
	// HTTP request that triggered them. gzip only wraps the MCP tool path:
	// health probes and metrics stay uncompressed for probe compatibility.
	var rootHandler http.Handler = gzipMiddleware(func(r *http.Request) bool {
		return r.URL.Path == *path
	}, mux)
	if metricsEnabled {
		inner := rootHandler
		rootHandler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			metrics.Default.Middleware(routeOf(r), inner).ServeHTTP(w, r)
		})
	}
	rootHandler = requestMetaMiddleware(rootHandler)
	rootHandler = accessLogMiddleware(rootHandler, routeOf, slog.Default())
	srv := newHTTPServer(addr, rootHandler)

	// P0: graceful shutdown so in-flight tool calls finish.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.ListenAndServe() }()

	select {
	case err := <-serveErr:
		if err != nil && err != http.ErrServerClosed {
			slog.Error("http server failed", "err", err)
			// os.Exit skips defers; flush the audit sink before dying.
			audit.Close()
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
// because Streamable HTTP responses can stream SSE via ResponseController.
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
		if route == "/healthz" || route == "/metrics" {
			logger.Debug("http_request", attrs...)
		} else {
			logger.Info("http_request", attrs...)
		}
	})
}

func buildState() *appState {
	server, provider, _ := tools.CreateServer()
	return &appState{
		server:   server,
		provider: provider,
		// authToken / allowUnauth / healthAuth are set by runHTTP right after
		// buildState returns (single source of truth, no duplicate env reads).
	}
}

func healthHandler(w http.ResponseWriter, r *http.Request) {
	// Minimal surface: no version/build details exposed to unauthenticated callers.
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
}

// metricsHandler renders the Prometheus text exposition. It is registered as a
// direct route with the same optionalAuth policy as /healthz.
func metricsHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", metrics.ContentType)
	_, _ = io.WriteString(w, metrics.Default.Render())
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
				"route", r.URL.Path,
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
