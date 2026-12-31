# Changelog

All notable changes to this project are documented here.
The format follows [Keep a Changelog](https://keepachangelog.com/) and the project adheres to [Semantic Versioning](https://semver.org/).

## [Unreleased]

## [0.2.10] — 2026-12-31

### Changed
- `.env.example` now ships `OO_TIMEOUT_SECONDS=130` — 10s above the 120s tool deadline — so large-scan upstream queries are no longer silently cut off by the 20s HTTP cap. The built-in fallback when the variable is unset stays 20.

### Docs
- READMEs and the systemd unit example document the upstream HTTP timeout cap (`OO_TIMEOUT_SECONDS` ≥ `OO_TOOL_TIMEOUT_SECONDS`) and the `--host/--port` vs `OO_HTTP_HOST/PORT` precedence (explicit flags always win; `--path`/`--stateless` are environment-only).
- systemd unit example: add `Wants=network-online.target` — `After=` alone is a no-op unless something pulls the target in.

## [0.2.9] — 2026-12-21

### Added
- Release archives for macOS: `darwin-amd64` (Intel) and `darwin-arm64` (Apple Silicon) tar.gz, same payload as the Linux archives (binary + `.env.example` + systemd unit example).
- gzip compression for `/mcp` responses when the client sends `Accept-Encoding: gzip` (SSE streams stay incremental).

### Fixed
- Organization resolution no longer holds a global mutex across the upstream HTTP request. Concurrent tool calls now share one in-flight resolution (singleflight) and cache deterministic outcomes, removing the ~44ms fixed overhead and 32-concurrency serialization observed in production.
- User-facing validation errors (multiple organizations, invalid `output_format`/`record_profile`, timestamp errors, aggregate caps) now display readable messages instead of the Go type name `*errors.errorString`.
- `list_organizations`, `list_streams` and `get_stream_schema` use a 30s TTL cache; repeated exploration calls no longer hit the upstream API every time.
- Audit writes are now asynchronous (bounded queue, drains on shutdown), so tool calls no longer block on disk I/O. The writer captures its channel at startup, so graceful shutdown cannot deadlock when the global queue reference is cleared.
- Large search results avoid two redundant full copies: the response body is no longer converted to a string just for an emptiness check, and record shaping is a single pass with a zero-copy fast path.
- Aggregate tools no longer mutate the raw upstream payload when injecting `org_id`; `include_raw` now returns the untouched original.
- Docs: sync English/Chinese READMEs, remove a stale SSE reference, replace the nonexistent `--listen` flag with `--host`/`--port`, and correct the release artifact count (3 → 5).

## [0.2.8] — 2026-12-20

### Changed
- Removed the legacy `GET /health` route; `/healthz` is now the only health probe endpoint (Zabbix template already uses `/healthz`).
- Removed the legacy SSE demo channel (`GET /stream/health` heartbeat and `GET /stream/tools/{name}`); HTTP mode now serves only `/healthz`, `/mcp` and `/metrics`, matching the docmost-mcp-server endpoint surface.

### Added
- `GET /healthz` health probe for Zabbix-style monitoring; shares the `OO_HTTP_HEALTH_AUTH` policy and is normalized to its own metrics/access-log route.
- `/metrics` is now registered as a direct route with the same `optionalAuth` policy as `/healthz` (behavior unchanged, implementation aligned).
- Prometheus `*_avg` duration gauges for tools and HTTP routes, computed from the existing sum/count summaries for direct latency scraping.
- Zabbix 7.0 template `deploy/zabbix/zbx-template-openobserve-mcp-server.yaml`: HTTP-agent scraping of `/healthz` and `/metrics`, tool/HTTP route discovery, call/error rates, average latency, and availability/error-rate triggers.

### Fixed
- Zabbix template: keep 7d history on the `/healthz` and `/metrics` master items — with `history=0` the `last()`/`nodata()` availability triggers could not evaluate. Verified against a live Zabbix 7.0.31 import.
- Zabbix template: the HTTP 5xx item prototype now returns `0` via `CUSTOM_VALUE` when no `status=~^5` series exist, instead of going unsupported on a clean server.

## [0.2.7] — 2026-12-19

### Added
- **dotenv workflow (docmost-style)**: the binary auto-loads `.env` from the working directory (`cp .env.example .env` → edit → run). Resolution order: `OO_CONFIG_FILE` → `./.env` → `./.env.local` → legacy XDG `~/.config/openobserve-mcp/config.env`; environment variables always override file values.
- `config.LookupEnv` gives logging (`OO_LOG_FORMAT`, `OO_LOG_LEVEL`) and audit (`OO_AUDIT_LOG_FILE`) the same env → `.env` precedence, so these settings now work from the file too.
- Release archives now ship `.env.example` and `deploy/openobserve-mcp-server.service` alongside the binary (tar.gz and zip alike).
- systemd examples gain `WorkingDirectory=/opt/openobserve-mcp` (matches the docmost unit layout).

### Changed
- `config.example.env` renamed to `.env.example` with docmost-style layout: required values uncommented with obvious placeholders (token placeholder documents `openssl rand -hex 32`), optional values commented out showing defaults.
- Committed Linux prebuilt binaries rebuilt with the `.env` workflow (v0.2.7).

## [0.2.6] — 2026-12-19

### Added
- Startup self-check: the server probes the backend (`list_organizations`, 5s best-effort) at boot and logs the result to stderr. Failures are warnings and never block startup.
- Context propagation: MCP client cancellations/disconnects now abort the underlying OpenObserve HTTP calls (`http.NewRequestWithContext` throughout client → api → tools).
- Aggregate tools are capped at 50 orgs per call (`all_orgs=true` or `org_ids`) with an explicit error when exceeded.
- `--version` flag on both modes; version is injectable via `-ldflags "-X ...internal/version.Version=vX.Y.Z"` (also applied to the User-Agent).
- Prometheus `/metrics` endpoint (dependency-free text exposition): tool call counters by tool/status, tool and HTTP duration summaries, HTTP request counters by path/status. Disable with `OO_HTTP_METRICS_OFF=true`; auth follows the health-endpoint policy.
- Per-tool execution deadline (`OO_TOOL_TIMEOUT_SECONDS`, default 120s) applied uniformly in the tool registration wrapper.
- End-to-end tests over the official SDK in-memory transport (initialize → tools/list → tools/call against a fake backend).
- Reproducible benchmark script (`benchmarks/bench_mcp.py`): measures tool-call latency across multiple MCP endpoints and isolates MCP-layer overhead from backend time. On a live instance the Go implementation's MCP-layer overhead is ~20ms vs ~54-70ms for the Python implementation it replaced.
- GitHub Actions CI (gofmt + vet + test + cross-compile) and tag-triggered release workflow.
- Structured logging (`log/slog`, stderr) for both transports: `OO_LOG_FORMAT=text|json`, `OO_LOG_LEVEL=debug|info|warn|error`, per-request `http_request` access logs (health/metrics at debug), `auth_denied` warnings, and `X-Request-Id` correlation headers.
- Tool-call audit trail: exactly one JSONL record per invocation, written to `OO_AUDIT_LOG_FILE` (append-only, 0600) or stderr. Records `tool`, `status`, `duration_ms`, `resolved_orgs` (including defaulted and aggregate-expanded orgs), truncated `args`, `transport`, `remote_addr`, `request_id`, `session_id`, `user_agent`, `user`, `error`, `version`; never filtered by log level and never includes the auth token.
- SSE tool endpoint (`/stream/tools/*`) now dispatches through an in-process tool registry instead of the internal MCP session, so request cancellation and audit metadata (request id, remote address) reach the handler; unknown query arguments are rejected with 400.

### Security (production review)
- Unified fail-closed auth middleware covering both `/mcp` and `/stream/tools/*`.
- Non-loopback bind without a token refuses to start; a loopback bind without a token additionally rejects requests carrying `X-Forwarded-For` / `X-Real-IP` / `Forwarded` (403), so a same-host reverse proxy cannot bypass auth by connecting over loopback. Startup logs a warning when no token is configured.
- Bearer token comparison hashes both sides with SHA-256 before the constant-time comparison, removing the token-length side channel.
- Graceful shutdown (SIGINT/SIGTERM, 30s grace), server timeouts (`ReadHeaderTimeout=10s`, `ReadTimeout=60s`, `WriteTimeout=5min`, `IdleTimeout=120s`, `MaxHeaderBytes=1MiB`).
- SSE tool endpoint: tool-name whitelist, argument count/key/value bounds, automatic query-parameter type coercion.
- 32 MiB response pre-check via `Content-Length` plus a post-read size verification.

### Fixed
- SSE tool endpoint (`GET /stream/tools/{name}`) now coerces query-string arguments for nullable pointer fields: `*int`/`*float64`/`*bool` params (e.g. `timeout`) previously failed schema validation because the SDK renders them as a `"type"` array / `anyOf`; argument-type discovery now unwraps all these shapes.
- Metrics middleware's response wrapper now implements `Unwrap()`, so SSE handlers (`/stream/*`) can clear the server write timeout through `http.ResponseController` again — previously streams were cut at the 5-minute `WriteTimeout` whenever `/metrics` was enabled (the default).
- HTTP request metrics collapse unknown paths into a single `/other` label; arbitrary URLs can no longer grow the metrics maps without limit (unbounded label cardinality).
- `list_organizations` now honors its declared `include_raw` argument (returns the raw `/api/organizations` payload under `raw`).
- `OO_HTTP_MCP_PATH` without a leading slash is normalized instead of panicking at `ServeMux` registration.

### Changed
- **Single binary**: `openobserve-mcp` and `openobserve-mcp-http` are merged into one `openobserve-mcp-server` executable — stdio by default (no arguments), Streamable HTTP via the `http` subcommand, `--version` on both modes.
- Go module path unified to `github.com/alilxxey/openobserve-mcp-server` (matches the repository and binary name).
- Migrated the project from Python to Go (official `modelcontextprotocol/go-sdk`). Tool behavior parity was verified against a live OpenObserve instance with a 14-case differential suite (0 diffs).
- License switched from GPL-3.0 to **MIT**; LICENSE file and both READMEs updated accordingly.
- Go module path renamed to `github.com/charlesqing/openobserve-mcp-server` after the fork moved to its final home; all imports, ldflags references, docs and committed prebuilt binaries rebuilt accordingly.

### Added (docs & infra)
- GitHub Pages landing page (`docs/`, auto-deployed via `pages.yml`): features, quick start (prebuilt binary first), deployment guide (stdio / HTTP / systemd / reverse proxy) and tool list.
- English-primary `README.md` with linked `README.zh-CN.md`; both carry docs / license / release badges.
- `RELEASE.zh-CN.md` runbook for the tag-triggered release workflow; `CONTRIBUTING.md`.
- Repository metadata: About description, homepage link and topics.

## [0.2.5] — Python era (archived)

- Python implementation (`openobserve_mcp` + `streamable_http`) with connection pooling, per-org concurrent aggregation, HTTP bearer auth, and redacted error surfaces. Removed in 0.2.6 when the Go port became the only implementation.
