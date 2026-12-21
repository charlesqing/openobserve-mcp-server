# Contributing

Thanks for your interest in contributing! This project is a Go rewrite of the OpenObserve Community MCP server — a single static binary, no runtime dependencies.

## Development setup

Requirements: **Go 1.26+** (see `go/go.mod` for the exact toolchain).

```bash
git clone https://github.com/charlesqing/openobserve-mcp-server.git
cd openobserve-mcp-server/go

go build ./...      # build all packages
go test ./...       # run unit + e2e tests
go vet ./...
gofmt -l .          # CI enforces zero output
```

No OpenObserve instance is needed for development: unit tests and the end-to-end tests (`internal/tools/e2e_test.go`) use `httptest` fake backends and the official SDK in-memory transport.

## Running against a real instance

```bash
cp .env.example .env   # fill in real values; .env is gitignored
cd go
OO_CONFIG_FILE=../.env go run ./cmd/openobserve-mcp-server            # stdio
OO_CONFIG_FILE=../.env OO_HTTP_AUTH_TOKEN=<token> \
  go run ./cmd/openobserve-mcp-server http --port 18084            # streamable HTTP
```

The startup probe logs backend reachability to stderr; it never blocks startup.

## Project layout

```
go/
├── cmd/
│   └── openobserve-mcp-server/ # single entrypoint (stdio default, `http` subcommand)
└── internal/
    ├── client/                 # OpenObserve REST client (pool, auth, limits, redaction)
    ├── config/                 # env + dotenv loading
    ├── metrics/                # dependency-free Prometheus text metrics
    ├── output/                 # tool result builders (records/columns/schema/aggregate)
    ├── tools/                  # MCP tool registration, handlers, e2e tests
    └── version/                # ldflags-injectable version
```

## Pull requests

1. Fork, create a branch from `main`.
2. Make your change — keep new code paths covered by tests.
3. Run `gofmt -w . && go vet ./... && go test ./...`; all three must pass.
4. Keep `CHANGELOG.md` updated for user-visible changes.
5. CI must be green. A maintainer will review and merge.

## Release process (maintainers)

1. Add a `CHANGELOG.md` entry. The version is injected at build time via `-ldflags "-X github.com/charlesqing/openobserve-mcp-server/internal/version.Version=vX.Y.Z"` (the release workflow does this from the tag name).
2. Tag: `git tag vX.Y.Z && git push origin vX.Y.Z`.
3. The release workflow cross-compiles Linux (amd64/arm64), macOS (amd64/arm64) and Windows (amd64) binaries and attaches them to the GitHub Release.

## Security

Report vulnerabilities privately via GitHub Security Advisories rather than opening a public issue.
