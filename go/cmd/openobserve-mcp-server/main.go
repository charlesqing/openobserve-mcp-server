// openobserve-mcp-server is the single entrypoint binary for the
// OpenObserve MCP server.
//
// Usage:
//
//	openobserve-mcp-server            stdio transport (default; for MCP clients)
//	openobserve-mcp-server http ...   Streamable HTTP transport (see http.go)
//	openobserve-mcp-server --version  print version and exit
//
// Running with an unknown subcommand prints this usage and exits.
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/charlesqing/openobserve-mcp-server/internal/audit"
	"github.com/charlesqing/openobserve-mcp-server/internal/logging"
	"github.com/charlesqing/openobserve-mcp-server/internal/tools"
	"github.com/charlesqing/openobserve-mcp-server/internal/version"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const usage = `openobserve-mcp-server — MCP server for OpenObserve Community Edition

Usage:
  openobserve-mcp-server            stdio transport (default; for MCP clients)
  openobserve-mcp-server http ...   Streamable HTTP transport (--host --port --path --stateless)
  openobserve-mcp-server --version  print version and exit

Environment: see README.md and .env.example (OO_BASE_URL, OO_AUTH_MODE, ...).
Copy .env.example to .env and fill in real values; the binary loads .env
from the working directory automatically (or point OO_CONFIG_FILE at it).
`

// applyToolTimeoutOverride honors OO_TOOL_TIMEOUT_SECONDS to override the
// tool-level deadline (default 120s, see tools.ToolTimeout). Invalid or
// non-positive values are ignored so a bad env cannot disable timeouts.
// Shared by stdio and HTTP modes.
func applyToolTimeoutOverride() {
	if v := strings.TrimSpace(os.Getenv("OO_TOOL_TIMEOUT_SECONDS")); v != "" {
		if secs, err := strconv.ParseFloat(v, 64); err == nil && secs > 0 {
			tools.ToolTimeout = time.Duration(secs * float64(time.Second))
		}
	}
}

func main() {
	// Structured logging (slog, stderr only) and the audit sink must be
	// configured before any mode starts. Both are best-effort: logging never
	// fails, and an inaccessible audit file degrades to stderr.
	logging.Init()
	if err := audit.Init(); err != nil {
		slog.Warn("audit log file unavailable; falling back to stderr", "err", err)
	}
	defer audit.Close()

	args := os.Args[1:]
	if len(args) > 0 {
		switch args[0] {
		case "http":
			runHTTP(args[1:])
			return
		case "help", "-h", "--help":
			fmt.Print(usage)
			return
		}
	}
	if err := runStdio(args); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

// runStdio serves the MCP server over stdio, the default transport for MCP
// clients. Any unrecognized arguments here are treated as stdio flags
// (currently only --version).
func runStdio(args []string) error {
	fs := flag.NewFlagSet("stdio", flag.ExitOnError)
	showVersion := fs.Bool("version", false, "print version and exit")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	if *showVersion {
		fmt.Println("openobserve-mcp-server", version.String())
		return nil
	}

	// Tool-level deadline override (default 120s, see tools.ToolTimeout).
	applyToolTimeoutOverride()

	server, provider, _ := tools.CreateServer()
	// Best-effort startup probe. Never fatal and never written to stdout —
	// stdio is a pure JSON-RPC channel; all diagnostics go to stderr.
	ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
	defer cancel()
	orgs, err := provider.Probe(ctx)
	if err != nil {
		slog.Warn("startup probe failed: backend unreachable", "err", err)
	} else {
		slog.Info("startup probe OK", "organizations", len(orgs))
	}
	return server.Run(context.Background(), &mcp.StdioTransport{})
}
