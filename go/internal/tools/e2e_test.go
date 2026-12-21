package tools

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/charlesqing/openobserve-mcp-server/internal/client"
	"github.com/charlesqing/openobserve-mcp-server/internal/config"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// newE2EServer spins up a fake OpenObserve backend plus a live MCP server
// wired to it through the real client stack, over an in-memory transport.
func newE2EServer(t *testing.T) (cs *mcp.ClientSession, cancel func()) {
	t.Helper()

	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/organizations":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]any{{"name": "alpha"}, {"name": "beta"}},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(backend.Close)

	cfg := &config.Config{
		BaseURL:        backend.URL,
		AuthMode:       "basic",
		Username:       "user",
		Password:       "pass",
		TimeoutSeconds: 5,
		VerifySSL:      false,
	}
	provider := NewProvider(func() (*client.Client, error) {
		return client.New(cfg), nil
	})
	server := mcp.NewServer(&mcp.Implementation{Name: "e2e", Version: "0.0.0"}, nil)
	Register(server, provider, NewRegistry())

	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	ctx, ctxCancel := context.WithCancel(context.Background())
	runErr := make(chan error, 1)
	go func() { runErr <- server.Run(ctx, serverTransport) }()

	c := mcp.NewClient(&mcp.Implementation{Name: "e2e-client", Version: "0.0.0"}, nil)
	cs, err := c.Connect(ctx, clientTransport, nil)
	if err != nil {
		ctxCancel()
		t.Fatalf("client connect: %v", err)
	}
	cancel = func() {
		ctxCancel()
		<-runErr
	}
	t.Cleanup(cancel)
	return cs, cancel
}

func firstText(t *testing.T, res *mcp.CallToolResult) string {
	t.Helper()
	if res == nil || len(res.Content) == 0 {
		t.Fatal("no content in tool result")
	}
	tc, ok := res.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("expected TextContent, got %T", res.Content[0])
	}
	return tc.Text
}

func TestE2EInitializeListToolsAndCall(t *testing.T) {
	cs, _ := newE2EServer(t)

	// Session is initialized by Connect; the server info should come from Register'd server.
	if cs.InitializeResult() == nil {
		t.Fatal("session not initialized")
	}

	// tools/list must expose all 11 registered tools.
	res, err := cs.ListTools(t.Context(), &mcp.ListToolsParams{})
	if err != nil {
		t.Fatalf("list tools: %v", err)
	}
	if len(res.Tools) != 11 {
		t.Fatalf("expected 11 tools, got %d", len(res.Tools))
	}

	// tools/call must hit the fake backend through the full client stack.
	call, err := cs.CallTool(t.Context(), &mcp.CallToolParams{
		Name:      "list_organizations",
		Arguments: map[string]any{},
	})
	if err != nil {
		t.Fatalf("call list_organizations: %v", err)
	}
	out := firstText(t, call)
	if call.IsError {
		t.Fatalf("tool returned error: %s", out)
	}
	if !strings.Contains(out, "alpha") || !strings.Contains(out, "beta") {
		t.Fatalf("unexpected org list output: %s", out)
	}
	// include_raw must surface the raw upstream payload (it is a declared arg).
	rawCall, err := cs.CallTool(t.Context(), &mcp.CallToolParams{
		Name:      "list_organizations",
		Arguments: map[string]any{"include_raw": true},
	})
	if err != nil {
		t.Fatalf("call list_organizations include_raw: %v", err)
	}
	if out := firstText(t, rawCall); !strings.Contains(out, `"raw"`) || !strings.Contains(out, `"alpha"`) {
		t.Fatalf("include_raw did not include raw payload: %s", out)
	}
}

func TestE2EUnknownToolRejected(t *testing.T) {
	cs, _ := newE2EServer(t)

	_, err := cs.CallTool(t.Context(), &mcp.CallToolParams{
		Name:      "no_such_tool",
		Arguments: map[string]any{},
	})
	// The SDK surfaces unknown tools as a JSON-RPC error from CallTool.
	if err == nil || !strings.Contains(err.Error(), "unknown tool") {
		t.Fatalf("expected unknown-tool error, got err=%v", err)
	}
}

func TestE2EMultiOrgErrorIsReadable(t *testing.T) {
	cs, _ := newE2EServer(t) // fake backend returns alpha + beta, cfg has no OrgID

	call, err := cs.CallTool(t.Context(), &mcp.CallToolParams{
		Name:      "search_logs",
		Arguments: map[string]any{"sql": "SELECT 1", "start_time": int64(1700000000), "end_time": int64(1700003600)},
	})
	if err != nil {
		t.Fatalf("call search_logs: %v", err)
	}
	if !call.IsError {
		t.Fatal("expected multi-org error")
	}
	out := firstText(t, call)
	if strings.Contains(out, "*errors.errorString") {
		t.Errorf("error text leaked Go type name: %s", out)
	}
	if !strings.Contains(out, "Set OO_ORG_ID") || !strings.Contains(out, "alpha") {
		t.Errorf("error text lost actionable detail: %s", out)
	}
}
