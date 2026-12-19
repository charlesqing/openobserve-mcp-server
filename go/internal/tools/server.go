package tools

import (
	"github.com/charlesqing/openobserve-mcp-server/internal/client"
	"github.com/charlesqing/openobserve-mcp-server/internal/config"
	"github.com/charlesqing/openobserve-mcp-server/internal/version"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const serverName = "OpenObserve Community MCP"

// CreateServer builds the FastMCP-equivalent server with all tools registered
// and returns the in-process registry used by the HTTP SSE endpoint. Config
// is loaded lazily on first tool call so the server can boot without a valid
// OpenObserve configuration (matches Python behavior).
func CreateServer() (*mcp.Server, *Provider, *Registry) {
	provider := NewProvider(func() (*client.Client, error) {
		cfg, err := config.Load("")
		if err != nil {
			return nil, err
		}
		return client.New(cfg), nil
	})
	server := mcp.NewServer(&mcp.Implementation{Name: serverName, Version: version.String()}, nil)
	registry := NewRegistry()
	Register(server, provider, registry)
	return server, provider, registry
}
