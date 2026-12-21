// Package audit emits structured tool-call audit records as JSON lines and
// carries per-request metadata (transport, remote address, request id,
// session id) through the context.
//
// Sink selection (configured once via Init):
//
//	OO_AUDIT_LOG_FILE=/var/log/openobserve-mcp/audit.jsonl  append-only file (0600)
//	unset                                                    stderr JSON lines
//
// Audit records are always JSONL regardless of OO_LOG_FORMAT and are never
// filtered by OO_LOG_LEVEL: every tool invocation produces exactly one line.
package audit

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/user"
	"strings"
	"sync"
	"time"

	"github.com/charlesqing/openobserve-mcp-server/internal/config"
	"unicode/utf8"

	"github.com/charlesqing/openobserve-mcp-server/internal/version"
)

const (
	// maxArgStringBytes caps any single argument value in the audit record.
	maxArgStringBytes = 512
	// maxArgsJSONBytes caps the serialized arguments object; larger payloads
	// are replaced by a size marker so a giant SQL query cannot bloat the log.
	maxArgsJSONBytes = 4096
)

// Info is per-request metadata attached to the context by transports (HTTP
// middleware) or derived from headers (Streamable HTTP tool calls).
type Info struct {
	Transport  string
	RemoteAddr string
	RequestID  string
	SessionID  string
	UserAgent  string
	User       string
}

type ctxKey struct{}

// WithInfo returns a context carrying request metadata.
func WithInfo(ctx context.Context, info Info) context.Context {
	return context.WithValue(ctx, ctxKey{}, info)
}

// InfoFromContext extracts request metadata previously attached with WithInfo.
func InfoFromContext(ctx context.Context) Info {
	if v, ok := ctx.Value(ctxKey{}).(Info); ok {
		return v
	}
	return Info{}
}

// NewRequestID returns a short random correlation id (16 hex chars).
func NewRequestID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%x", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}

// InfoFromHeaders extracts audit metadata from HTTP headers. It is used for
// MCP tool calls over Streamable HTTP, where the SDK exposes the HTTP headers
// on CallToolRequest.Extra rather than the original request context.
func InfoFromHeaders(h http.Header) Info {
	if h == nil {
		return Info{}
	}
	remote := strings.TrimSpace(h.Get("X-Forwarded-For"))
	if i := strings.IndexByte(remote, ','); i >= 0 {
		remote = strings.TrimSpace(remote[:i])
	}
	if remote == "" {
		remote = strings.TrimSpace(h.Get("X-Real-IP"))
	}
	return Info{
		Transport:  "http",
		RemoteAddr: remote,
		RequestID:  h.Get("X-Request-Id"),
		SessionID:  h.Get("Mcp-Session-Id"),
		UserAgent:  h.Get("User-Agent"),
	}
}

const auditQueueSize = 1024

var (
	mu       sync.Mutex
	out      *os.File // nil → stderr
	userName string
	queue    chan []byte
	queueWG  sync.WaitGroup
)

// Init configures the audit sink and the local OS user recorded for stdio
// calls. It only fails when OO_AUDIT_LOG_FILE is set but cannot be opened;
// callers should warn and continue (audit then falls back to stderr).
func Init() error {
	if u, err := user.Current(); err == nil {
		userName = u.Username
	}
	path := config.LookupEnv("OO_AUDIT_LOG_FILE")
	if path == "" {
		return nil
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("open audit log file %q: %w", path, err)
	}
	mu.Lock()
	if out != nil {
		_ = out.Close()
	}
	out = f
	mu.Unlock()
	startWriter()
	return nil
}

// startWriter launches the background writer if one is not running. It is
// called by Init each time the sink is configured, so repeated Init/Close
// cycles (tests, config reload) always get a live writer.
func startWriter() {
	mu.Lock()
	defer mu.Unlock()
	if queue != nil {
		return
	}
	q := make(chan []byte, auditQueueSize)
	queue = q
	queueWG.Add(1)
	go func() {
		defer queueWG.Done()
		// Range over the captured channel, not the global. Close() sets the
		// global queue to nil before closing q; ranging over the global would
		// then block forever on a nil channel, deadlocking queueWG.Wait().
		for line := range q {
			writeLineSync(line)
		}
	}()
}

func writeLineSync(line []byte) {
	mu.Lock()
	defer mu.Unlock()
	if out != nil {
		if _, err := out.Write(line); err == nil {
			return
		}
	}
	_, _ = os.Stderr.Write(line)
}

// Close drains queued records then releases the audit file. It is called on
// graceful shutdown so the async writer cannot lose the final lines.
func Close() {
	mu.Lock()
	q := queue
	queue = nil
	if q != nil {
		close(q) // serialized with every writeLine enqueue under mu
	}
	mu.Unlock()
	if q != nil {
		queueWG.Wait()
	}
	mu.Lock()
	defer mu.Unlock()
	if out != nil {
		_ = out.Close()
		out = nil
	}
}

// writeLine enqueues one complete JSON line. The background writer performs
// the actual syscall, so tool calls never block on disk I/O. If the queue is
// full (pathological burst), fall back to a synchronous write rather than
// dropping the audit record. Holding mu across the non-blocking send makes
// it mutually exclusive with Close's close(queue).
func writeLine(line []byte) {
	mu.Lock()
	q := queue
	if q == nil {
		mu.Unlock()
		writeLineSync(line)
		return
	}
	select {
	case q <- line:
		mu.Unlock()
	default:
		mu.Unlock()
		writeLineSync(line)
	}
}

type callKey struct{}

// Call captures one tool invocation until End is called.
type Call struct {
	tool  string
	args  map[string]any
	info  Info
	start time.Time

	mu       sync.Mutex
	resolved []string
	ended    bool
}

// Begin starts an audit record for a tool invocation. Metadata is taken from
// ctx and completed from headers (Streamable HTTP exposes request headers on
// CallToolRequest.Extra). The returned context carries the *Call so helpers
// can record the organizations actually queried.
func Begin(ctx context.Context, tool string, params any, headers http.Header) (context.Context, *Call) {
	info := InfoFromContext(ctx)
	if hdr := InfoFromHeaders(headers); hdr.Transport != "" {
		if info.Transport == "" {
			info.Transport = hdr.Transport
		}
		if info.RemoteAddr == "" {
			info.RemoteAddr = hdr.RemoteAddr
		}
		if info.RequestID == "" {
			info.RequestID = hdr.RequestID
		}
		if info.SessionID == "" {
			info.SessionID = hdr.SessionID
		}
		if info.UserAgent == "" {
			info.UserAgent = hdr.UserAgent
		}
	}
	if info.Transport == "" {
		info.Transport = "stdio"
	}
	if info.User == "" {
		info.User = userName
	}
	c := &Call{
		tool:  tool,
		args:  ArgsFrom(params),
		info:  info,
		start: time.Now(),
	}
	return context.WithValue(ctx, callKey{}, c), c
}

// FromContext returns the active Call, or nil outside a tool invocation.
func FromContext(ctx context.Context) *Call {
	if c, ok := ctx.Value(callKey{}).(*Call); ok {
		return c
	}
	return nil
}

// AddResolvedOrg records the single organization a tool actually queried
// (after defaulting resolved an empty org_id).
func AddResolvedOrg(ctx context.Context, org string) {
	c := FromContext(ctx)
	if c == nil || org == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, existing := range c.resolved {
		if existing == org {
			return
		}
	}
	c.resolved = append(c.resolved, org)
}

// SetResolvedOrgs records the full list of organizations an aggregate tool
// fanned out to, preserving order.
func SetResolvedOrgs(ctx context.Context, ids []string) {
	c := FromContext(ctx)
	if c == nil || len(ids) == 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.resolved = append([]string(nil), ids...)
}

type record struct {
	TS           string         `json:"ts"`
	Event        string         `json:"event"`
	Tool         string         `json:"tool"`
	Status       string         `json:"status"`
	DurationMS   float64        `json:"duration_ms"`
	ResolvedOrgs []string       `json:"resolved_orgs,omitempty"`
	Args         map[string]any `json:"args,omitempty"`
	Transport    string         `json:"transport,omitempty"`
	RemoteAddr   string         `json:"remote_addr,omitempty"`
	RequestID    string         `json:"request_id,omitempty"`
	SessionID    string         `json:"session_id,omitempty"`
	UserAgent    string         `json:"user_agent,omitempty"`
	User         string         `json:"user,omitempty"`
	Error        string         `json:"error,omitempty"`
	Version      string         `json:"version"`
}

// End finalizes the record and writes one JSON line. status is "ok" or
// "error"; errMsg is only included for errors. Calling End twice is a no-op.
func (c *Call) End(status, errMsg string) {
	c.mu.Lock()
	if c.ended {
		c.mu.Unlock()
		return
	}
	c.ended = true
	resolved := append([]string(nil), c.resolved...)
	c.mu.Unlock()

	rec := record{
		TS:           time.Now().Format(time.RFC3339Nano),
		Event:        "tool_call",
		Tool:         c.tool,
		Status:       status,
		DurationMS:   float64(time.Since(c.start).Microseconds()) / 1000,
		ResolvedOrgs: resolved,
		Args:         c.args,
		Transport:    c.info.Transport,
		RemoteAddr:   c.info.RemoteAddr,
		RequestID:    c.info.RequestID,
		SessionID:    c.info.SessionID,
		UserAgent:    c.info.UserAgent,
		User:         c.info.User,
		Error:        errMsg,
		Version:      version.String(),
	}
	line, err := json.Marshal(rec)
	if err != nil {
		return
	}
	writeLine(append(line, '\n'))
}

// ArgsFrom serializes tool input parameters into a sanitized map: string
// values are truncated to maxArgStringBytes and an oversized object is
// replaced with a size marker.
func ArgsFrom(params any) map[string]any {
	raw, err := json.Marshal(params)
	if err != nil {
		return map[string]any{"_marshal_error": err.Error()}
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil || m == nil {
		return map[string]any{}
	}
	for k, v := range m {
		if s, ok := v.(string); ok && len(s) > maxArgStringBytes {
			m[k] = truncateUTF8(s, maxArgStringBytes) +
				fmt.Sprintf("...(truncated, %d bytes)", len(s))
		}
	}
	if b, err := json.Marshal(m); err == nil && len(b) > maxArgsJSONBytes {
		return map[string]any{"_truncated": true, "_bytes": len(b)}
	}
	return m
}

// truncateUTF8 cuts s to at most n bytes without splitting a rune.
func truncateUTF8(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
