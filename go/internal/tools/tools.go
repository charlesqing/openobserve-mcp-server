package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/charlesqing/openobserve-mcp-server/internal/audit"
	"github.com/charlesqing/openobserve-mcp-server/internal/client"
	"github.com/charlesqing/openobserve-mcp-server/internal/metrics"
	"github.com/charlesqing/openobserve-mcp-server/internal/output"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// ToolTimeout bounds every tool execution (defaults to 120s, overridable via
// the OO_TOOL_TIMEOUT_SECONDS environment variable in both entrypoints).
// 120s keeps the worst-case aggregate fan-out (50 orgs / 8 workers × 20s
// backend timeout ≈ 125s) from being silently truncated by a smaller value.
var ToolTimeout = 120 * time.Second

// Provider supplies a lazily-created client (mirrors _ClientProvider).
type Provider struct {
	loader func() (*client.Client, error)
	mu     sync.Mutex
	c      *client.Client
}

func NewProvider(loader func() (*client.Client, error)) *Provider { return &Provider{loader: loader} }

func (p *Provider) Get() (*client.Client, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.c == nil {
		var err error
		p.c, err = p.loader()
		if err != nil {
			return nil, err
		}
	}
	return p.c, nil
}

// Probe performs a lightweight startup check against the backend. It reuses
// the lazily-created client and lists organizations to validate connectivity
// and credentials. Errors are returned to the caller, which logs them but
// never aborts startup (so the server can boot before config is available).
func (p *Provider) Probe(ctx context.Context) ([]string, error) {
	c, err := p.Get()
	if err != nil {
		return nil, err
	}
	return c.ListOrganizations(ctx)
}

// Register adds all 11 read-only tools to the server.
// Out=any omits the output schema and lets the SDK populate structured content,
// matching the Python FastMCP dict-returning tools.
func Register(server *mcp.Server, provider *Provider, registry *Registry) {
	if registry == nil {
		registry = NewRegistry()
	}
	reg := &registrar{server: server, reg: registry}
	add(reg, "list_streams",
		"List streams available in an organization. Use org_id to query a different organization; when omitted the configured/default organization is used.",
		func(ctx context.Context, in ListStreamsInput) (map[string]any, error) {
			c, err := provider.Get()
			if err != nil {
				return nil, err
			}
			streamType := defaults(in.StreamType, "logs")
			sort := defaults(in.Sort, "name")
			limit := defaultInt(in.Limit, 50)
			raw, err := c.ListStreams(ctx, in.OrgID, streamType, in.Keyword, sort, in.Offset, limit)
			if err != nil {
				return nil, err
			}
			org, err := resolveOrg(ctx, c, in.OrgID)
			if err != nil {
				return nil, err
			}
			return output.BuildListStreams(org, streamType, raw, in.IncludeRaw)
		})

	add(reg, "get_stream_schema",
		"Get schema information for a specific stream. Use org_id to query a different organization; when omitted the configured/default organization is used.",
		func(ctx context.Context, in GetStreamSchemaInput) (map[string]any, error) {
			c, err := provider.Get()
			if err != nil {
				return nil, err
			}
			raw, err := c.GetStreamSchema(ctx, in.OrgID, in.StreamName)
			if err != nil {
				return nil, err
			}
			org, err := resolveOrg(ctx, c, in.OrgID)
			if err != nil {
				return nil, err
			}
			return output.BuildStreamSchema(org, in.StreamName, raw, in.FieldsLimit, in.IncludeRaw)
		})

	add(reg, "search_logs",
		"Run a full SQL search against OpenObserve logs. start_time/end_time accept Unix timestamps in seconds, milliseconds, microseconds, or nanoseconds.",
		func(ctx context.Context, in SearchLogsInput) (map[string]any, error) {
			c, err := provider.Get()
			if err != nil {
				return nil, err
			}
			start, end, err := normalizeTimeRange(in.StartTime, in.EndTime)
			if err != nil {
				return nil, err
			}
			limit := defaultInt(in.Limit, 100)
			raw, err := c.SearchSQL(ctx, in.OrgID, in.SQL, start, end, in.Offset, limit, in.UseCache, in.Timeout)
			if err != nil {
				return nil, err
			}
			org, err := resolveOrg(ctx, c, in.OrgID)
			if err != nil {
				return nil, err
			}
			return output.BuildSearch(org, raw,
				defaults(in.OutputFormat, "records"), defaults(in.RecordProfile, "generic"), in.IncludeRaw)
		})

	add(reg, "search_around",
		"Fetch records around a specific log entry. key accepts Unix timestamps in seconds, milliseconds, microseconds, or nanoseconds.",
		func(ctx context.Context, in SearchAroundInput) (map[string]any, error) {
			c, err := provider.Get()
			if err != nil {
				return nil, err
			}
			key, err := normalizeTimestamp(in.Key, "key")
			if err != nil {
				return nil, err
			}
			size := defaultInt(in.Size, 20)
			raw, err := c.SearchAround(ctx, in.OrgID, in.StreamName, key, size, in.Regions, in.Timeout)
			if err != nil {
				return nil, err
			}
			org, err := resolveOrg(ctx, c, in.OrgID)
			if err != nil {
				return nil, err
			}
			return output.BuildSearchAround(org, in.StreamName, size, raw,
				defaults(in.OutputFormat, "records"), defaults(in.RecordProfile, "generic"), in.IncludeRaw)
		})

	add(reg, "search_values",
		"Get distinct field values for a stream over a time range. fields is a comma-separated field list.",
		func(ctx context.Context, in SearchValuesInput) (map[string]any, error) {
			c, err := provider.Get()
			if err != nil {
				return nil, err
			}
			start, end, err := normalizeTimeRange(in.StartTime, in.EndTime)
			if err != nil {
				return nil, err
			}
			size := defaultInt(in.Size, 100)
			raw, err := c.SearchValues(ctx, in.OrgID, in.StreamName, in.Fields, start, end,
				in.Offset, size, in.FilterQuery, in.Keyword, in.Regions, in.Timeout, in.NoCount)
			if err != nil {
				return nil, err
			}
			org, err := resolveOrg(ctx, c, in.OrgID)
			if err != nil {
				return nil, err
			}
			return output.BuildSearchValues(org, in.StreamName, in.Fields, raw, in.IncludeRaw)
		})

	add(reg, "list_dashboards",
		"List dashboards in an organization. Use org_id to query a different organization; when omitted the configured/default organization is used.",
		func(ctx context.Context, in ListDashboardsInput) (map[string]any, error) {
			c, err := provider.Get()
			if err != nil {
				return nil, err
			}
			raw, err := c.ListDashboards(ctx, in.OrgID, in.Folder, in.Title, in.PageSize)
			if err != nil {
				return nil, err
			}
			org, err := resolveOrg(ctx, c, in.OrgID)
			if err != nil {
				return nil, err
			}
			return output.BuildListDashboards(org, raw, in.IncludeRaw)
		})

	add(reg, "get_dashboard",
		"Get a dashboard definition by id. Use org_id to query a different organization; when omitted the configured/default organization is used.",
		func(ctx context.Context, in GetDashboardInput) (map[string]any, error) {
			c, err := provider.Get()
			if err != nil {
				return nil, err
			}
			raw, err := c.GetDashboard(ctx, in.OrgID, in.DashboardID)
			if err != nil {
				return nil, err
			}
			org, err := resolveOrg(ctx, c, in.OrgID)
			if err != nil {
				return nil, err
			}
			return output.BuildGetDashboard(org, in.DashboardID, raw, in.IncludeRaw)
		})

	add(reg, "get_latest_traces",
		"Get the latest trace data from a trace stream. start_time/end_time accept Unix timestamps in seconds, milliseconds, microseconds, or nanoseconds.",
		func(ctx context.Context, in GetLatestTracesInput) (map[string]any, error) {
			c, err := provider.Get()
			if err != nil {
				return nil, err
			}
			start, end, err := normalizeTimeRange(in.StartTime, in.EndTime)
			if err != nil {
				return nil, err
			}
			size := defaultInt(in.Size, 20)
			raw, err := c.GetLatestTraces(ctx, in.OrgID, in.StreamName, start, end, in.Offset, size, in.FilterQuery, in.Timeout)
			if err != nil {
				return nil, err
			}
			org, err := resolveOrg(ctx, c, in.OrgID)
			if err != nil {
				return nil, err
			}
			return output.BuildLatestTraces(org, in.StreamName, raw, in.IncludeRaw)
		})

	add(reg, "list_streams_aggregate",
		"List streams across multiple organizations in one call. org_ids is comma-separated; all_orgs=true covers every live organization.",
		func(ctx context.Context, in ListStreamsAggregateInput) (map[string]any, error) {
			c, err := provider.Get()
			if err != nil {
				return nil, err
			}
			ids, err := resolveTargetOrgs(ctx, c, in.OrgIDs, in.AllOrgs)
			if err != nil {
				return nil, err
			}
			streamType := defaults(in.StreamType, "logs")
			sort := defaults(in.Sort, "name")
			limit := defaultInt(in.Limit, 50)
			results, errs := gatherPerOrg(ids, func(org string) (any, error) {
				return c.ListStreams(ctx, org, streamType, in.Keyword, sort, in.Offset, limit)
			})
			return output.BuildListStreamsAggregate(ids, results, errs, streamType, in.IncludeRaw), nil
		})

	add(reg, "search_logs_aggregate",
		"Run the same SQL search across multiple organizations and merge results. all_orgs=true covers every live organization.",
		func(ctx context.Context, in SearchLogsAggregateInput) (map[string]any, error) {
			c, err := provider.Get()
			if err != nil {
				return nil, err
			}
			ids, err := resolveTargetOrgs(ctx, c, in.OrgIDs, in.AllOrgs)
			if err != nil {
				return nil, err
			}
			start, end, err := normalizeTimeRange(in.StartTime, in.EndTime)
			if err != nil {
				return nil, err
			}
			limit := defaultInt(in.Limit, 100)
			results, errs := gatherPerOrg(ids, func(org string) (any, error) {
				return c.SearchSQL(ctx, org, in.SQL, start, end, in.Offset, limit, in.UseCache, in.Timeout)
			})
			return output.BuildSearchLogsAggregate(ids, results, errs,
				defaults(in.OutputFormat, "records"), defaults(in.RecordProfile, "generic"), in.IncludeRaw)
		})

	add(reg, "list_organizations",
		"List every organization the current user can access on the server.",
		func(ctx context.Context, in ListOrganizationsInput) (map[string]any, error) {
			c, err := provider.Get()
			if err != nil {
				return nil, err
			}
			orgs, raw, err := c.ListOrganizationsWithRaw(ctx)
			result := map[string]any{"count": len(orgs), "organizations": orgs}
			if in.IncludeRaw && raw != nil {
				result["raw"] = raw
			}
			if err != nil {
				result["error"] = client.PublicErrorText(err)
			}
			return result, nil
		})
}

// Registry dispatches registered tools in-process with the caller's context
// intact. The HTTP SSE endpoint uses it so cancellation and audit metadata
// (request id, remote address) reach the tool handler — the SDK's in-memory
// session runs handlers on its own context and would lose both.
type Registry struct {
	mu       sync.RWMutex
	handlers map[string]func(ctx context.Context, args map[string]any) (map[string]any, error)
}

// NewRegistry returns an empty tool registry.
func NewRegistry() *Registry {
	return &Registry{handlers: map[string]func(context.Context, map[string]any) (map[string]any, error){}}
}

func (r *Registry) register(name string, fn func(context.Context, map[string]any) (map[string]any, error)) {
	r.mu.Lock()
	r.handlers[name] = fn
	r.mu.Unlock()
}

// Call invokes a registered tool by name with JSON-like arguments.
func (r *Registry) Call(ctx context.Context, name string, args map[string]any) (map[string]any, error) {
	r.mu.RLock()
	fn := r.handlers[name]
	r.mu.RUnlock()
	if fn == nil {
		return nil, fmt.Errorf("unknown tool %q", name)
	}
	return fn(ctx, args)
}

type registrar struct {
	server *mcp.Server
	reg    *Registry
}

// runTool applies the shared per-call policy for every invocation regardless
// of transport: audit record, metrics, deadline, and sanitized error text.
func runTool[In any](ctx context.Context, name string, in In, headers http.Header,
	h func(context.Context, In) (map[string]any, error)) (map[string]any, error) {
	start := time.Now()
	ctx, call := audit.Begin(ctx, name, in, headers)
	status := "ok"
	errMsg := ""
	defer func() {
		metrics.Default.IncCounter("openobserve_mcp_tool_calls_total",
			map[string]string{"tool": name, "status": status})
		metrics.Default.ObserveDuration("openobserve_mcp_tool_duration_seconds",
			map[string]string{"tool": name}, time.Since(start))
		call.End(status, errMsg)
	}()

	// Tool-level deadline: cancels backend work even when the caller
	// does not propagate cancellation.
	tctx, cancel := context.WithTimeout(ctx, ToolTimeout)
	defer cancel()

	result, err := h(tctx, in)
	if err != nil {
		status = "error"
		errMsg = client.PublicErrorText(err)
		// Mirror FastMCP's error text: "Error executing tool <name>: <msg>".
		// Use the sanitized text so raw upstream bodies never leak (S3).
		return nil, fmt.Errorf("Error executing tool %s: %s", name, client.SafeToolErrorText(err))
	}
	return result, nil
}

// add is a small wrapper around the generic mcp.AddTool for map outputs.
// Each tool is exposed both over MCP (stdio / Streamable HTTP) and through
// the in-process Registry (HTTP SSE endpoint), sharing runTool's policy.
func add[In any](rg *registrar, name, description string,
	h func(context.Context, In) (map[string]any, error)) {
	mcp.AddTool(rg.server, &mcp.Tool{Name: name, Description: description},
		func(ctx context.Context, req *mcp.CallToolRequest, in In) (*mcp.CallToolResult, map[string]any, error) {
			var headers http.Header
			if req != nil && req.Extra != nil {
				headers = req.Extra.Header
			}
			result, err := runTool(ctx, name, in, headers, h)
			if err != nil {
				return nil, nil, err
			}
			return nil, result, nil
		})
	rg.reg.register(name, func(ctx context.Context, args map[string]any) (map[string]any, error) {
		var in In
		if len(args) > 0 {
			raw, err := json.Marshal(args)
			if err != nil {
				return nil, fmt.Errorf("Error executing tool %s: invalid arguments", name)
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, fmt.Errorf("Error executing tool %s: invalid arguments: %v", name, err)
			}
		}
		return runTool(ctx, name, in, nil, h)
	})
}
