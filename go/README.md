# OpenObserve MCP — Go 版

Python 版的 Go 重写，使用官方 [MCP Go SDK](https://github.com/modelcontextprotocol/go-sdk) v1.9.1。
**单一二进制、运行期零依赖、零联网**——拷贝 `openobserve-mcp-server` 即可部署。

## 构建

```bash
cd go
go build -trimpath \
  -ldflags "-X github.com/charlesqing/openobserve-mcp-server/internal/version.Version=v0.2.7" \
  -o dist/openobserve-mcp-server ./cmd/openobserve-mcp-server
```

> `-ldflags` 注入版本号（release 流程由 tag 注入）；省略时 `--version` 显示 `dev`。

单二进制双传输：默认 stdio（MCP client 直接指向它），`http` 子命令启动 Streamable HTTP。

交叉编译示例（Linux amd64 / arm64，产物为纯静态二进制，`dist/` 下也有预编译产物）：

```bash
LDFLAGS="-X github.com/charlesqing/openobserve-mcp-server/internal/version.Version=v0.2.7"
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "$LDFLAGS" -o dist/linux-amd64/openobserve-mcp-server ./cmd/openobserve-mcp-server
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags "$LDFLAGS" -o dist/linux-arm64/openobserve-mcp-server ./cmd/openobserve-mcp-server
```

## 运行

stdio（与 Python 版一致，默认模式）：

```bash
./dist/openobserve-mcp-server            # Linux；Windows 为 dist\openobserve-mcp-server.exe
```

Streamable HTTP（`http` 子命令）：

```bash
./dist/openobserve-mcp-server http                      # 127.0.0.1:8000, /mcp
./dist/openobserve-mcp-server http --stateless
```

其他入口：`--version`（两个模式均支持）、`help` 打印用法；未知子命令退出码 2。

### MCP 客户端接入配置

stdio 模式（client 直接拉起二进制）：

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

Streamable HTTP 模式（先启动 `http` 子命令，client 用 url + headers 连接）：

```json
{
  "mcpServers": {
    "openobserve": {
      "url": "http://127.0.0.1:8000/mcp",
      "headers": {
        "Authorization": "Bearer <OO_HTTP_AUTH_TOKEN>"
      }
    }
  }
}
```

> 回环地址 + 未设 token 时 `headers` 可省略；非回环绑定必须设 `OO_HTTP_AUTH_TOKEN`（fail-closed）。

**启动自检**：两个入口启动时都会做一次 best-effort 后端探测（调 `list_organizations`，超时 5s），结果只写 stderr（结构化日志，text 格式示例）：

```
time=... level=INFO msg="startup probe OK" organizations=12
time=... level=WARN msg="startup probe failed: backend unreachable" err=...
```

探测失败**不会**拒绝启动——保证平台可以先注册 server、之后再配好凭据。stdio 模式下探测输出严格走 stderr，不会污染 stdout 的 JSON-RPC 流。

> ⚠️ **远程绑定必须先设 token**：程序以 fail-closed 方式启动——若 `--host` 不是回环地址
> 且未设置 `OO_HTTP_AUTH_TOKEN` 或 `OO_HTTP_ALLOW_UNAUTH=true`，将**拒绝启动**，避免把
> 可执行任意工具的服务裸奔到网络。要远程暴露请这样启动：
>
> ```bash
> OO_HTTP_AUTH_TOKEN=<强随机token> ./dist/openobserve-mcp-server http --host 0.0.0.0 --port 8080
> ```
>
> 前面加 `Authorization: Bearer <token>` 才能访问（`/mcp` 与 `/stream/tools/*` 均要求）。
> 放在 nginx/Caddy 反代后面时也请**始终设置 token**：即使监听 `127.0.0.1`，未设 token 时携带
> `X-Forwarded-For` / `X-Real-IP` / `Forwarded` 的请求会被直接拒绝（403）。

端点：

- `POST /mcp` — 标准 MCP Streamable HTTP（initialize / tools/list / tools/call）
- `GET /health` — 健康检查（JSON）
- `GET /stream/health` — SSE 心跳
- `GET /stream/tools/{name}?arg=value...` — SSE 工具调用（query 参数按工具 schema 自动转换为 int/float/bool）

用真实实例验证（启动服务后，直接用 MCP Streamable HTTP client 或 `curl` 调用 `/mcp`）：

```bash
# 启动（目录在 go/）
OO_CONFIG_FILE=../.env OO_ORG_ID=system OO_HTTP_AUTH_TOKEN=<token> \
  ./dist/openobserve-mcp-server.exe http --port 18080
# 另开终端：initialize 后 tools/list，或带 Bearer token 调 tools/call
```

> 时间参数是**微秒**时间戳；多 org 实例需显式 `OO_ORG_ID`。

## 配置

与 Python 版完全相同的环境变量 / dotenv 文件（优先级：env > dotenv）：

- `OO_BASE_URL`、`OO_ORG_ID`（可选）、`OO_AUTH_MODE`（basic/bearer）
- `OO_USERNAME` / `OO_PASSWORD` 或 `OO_TOKEN`
- `OO_TIMEOUT_SECONDS`（默认 20）、`OO_VERIFY_SSL`（默认 true）
- `OO_CONFIG_FILE`（可选显式配置文件路径）
- dotenv 查找顺序：`OO_CONFIG_FILE` → `./.env`（工作目录，从 `.env.example` 复制）→ `./.env.local` → XDG `~/.config/openobserve-mcp/config.env`（旧版兼容回退）；环境变量始终覆盖文件值

HTTP 额外变量：

- `OO_HTTP_HOST`（默认 127.0.0.1）、`OO_HTTP_PORT`（8000）、`OO_HTTP_MCP_PATH`（/mcp）、`OO_HTTP_STATELESS`
- `OO_HTTP_AUTH_TOKEN` / `OO_HTTP_ALLOW_UNAUTH`（S2 鉴权，fail-closed，见下）
- `OO_HTTP_HEALTH_AUTH`（默认 false；设为 true 则 `/health` 与 `/stream/health` 也要求鉴权）
- `OO_HTTP_METRICS_OFF`（默认 false；设为 true 关闭 `/metrics` 端点）
- `OO_TOOL_TIMEOUT_SECONDS`（每次工具调用的截止时间，默认 120；双入口均支持）

## 日志与审计

两种模式均提供结构化日志与工具调用审计（全部写往 stderr；stdio 的 stdout 保持纯 JSON-RPC）：

- **结构化诊断日志**（`log/slog`）：`OO_LOG_FORMAT=text|json`（默认 text）、`OO_LOG_LEVEL=debug|info|warn|error`（默认 info）。每个 HTTP 请求一条 `http_request`（`method`/`route`/`status`/`duration_ms`/`bytes`/`remote_addr`/`request_id`/`user_agent`，`/health` 与 `/metrics` 降到 debug）；鉴权失败记 `auth_denied`（warn）；启动自检与优雅关闭也是带字段的结构化记录。响应头 `X-Request-Id` 与日志 `request_id` 一致。
- **工具调用审计**：每次工具调用固定一条 JSONL（`event=tool_call`），字段含 `tool`、`status`、`duration_ms`、`resolved_orgs`（实际查询的组织，含默认解析结果与聚合展开）、`args`（字符串截断 512B、整体超 4KB 标记 `_truncated`）、`transport`、`remote_addr`、`request_id`、`session_id`、`user_agent`、`user`、`error`、`version`。默认写 stderr；设 `OO_AUDIT_LOG_FILE=/path/audit.jsonl` 追加写入文件（0600）。审计不受 `OO_LOG_FORMAT`/`OO_LOG_LEVEL` 过滤。
- **上下文贯通**：`/stream/tools/*` 改为进程内 Registry 调度（不再经内部 MCP 会话），工具调用直接继承 HTTP 请求上下文——取消可中止后端查询，审计元数据（`request_id`/`remote_addr`）也能到达工具处理器；未知查询参数返回 400。`/mcp` 的 tool call 从 SDK 暴露的请求头（`CallToolRequest.Extra`）补齐审计元数据。

示例记录与字段说明、轮转建议见根 README「日志与审计」。

## 端点

| 方法 & 路径 | 用途 |
|-------------|------|
| `POST /mcp` | MCP Streamable HTTP（JSON-RPC/SSE） |
| `GET /health` | 存活检查 |
| `GET /metrics` | Prometheus 文本格式指标（工具调用计数/延迟、HTTP 请求计数/延迟；`OO_HTTP_METRICS_OFF=true` 关闭） |
| `GET /stream/health` | SSE 心跳 |
| `GET /stream/tools/{name}?arg=value` | SSE 工具调用（演示端点） |

鉴权策略（fail-closed，**覆盖 `/mcp` 与 `/stream/tools/*` 两个可执行工具的端点**）：
配置 `OO_HTTP_AUTH_TOKEN` 时所有来源须带 `Authorization: Bearer <token>`（常量时间比较）；
未配置 token 时仅直接的本机回环连接可访问，非回环 403；此外未配置 token 时携带
`X-Forwarded-For`/`X-Real-IP`/`Forwarded` 的请求一律 403（防同机反代绕过）；
`OO_HTTP_ALLOW_UNAUTH=true` 显式放开（仅可信网络）。
`/health`、`/stream/health` 默认公开供探针使用，设 `OO_HTTP_HEALTH_AUTH=true` 可一并保护。

其他生产加固：

- **启动检查**：非回环绑定且未设 token/未显式放行 → 拒绝启动（不会裸奔）。
- **优雅关闭**：收到 SIGINT/SIGTERM 后 `Shutdown`（30s 宽限），进行中的工具调用/SSE 流可收尾。
- **超时**：`ReadHeaderTimeout=10s` / `ReadTimeout=60s` / `WriteTimeout=5min` / `IdleTimeout=120s`；SSE 流单独豁免写超时。
- **SSE 约束**：工具名必须在已注册工具白名单内；参数数量 ≤64、键 ≤128B、值 ≤64KiB，超限返回 400。

## 工具（11 个，与 Python 版一致）

`list_streams`、`get_stream_schema`、`search_logs`、`search_around`、`search_values`、
`list_dashboards`、`get_dashboard`、`get_latest_traces`、`list_streams_aggregate`、
`search_logs_aggregate`、`list_organizations`

每个工具的用途与主要入参见根目录 [README 的 Tools 章节](../README.md#tools)。

## 与 Python 版的已知差异

- **列顺序**：columns 输出模式下，Go map 无序，改为按列名排序以保证确定性。**实测对齐**：用真实 OpenObserve 实例（含显式非字母序列的 SQL）验证，上游返回的 JSON 字段本就是字母序，排序结果与预期一致。
- **时间戳位数**：Go 参数为 int64（最大 19 位），Python 版"拒绝 >19 位输入"的路径在 Go 里不可达（类型层面无法表示）。
- **健康检查**：Python 的 `/health` 会列出端点 URL，Go 版只返回状态摘要。
- **CORS / DNS-rebinding**：Go 版未设置 CORS 中间件，也未复刻 `OO_HTTP_CORS` / `OO_HTTP_DISABLE_DNS_REBINDING`（这些由 Python SDK 处理；Go 版 `/mcp` 依赖 SDK 默认安全策略）。

## 安全

- **鉴权覆盖全部工具端点**：`/mcp`（标准 Streamable HTTP）与 `/stream/tools/*`（SSE）统一走 fail-closed 策略；生产部署务必设 `OO_HTTP_AUTH_TOKEN`。
- **启动 fail-closed**：非回环绑定无凭据拒绝启动；`/health` 精简为 `{"status":"ok"}`，不泄露版本/构建信息。
- **响应体上限**：32 MiB 预检（Content-Length）+ 读取后二次校验，超限返回明确错误，不再静默截断成 invalid JSON。
- **org 解析失败可重试**：仅缓存成功的 org 解析结果，后端瞬时抖动不再永久锁定客户端。
- S3 脱敏：`_format_http_error` 不回显后端原始 body，仅取结构化 `message` 并截断；第三方异常只回显类型名。
- `OO_VERIFY_SSL=false` 会设置 `InsecureSkipVerify`（与 Python 版行为一致，仅在内网可信场景使用）。
- `org_id` 路径参数统一 `url.PathEscape`（修复 Python 版 org 未转义的注入面）。
- 时间戳按明确位数段判定（≤10 秒 / 11-13 毫秒 / 14-16 微秒 / 17-19 纳秒），带溢出保护与合理范围校验。

## 验证

```bash
go test ./...
go vet ./...
```

CI（`.github/workflows/go.yml`，Go 1.26）会在每次 push/PR 上跑 gofmt + vet + test，并做 Linux amd64/arm64 + Windows amd64 交叉编译校验。

## 部署

完整部署方式（MCP client 配置、systemd unit、反向代理、Windows）见仓库根 [README.md](../README.md) 的「部署」章节。要点：

- **stdio**：MCP client 直接指向二进制，`OO_CONFIG_FILE` 指向配置文件。
- **Linux 服务化**：systemd + `EnvironmentFile`，SIGTERM 触发 30s 优雅关闭。
- **HTTP 生产**：`OO_HTTP_AUTH_TOKEN`（`openssl rand -hex 32`）必须设置；TLS 交给前面的 nginx/Caddy 终结；反代时后端只监听 `127.0.0.1`，并关闭代理缓冲以支持 SSE/Streamable HTTP。
- **取消传播**：MCP 客户端断开或取消请求会一路中止到底层 OpenObserve HTTP 调用，不会白等超时。
