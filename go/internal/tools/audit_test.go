package tools

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charlesqing/openobserve-mcp-server/internal/audit"
	"github.com/charlesqing/openobserve-mcp-server/internal/client"
	"github.com/charlesqing/openobserve-mcp-server/internal/config"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func newAuditTestClient(t *testing.T) *client.Client {
	t.Helper()
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/organizations" {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]any{{"name": "alpha"}, {"name": "beta"}},
			})
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(backend.Close)
	return client.New(&config.Config{
		BaseURL:        backend.URL,
		AuthMode:       "basic",
		Username:       "user",
		Password:       "pass",
		TimeoutSeconds: 5,
		VerifySSL:      false,
	})
}

func readAuditLines(t *testing.T, path string) []map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read audit file: %v", err)
	}
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if line == "" {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("audit line not JSON: %v (%s)", err, line)
		}
		out = append(out, rec)
	}
	return out
}

func TestAuditRecordsResolvedOrgs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	t.Setenv("OO_AUDIT_LOG_FILE", path)
	if err := audit.Init(); err != nil {
		t.Fatalf("audit.Init: %v", err)
	}
	t.Cleanup(audit.Close)

	c := newAuditTestClient(t)

	// Aggregate call: all_orgs=true resolves the live org list and records it.
	ctx1, call1 := audit.Begin(context.Background(), "list_streams_aggregate",
		map[string]any{"all_orgs": true}, nil)
	ids, err := resolveTargetOrgs(ctx1, c, "", true)
	if err != nil {
		t.Fatalf("resolveTargetOrgs(all_orgs): %v", err)
	}
	if len(ids) != 2 {
		t.Fatalf("expected 2 orgs, got %v", ids)
	}
	call1.End("ok", "")

	// Single-org call: explicit org_id is recorded via AddResolvedOrg.
	ctx2, call2 := audit.Begin(context.Background(), "search_logs",
		map[string]any{"org_id": "gamma", "sql": "SELECT 1"}, nil)
	org, err := resolveOrg(ctx2, c, "gamma")
	if err != nil {
		t.Fatalf("resolveOrg: %v", err)
	}
	call2.End("ok", "")

	// End() enqueues to the async writer; Close() drains the queue so the
	// records are on disk before the assertion reads them.
	audit.Close()

	recs := readAuditLines(t, path)
	if len(recs) != 2 {
		t.Fatalf("expected 2 audit records, got %d", len(recs))
	}

	agg := recs[0]
	or, _ := agg["resolved_orgs"].([]any)
	if len(or) != 2 || or[0] != "alpha" || or[1] != "beta" {
		t.Errorf("aggregate resolved_orgs = %#v, want [alpha beta]", agg["resolved_orgs"])
	}
	if agg["tool"] != "list_streams_aggregate" || agg["transport"] != "stdio" {
		t.Errorf("aggregate record = %v", agg)
	}

	single := recs[1]
	sor, _ := single["resolved_orgs"].([]any)
	if len(sor) != 1 || sor[0] != org || org != "gamma" {
		t.Errorf("single resolved_orgs = %#v (org %q), want [gamma]", single["resolved_orgs"], org)
	}
	args, _ := single["args"].(map[string]any)
	if args["sql"] != "SELECT 1" || args["org_id"] != "gamma" {
		t.Errorf("single args = %#v", args)
	}
}

func TestRegistryCallKeepsCallerContext(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	t.Setenv("OO_AUDIT_LOG_FILE", path)
	if err := audit.Init(); err != nil {
		t.Fatalf("audit.Init: %v", err)
	}
	t.Cleanup(audit.Close)

	c := newAuditTestClient(t)
	provider := NewProvider(func() (*client.Client, error) { return c, nil })
	server := mcp.NewServer(&mcp.Implementation{Name: "registry-test", Version: "0.0.0"}, nil)
	registry := NewRegistry()
	Register(server, provider, registry)

	// In-process Registry.Call passes its request context directly to the
	// tool handler; audit metadata must survive (the SDK's in-memory session
	// would report it as stdio without a request id).
	ctx := audit.WithInfo(context.Background(), audit.Info{
		Transport:  "http",
		RemoteAddr: "192.0.2.44:1234",
		RequestID:  "sse-req-1",
	})
	res, err := registry.Call(ctx, "list_organizations", map[string]any{"include_raw": true})
	if err != nil {
		t.Fatalf("registry.Call: %v", err)
	}
	if res["count"] != 2 {
		t.Fatalf("count = %#v, want 2", res["count"])
	}
	if _, ok := res["raw"]; !ok {
		t.Fatalf("include_raw not honored: %#v", res)
	}

	if _, err := registry.Call(ctx, "no_such_tool", nil); err == nil {
		t.Fatal("unknown tool must fail")
	}

	// Drain the async writer before reading the sink.
	audit.Close()

	recs := readAuditLines(t, path)
	if len(recs) != 1 {
		t.Fatalf("expected 1 audit record, got %d", len(recs))
	}
	rec := recs[0]
	if rec["transport"] != "http" || rec["remote_addr"] != "192.0.2.44:1234" || rec["request_id"] != "sse-req-1" {
		t.Errorf("audit metadata lost: %v", rec)
	}
	if rec["tool"] != "list_organizations" || rec["status"] != "ok" {
		t.Errorf("audit record = %v", rec)
	}
}
