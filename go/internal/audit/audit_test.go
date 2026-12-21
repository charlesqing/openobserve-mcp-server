package audit

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"
)

func TestArgsFromTruncatesLongStrings(t *testing.T) {
	long := strings.Repeat("x", maxArgStringBytes+100)
	m := ArgsFrom(struct {
		SQL string `json:"sql"`
		Org string `json:"org_id,omitempty"`
	}{SQL: long, Org: "system"})

	s, ok := m["sql"].(string)
	if !ok {
		t.Fatalf("sql arg missing or wrong type: %#v", m["sql"])
	}
	if !strings.HasPrefix(s, long[:maxArgStringBytes]) {
		t.Fatalf("sql prefix not preserved: %.40q", s)
	}
	if !strings.Contains(s, "truncated") {
		t.Fatalf("truncation marker missing: %.60q", s)
	}
	if m["org_id"] != "system" {
		t.Fatalf("short arg changed: %#v", m["org_id"])
	}
}

func TestArgsFromUTF8Safe(t *testing.T) {
	long := strings.Repeat("中", 400) // 1200 bytes
	m := ArgsFrom(map[string]any{"sql": long})
	s, _ := m["sql"].(string)
	if !utf8.ValidString(s) {
		t.Fatal("truncated value is not valid UTF-8")
	}
}

func TestArgsFromOversizedMarker(t *testing.T) {
	big := map[string]any{}
	for i := 0; i < 12; i++ {
		big[string(rune('a'+i))] = strings.Repeat("y", 500)
	}
	m := ArgsFrom(big)
	if m["_truncated"] != true {
		t.Fatalf("expected size marker for oversized args, got keys=%v", len(m))
	}
	if _, ok := m["_bytes"].(int); !ok {
		t.Fatalf("missing _bytes marker: %#v", m["_bytes"])
	}
}

func TestBeginEndWritesAuditLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	t.Setenv("OO_AUDIT_LOG_FILE", path)
	if err := Init(); err != nil {
		t.Fatalf("Init: %v", err)
	}
	t.Cleanup(Close)

	ctx := WithInfo(context.Background(), Info{
		Transport:  "http",
		RemoteAddr: "192.0.2.10:5555",
		RequestID:  "req-123",
	})
	ctx, call := Begin(ctx, "search_logs", map[string]any{"sql": "SELECT 1", "org_id": "system"}, nil)
	AddResolvedOrg(ctx, "system")
	call.End("ok", "")
	call.End("error", "duplicate End must be ignored")

	// End() enqueues to the async writer; Close() drains the queue before the
	// file is read, so the assertion is deterministic regardless of scheduling.
	Close()

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read audit file: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 1 {
		t.Fatalf("expected exactly 1 audit line, got %d: %q", len(lines), string(data))
	}
	var rec map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &rec); err != nil {
		t.Fatalf("audit line is not JSON: %v (%s)", err, lines[0])
	}
	checks := map[string]any{
		"event":       "tool_call",
		"tool":        "search_logs",
		"status":      "ok",
		"transport":   "http",
		"remote_addr": "192.0.2.10:5555",
		"request_id":  "req-123",
	}
	for k, want := range checks {
		if got, ok := rec[k].(string); !ok || got != want {
			t.Errorf("record[%q] = %#v, want %q", k, rec[k], want)
		}
	}
	if rec["version"] == "" || rec["ts"] == "" {
		t.Errorf("missing version/ts: %v", rec)
	}
	if _, ok := rec["duration_ms"].(float64); !ok {
		t.Errorf("duration_ms missing or non-numeric: %#v", rec["duration_ms"])
	}
	or, _ := rec["resolved_orgs"].([]any)
	if len(or) != 1 || or[0] != "system" {
		t.Errorf("resolved_orgs = %#v, want [system]", rec["resolved_orgs"])
	}
	args, _ := rec["args"].(map[string]any)
	if args["sql"] != "SELECT 1" {
		t.Errorf("args.sql = %#v", args["sql"])
	}
	if _, hasErr := rec["error"]; hasErr {
		t.Errorf("ok record must not carry error: %#v", rec["error"])
	}
}

func TestBeginMergesHeaderInfo(t *testing.T) {
	headers := http.Header{}
	headers.Set("X-Request-Id", "hdr-id")
	headers.Set("Mcp-Session-Id", "sess-1")
	headers.Set("User-Agent", "mcp-client/1.0")
	headers.Set("X-Forwarded-For", "203.0.113.9, 10.0.0.1")

	// No context metadata: everything comes from headers.
	_, call := Begin(context.Background(), "list_organizations", struct{}{}, headers)
	info := call.info
	if info.Transport != "http" || info.RemoteAddr != "203.0.113.9" ||
		info.RequestID != "hdr-id" || info.SessionID != "sess-1" ||
		info.UserAgent != "mcp-client/1.0" {
		t.Fatalf("header-derived info = %+v", info)
	}

	// Context metadata wins over headers when both are present.
	ctx := WithInfo(context.Background(), Info{Transport: "http", RequestID: "ctx-id", RemoteAddr: "198.51.100.7:9999"})
	_, call2 := Begin(ctx, "search_logs", struct{}{}, headers)
	info2 := call2.info
	if info2.RequestID != "ctx-id" || info2.RemoteAddr != "198.51.100.7:9999" || info2.SessionID != "sess-1" {
		t.Fatalf("merged info = %+v", info2)
	}
}

func TestBeginDefaultsToStdio(t *testing.T) {
	_, call := Begin(context.Background(), "list_organizations", struct{}{}, nil)
	if call.info.Transport != "stdio" {
		t.Fatalf("transport = %q, want stdio", call.info.Transport)
	}
}

func TestSetResolvedOrgsAndFromContext(t *testing.T) {
	if c := FromContext(context.Background()); c != nil {
		t.Fatal("FromContext outside Begin must be nil")
	}
	ctx, call := Begin(context.Background(), "search_logs_aggregate", struct{}{}, nil)
	SetResolvedOrgs(ctx, []string{"alpha", "beta"})
	call.mu.Lock()
	got := append([]string(nil), call.resolved...)
	call.mu.Unlock()
	if len(got) != 2 || got[0] != "alpha" || got[1] != "beta" {
		t.Fatalf("resolved = %v", got)
	}
}

func TestAsyncWriterNoLossUnderConcurrency(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	t.Setenv("OO_AUDIT_LOG_FILE", path)
	if err := Init(); err != nil {
		t.Fatalf("Init: %v", err)
	}
	const n = 200
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			writeLine([]byte(`{"tool":"probe"}` + "\n"))
		}()
	}
	wg.Wait()
	Close() // drains the queue
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := 0
	for _, line := range bytes.Split(b, []byte("\n")) {
		if len(line) > 0 {
			lines++
		}
	}
	if lines != n {
		t.Errorf("expected %d audit lines, got %d", n, lines)
	}
}
