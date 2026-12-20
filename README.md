# OpenObserve MCP Server (Go)

[![Docs](https://img.shields.io/badge/docs-GitHub_Pages-2ea043?logo=github&logoColor=white)](https://charlesqing.github.io/openobserve-mcp-server/)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)
[![Release](https://img.shields.io/github/v/release/charlesqing/openobserve-mcp-server)](https://github.com/charlesqing/openobserve-mcp-server/releases)

English | [简体中文](README.zh-CN.md)

A read-only [Model Context Protocol](https://modelcontextprotocol.io/) server for the [OpenObserve community edition](https://openobserve.ai/), built on the official [MCP Go SDK](https://github.com/modelcontextprotocol/go-sdk).

**A single static binary. Zero runtime dependencies. No network required at startup.**

## Features

- 11 read-only tools: streams, schema, logs, traces, dashboards, organizations, plus aggregate variants.
- **One binary, two transports**: `openobserve-mcp-server` runs over stdio by default; the `http` subcommand starts Streamable HTTP (with SSE tool endpoints).
- Talks to any community-edition instance through the regular OpenObserve REST API — no native `/mcp` endpoint needed on the backend.
- Secure by default: fail-closed auth on HTTP tool endpoints, constant-time token comparison, response body size caps, sanitized errors.
- **End-to-end cancellation**: client disconnects/cancels propagate all the way down to the underlying OpenObserve HTTP calls, aborting in-flight requests.
- **Startup probe**: a best-effort check of backend reachability and credentials at startup (stderr only) — warns on failure, never blocks.

## Quick start

```bash
git clone https://github.com/charlesqing/openobserve-mcp-server.git
cd openobserve-mcp-server/go

go build -trimpath \
  -ldflags "-X github.com/charlesqing/openobserve-mcp-server/internal/version.Version=v0.2.7" \
  -o dist/openobserve-mcp-server ./cmd/openobserve-mcp-server
./dist/openobserve-mcp-server --version   # openobserve-mcp-server v0.2.7
```

> Without `-ldflags` the `--version` output shows `dev`; releases should inject the version via ldflags, consistent with the release pipeline.

Copy the example config and fill in your values:

```bash
cp ../.env.example ../.env
# Edit ../.env, then:
OO_CONFIG_FILE=../.env ./dist/openobserve-mcp-server
```

**Prebuilt binaries are published on the [Releases page](https://github.com/charlesqing/openobserve-mcp-server/releases/latest)** for Linux (amd64/arm64) and Windows (amd64) — download, `chmod +x`, and run; each archive includes `.env.example` and a systemd unit example. Linux binaries are also committed under [`go/dist/linux-amd64/`](go/dist/linux-amd64/) and [`go/dist/linux-arm64/`](go/dist/linux-arm64/) for convenience.

## Deployment

The same binary supports both transports — pick one based on your client:

- **stdio**: the MCP client launches the binary directly. Best for local clients (Claude Desktop, Cursor, Cline, etc.). No network exposure, no token to manage.
- **Streamable HTTP**: the binary runs as an HTTP service and clients connect to `http(s)://host:port/mcp`. Best for shared/remote deployments, one service serving multiple clients, and clients that support remote MCP servers.

### 1. stdio mode (Claude Desktop / Cursor / Cline and other MCP clients)

Point the MCP client at the binary:

```json
{
  "mcpServers": {
    "openobserve": {
      "command": "/opt/openobserve-mcp/openobserve-mcp-server",
      "env": {
        "OO_CONFIG_FILE": "/opt/openobserve-mcp/.env"
      }
    }
  }
}
```

Or skip the config file and inline environment variables:

```json
{
  "mcpServers": {
    "openobserve": {
      "command": "/opt/openobserve-mcp/openobserve-mcp-server",
      "env": {
        "OO_BASE_URL": "https://oo.example.com",
        "OO_AUTH_MODE": "basic",
        "OO_USERNAME": "you@example.com",
        "OO_PASSWORD": "replace-with-your-openobserve-password",
        "OO_ORG_ID": "default"
      }
    }
  }
}
```

### 2. Streamable HTTP mode (remote MCP clients)

Start the service with the `http` subcommand:

```bash
OO_CONFIG_FILE=/opt/openobserve-mcp/.env \
OO_HTTP_AUTH_TOKEN=$(openssl rand -hex 32) \
  /opt/openobserve-mcp/openobserve-mcp-server http --host 0.0.0.0 --port 8080
```

Then configure the URL and auth header in any client that supports Streamable HTTP (remote MCP servers):

```json
{
  "mcpServers": {
    "openobserve": {
      "url": "http://your-server:8080/mcp",
      "headers": {
        "Authorization": "Bearer <OO_HTTP_AUTH_TOKEN>"
      }
    }
  }
}
```

Local testing (loopback only, no token required):

```bash
./openobserve-mcp-server http --port 18084
```

```json
{
  "mcpServers": {
    "openobserve": {
      "url": "http://127.0.0.1:18084/mcp"
    }
  }
}
```

Common HTTP-mode flags and variables: `--host` (default `127.0.0.1`), `--port` (default `8000`), `--path` (default `/mcp`), `--stateless` (stateless mode), `OO_HTTP_AUTH_TOKEN` (required for non-loopback binds — refuses to start otherwise), `OO_HTTP_STATELESS=true`, `OO_HTTP_HEALTH_AUTH=true`. Endpoints: `POST /mcp`, `GET /health`, `GET /healthz` (alias of `/health` for Zabbix), `GET /stream/health`, `GET /metrics`, `GET /stream/tools/{name}`.

> For production deployments (including behind a reverse proxy) always set `OO_HTTP_AUTH_TOKEN`. Without a token, only **direct** local loopback connections are accepted: requests carrying `X-Forwarded-For` / `X-Real-IP` / `Forwarded` headers are rejected (403) to prevent auth bypass via "nginx listening on 127.0.0.1 with no token configured".

### 3. Linux server (systemd)

```ini
# /etc/systemd/system/openobserve-mcp-server.service
[Unit]
Description=OpenObserve MCP HTTP server
After=network-online.target

[Service]
Type=simple
User=oo-mcp
WorkingDirectory=/opt/openobserve-mcp
# Put both the OpenObserve credentials and OO_HTTP_AUTH_TOKEN in .env
# (chmod 600, owned by oo-mcp)
EnvironmentFile=/opt/openobserve-mcp/.env
Environment=OO_LOG_FORMAT=json
Environment=OO_AUDIT_LOG_FILE=/var/log/openobserve-mcp/audit.jsonl
# Listen on loopback when behind nginx/Caddy; switch to --host 0.0.0.0 to serve
# the LAN directly (a token is still mandatory)
ExecStart=/opt/openobserve-mcp/openobserve-mcp-server http --host 127.0.0.1 --port 8080
Restart=on-failure
RestartSec=3
# Hardening
NoNewPrivileges=true
ProtectSystem=strict
ProtectHome=true
PrivateTmp=true
# Creates and chowns /var/log/openobserve-mcp for the service user
LogsDirectory=openobserve-mcp

[Install]
WantedBy=multi-user.target
```

```bash
sudo systemctl daemon-reload && sudo systemctl enable --now openobserve-mcp-server
curl -s http://127.0.0.1:8080/health   # {"status":"ok"}
```

> Do not put `OO_HTTP_AUTH_TOKEN` in the unit's `Environment=` (any local user can read it via `systemctl cat`); keep it in the `EnvironmentFile`'s `.env` with restricted permissions instead.

### 4. HTTP mode behind a reverse proxy (production)

- Generate a token: `openssl rand -hex 32` → set it as `OO_HTTP_AUTH_TOKEN` in `.env`; clients send `Authorization: Bearer <token>`.
- Without a token: non-loopback binds **refuse to start** (fail-closed); loopback binds accept only direct local connections — proxied requests carrying forwarded headers get 403.
- TLS terminates at nginx/Caddy, proxying to `127.0.0.1:8080`. TLS verification between the backend and OpenObserve is controlled by `OO_VERIFY_SSL` (on by default; consider disabling only on trusted internal networks).
- `/health` and `/healthz` are public by default for probes; set `OO_HTTP_HEALTH_AUTH=true` to protect them too (probes then need the Bearer token).
- Graceful shutdown: SIGTERM gives in-flight tool calls / SSE streams 30 seconds to finish — fits systemd naturally.

nginx example (note buffering must be off for SSE / Streamable HTTP streaming):

```nginx
location / {
    proxy_pass http://127.0.0.1:8080;
    proxy_http_version 1.1;
    proxy_set_header Host $host;
    proxy_set_header X-Real-IP $remote_addr;
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    proxy_set_header X-Forwarded-Proto $scheme;
    proxy_buffering off;
    proxy_read_timeout 300s;   # covers the 120s max tool timeout
}
```

### 5. Windows

Copy `openobserve-mcp-server.exe` and `.env` into any directory — the binary is fully static. Running it without arguments is stdio mode; `openobserve-mcp-server.exe http` is HTTP mode. For a persistent HTTP service use NSSM or Task Scheduler.

## Tools

All 11 tools are **read-only** — none can modify streams, dashboards or organizations. Single-org tools accept an optional `org_id` (the configured/default org is used when omitted); the two aggregate tools take `org_ids` and/or `all_orgs` instead.

| Tool | Purpose | Key inputs |
|---|---|---|
| `list_streams` | List streams in an organization (`logs` by default) | `org_id`, `stream_type`, `keyword`, `limit`, `offset`, `sort` |
| `get_stream_schema` | Inspect the schema and field preview of one stream | `org_id`, `stream_name`, `fields_limit` |
| `search_logs` | Full SQL search over logs | `sql`, `start_time`, `end_time`, `limit`, `output_format`, `org_id` |
| `search_around` | Fetch records surrounding an anchor log entry | `stream_name`, `key`, `size`, `regions`, `org_id` |
| `search_values` | Distinct values of one or more fields in a time range | `stream_name`, `fields`, `start_time`, `end_time`, `filter_query`, `org_id` |
| `list_dashboards` | List dashboards, optionally filtered by folder/title | `org_id`, `folder`, `title`, `page_size` |
| `get_dashboard` | Fetch one dashboard definition by id | `org_id`, `dashboard_id` |
| `get_latest_traces` | Latest trace records from a trace stream | `org_id`, `stream_name`, `start_time`, `end_time`, `filter_query`, `size` |
| `list_streams_aggregate` | List streams across multiple organizations in one call | `org_ids`, `all_orgs`, `stream_type`, `keyword` |
| `search_logs_aggregate` | Run one SQL search across multiple organizations and merge results | `sql`, `start_time`, `end_time`, `org_ids`, `all_orgs` |
| `list_organizations` | List every organization visible to the current credentials | `include_raw` |

Time arguments (`start_time`, `end_time`, `key`) accept Unix timestamps in seconds, milliseconds, microseconds or nanoseconds and are normalized internally. Every tool also accepts `include_raw` to include the raw upstream response. Aggregate tools expand the target organizations and query them concurrently (up to 50 orgs / 8 workers).

## Configuration

| Variable | Required | Description |
|---|---|---|
| `OO_BASE_URL` | yes | Base URL of the OpenObserve instance |
| `OO_AUTH_MODE` | yes | `basic` or `bearer` |
| `OO_USERNAME` / `OO_PASSWORD` | for basic | Login credentials |
| `OO_TOKEN` | for bearer | Bearer token |
| `OO_ORG_ID` | no | Organization ID; required when the credentials can see multiple orgs |
| `OO_TIMEOUT_SECONDS` | no | HTTP timeout, default 20 |
| `OO_VERIFY_SSL` | no | TLS verification, default true |
| `OO_CONFIG_FILE` | no | Explicit dotenv config file path |
| `OO_TOOL_TIMEOUT_SECONDS` | no | Per-tool-call deadline in seconds, default 120; applies to both transports |
| `OO_LOG_FORMAT` | no | Diagnostic log format: `text` (default) or `json` |
| `OO_LOG_LEVEL` | no | Diagnostic log level: `debug` / `info` (default) / `warn` / `error` |
| `OO_AUDIT_LOG_FILE` | no | JSONL audit file for tool calls; defaults to stderr when unset |

Streamable HTTP extras:

| Variable | Default | Description |
|---|---|---|
| `OO_HTTP_AUTH_TOKEN` | empty | Bearer token for `/mcp` and `/stream/tools/*`; mandatory for non-loopback binds, recommended in production (incl. reverse proxies) |
| `OO_HTTP_HOST` / `OO_HTTP_PORT` | `127.0.0.1` / `8000` | Listen address and port (equivalent to `--host`/`--port`) |
| `OO_HTTP_MCP_PATH` | `/mcp` | MCP mount path |
| `OO_HTTP_STATELESS` | `false` | Stateless session mode |
| `OO_HTTP_HEALTH_AUTH` | `false` | When true, `/health`, `/healthz`, `/stream/health` and `/metrics` also require the token |
| `OO_HTTP_METRICS_OFF` | `false` | When true, disables the `/metrics` endpoint |
| `OO_HTTP_ALLOW_UNAUTH` | `false` | Explicitly disables auth (trusted internal networks only); use it instead of the non-loopback refusal when binding without a token |

> Never commit `.env` — it holds real credentials and is already gitignored. Use `.env.example` as the template.

## Logging & audit

Both stdio and HTTP modes emit **structured diagnostic logs** and **tool-call audit records**; everything goes to stderr (in stdio mode stdout is the pure JSON-RPC channel — diagnostics never mix in).

| Variable | Default | Description |
|---|---|---|
| `OO_LOG_FORMAT` | `text` | `text` or `json` — json is one JSON object per line (slog structured fields) |
| `OO_LOG_LEVEL` | `info` | `debug` / `info` / `warn` / `error` |
| `OO_AUDIT_LOG_FILE` | unset (stderr) | When set, audit records are appended to this file (mode 0600); otherwise stderr |

### Diagnostic logs

| Event `msg` | Level | Key fields |
|---|---|---|
| `startup probe OK` / `startup probe failed: backend unreachable` | info / warn | `organizations` or `err` (never blocks startup) |
| `OpenObserve MCP HTTP server listening` | info | `addr`, `mcp_path` |
| `http_request` (one per request) | info (`/health`, `/healthz`, `/metrics` are debug) | `method`, `route` (normalized; unknown paths log as `/other`), `status`, `duration_ms`, `bytes`, `remote_addr`, `request_id`, `user_agent` |
| `auth_denied` | warn | `route`, `reason` (`unauthorized` / `forbidden`), `remote_addr`, `request_id`, `user_agent` |
| `shutting down gracefully` / `http server failed` | info / error | `grace` or `err` |

The `Authorization` token is **never written to any log or audit record**.

### Zabbix monitoring

A ready-to-import Zabbix 7.0 template is provided at `deploy/zabbix/zbx-template-openobserve-mcp-server.yaml`. It scrapes `/healthz` and `/metrics` with HTTP agent items, then derives tool/HTTP discovery, call rates, average latency, error rates and availability triggers from those two endpoints. Import it under *Data collection → Templates → Import*, link it to a host whose interface points at the MCP instance, and set `{$OO_MCP.PORT}` (production uses `18080`). No Zabbix agent is needed on the MCP host.

### Tool-call audit

Every tool call produces exactly **one JSONL record**, unaffected by `OO_LOG_FORMAT` / `OO_LOG_LEVEL` (audit retention requirement). The `version` field below is from a sample captured on an earlier build; it always reflects the binary that emitted the record:

```json
{"ts":"2026-12-17T09:57:50.7072094+08:00","event":"tool_call","tool":"search_logs","status":"ok","duration_ms":25.661,"resolved_orgs":["system"],"args":{"sql":"SELECT count(*) FROM \"e9_oa_linuxlog\"","org_id":"system"},"transport":"http","remote_addr":"10.0.0.8:59256","request_id":"dfd952d2a0ae5393","session_id":"SLQGBBLRFECF7H7D4FRAN7RGUY","user_agent":"mcp-client/1.0","user":"oo-mcp","version":"v0.2.6"}
```

| Field | Description |
|---|---|
| `tool` / `status` / `duration_ms` | The tool called, `ok`/`error`, total duration |
| `resolved_orgs` | **The orgs actually queried**: single-org tools include the default resolution (recorded even when no `org_id` was passed); aggregate tools list every expanded org |
| `args` | Actual input (strings truncated at 512 bytes without splitting UTF-8; objects over 4 KiB replaced with `{"_truncated":true,"_bytes":N}`) |
| `transport` | `http` or `stdio` |
| `remote_addr` | Caller address; behind a reverse proxy takes the first hop of `X-Forwarded-For`, then `X-Real-IP`, otherwise the TCP peer |
| `request_id` / `session_id` | Request ID correlating with access logs, MCP session ID |
| `user` / `user_agent` | Local system user running the service, client UA |
| `error` | Present only on failure (sanitized error text) |

**Correlation and implementation notes**:

- Every HTTP response carries an `X-Request-Id` header matching `request_id` in `http_request` logs and audit records; audits can be traced back to specific HTTP requests by `tool`/`request_id`.
- The `/stream/tools/*` SSE endpoints dispatch tools in-process (no internal MCP session), so cancellation and audit metadata (request ID, source address) reach the tool handler directly; unknown parameters return 400.
- `/mcp` tool calls are handled by the SDK; audit enriches `request_id`, `session_id`, `user_agent` and proxy forwarding headers from HTTP headers in `CallToolRequest.Extra`.
- No built-in file rotation or SIGHUP reopen: either use systemd journald (leave `OO_AUDIT_LOG_FILE` unset) or logrotate's `copytruncate` (see the example unit's `LogsDirectory=openobserve-mcp` + `/var/log/openobserve-mcp/audit.jsonl`).

## Documentation

- [Go server full documentation](go/README.md) — build, transports, endpoints, security notes, and known differences from the earlier Python implementation.
- [Benchmarks](benchmarks/README.md) — reproducible MCP latency benchmark scripts; the Go rewrite cuts MCP-layer overhead by roughly 3.5× versus the Python implementation.
- [Changelog](CHANGELOG.md) — version history.
- [Contributing](CONTRIBUTING.md) — dev environment, tests, PR and release workflow.

## License

MIT — see [LICENSE](LICENSE).
