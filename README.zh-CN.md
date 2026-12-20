# OpenObserve MCP Server（Go 版）

[![Docs](https://img.shields.io/badge/docs-GitHub_Pages-2ea043?logo=github&logoColor=white)](https://charlesqing.github.io/openobserve-mcp-server/)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)
[![Release](https://img.shields.io/github/v/release/charlesqing/openobserve-mcp-server)](https://github.com/charlesqing/openobserve-mcp-server/releases)

[English](README.md) | 简体中文

面向 [OpenObserve 社区版](https://openobserve.ai/)的只读 [Model Context Protocol](https://modelcontextprotocol.io/) 服务器，基于官方 [MCP Go SDK](https://github.com/modelcontextprotocol/go-sdk) 构建。

**单一静态二进制。零运行时依赖。启动无需联网。**

## 特性

- 11 个只读工具：streams、schema、日志、traces、dashboards、organizations 及对应聚合变体。
- **一个二进制，两种传输**：`openobserve-mcp-server` 默认走 stdio，`http` 子命令启动 Streamable HTTP（含 SSE 工具端点）。
- 通过 OpenObserve 常规 REST API 对接任意社区版实例——无需原生 `/mcp` 端点。
- 默认安全：HTTP 工具端点 fail-closed 鉴权、常量时间 token 比较、响应体大小上限、错误脱敏。
- **上下文贯通**：客户端断开/取消会一路传播到底层 OpenObserve HTTP 调用并中止请求。
- **启动自检**：启动时 best-effort 探测后端可达性与凭据（仅写 stderr）——失败只告警，绝不阻断。

## 快速开始

```bash
git clone https://github.com/charlesqing/openobserve-mcp-server.git
cd openobserve-mcp-server/go

go build -trimpath \
  -ldflags "-X github.com/charlesqing/openobserve-mcp-server/internal/version.Version=v0.2.7" \
  -o dist/openobserve-mcp-server ./cmd/openobserve-mcp-server
./dist/openobserve-mcp-server --version   # openobserve-mcp-server v0.2.7
```

> 不带 `-ldflags` 构建时 `--version` 显示 `dev`；正式发布应通过 ldflags 注入版本，与 release 流程一致。

复制示例配置并填入你的值：

```bash
cp ../.env.example ../.env
# 编辑 ../.env，然后：
OO_CONFIG_FILE=../.env ./dist/openobserve-mcp-server
```

**预编译二进制发布在 [Releases 页面](https://github.com/charlesqing/openobserve-mcp-server/releases/latest)**，覆盖 Linux（amd64/arm64）与 Windows（amd64）——下载后 `chmod +x` 即可运行；每个压缩包内含 `.env.example` 与 systemd unit 示例。Linux 二进制也随仓库提交在 [`go/dist/linux-amd64/`](go/dist/linux-amd64/) 和 [`go/dist/linux-arm64/`](go/dist/linux-arm64/)，方便直接取用。

## 部署

同一个二进制支持两种传输，按你的客户端类型选择：

- **stdio**：MCP 客户端直接拉起二进制。适合本地客户端（Claude Desktop、Cursor、Cline 等）。无网络暴露，无需管理 token。
- **Streamable HTTP**：二进制作为 HTTP 服务运行，客户端连接 `http(s)://host:port/mcp`。适合共享/远程部署、一个服务供多个客户端使用、以及支持远程 MCP 服务器的客户端。

### 1. stdio 模式（Claude Desktop / Cursor / Cline 等 MCP 客户端）

让 MCP 客户端直接指向二进制：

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

也可以不配文件、直接内联环境变量：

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

### 2. Streamable HTTP 模式（远程 MCP 客户端）

用 `http` 子命令启动服务：

```bash
OO_CONFIG_FILE=/opt/openobserve-mcp/.env \
OO_HTTP_AUTH_TOKEN=$(openssl rand -hex 32) \
  /opt/openobserve-mcp/openobserve-mcp-server http --host 0.0.0.0 --port 8080
```

然后给支持 Streamable HTTP（远程 MCP 服务器）的客户端配置 URL 与鉴权头：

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

本地测试（仅回环地址，无需 token）：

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

HTTP 模式常用 flag 与变量：`--host`（默认 `127.0.0.1`）、`--port`（默认 `8000`）、`--path`（默认 `/mcp`）、`--stateless`（无状态模式）、`OO_HTTP_AUTH_TOKEN`（非回环绑定必须设置——否则拒绝启动）、`OO_HTTP_STATELESS=true`、`OO_HTTP_HEALTH_AUTH=true`。端点：`POST /mcp`、`GET /health`、`GET /healthz`（`/health` 的别名，供 Zabbix 使用）、`GET /stream/health`、`GET /metrics`、`GET /stream/tools/{name}`。

> 生产部署（含反代）请始终设置 `OO_HTTP_AUTH_TOKEN`。未设置 token 时只接受**直接的**本机回环连接：带 `X-Forwarded-For` / `X-Real-IP` / `Forwarded` 头的请求会被拒绝（403），防止"nginx 监听 127.0.0.1 且忘配 token"导致鉴权被绕过。

### 3. Linux 服务器（systemd）

```ini
# /etc/systemd/system/openobserve-mcp-server.service
[Unit]
Description=OpenObserve MCP HTTP server
After=network-online.target

[Service]
Type=simple
User=oo-mcp
WorkingDirectory=/opt/openobserve-mcp
# .env 中同时放 OpenObserve 凭据与 OO_HTTP_AUTH_TOKEN（建议 chmod 600，属主 oo-mcp）
EnvironmentFile=/opt/openobserve-mcp/.env
Environment=OO_LOG_FORMAT=json
Environment=OO_AUDIT_LOG_FILE=/var/log/openobserve-mcp/audit.jsonl
# 前面有 nginx/Caddy 反代时只监听本机回环；要直接对内网提供服务改为 --host 0.0.0.0（仍必须带 token）
ExecStart=/opt/openobserve-mcp/openobserve-mcp-server http --host 127.0.0.1 --port 8080
Restart=on-failure
RestartSec=3
# 安全加固
NoNewPrivileges=true
ProtectSystem=strict
ProtectHome=true
PrivateTmp=true
# 创建并授权 /var/log/openobserve-mcp 给服务用户
LogsDirectory=openobserve-mcp

[Install]
WantedBy=multi-user.target
```

```bash
sudo systemctl daemon-reload && sudo systemctl enable --now openobserve-mcp-server
curl -s http://127.0.0.1:8080/health   # {"status":"ok"}
```

> 不要把 `OO_HTTP_AUTH_TOKEN` 直接写在 unit 的 `Environment=` 里（本机其他用户可 `systemctl cat` 看到）；放在 `EnvironmentFile` 指向的 `.env` 并限制权限即可。

### 4. 反向代理后的 HTTP 模式（生产环境）

- 生成 token：`openssl rand -hex 32` → 写入 `.env` 的 `OO_HTTP_AUTH_TOKEN`；客户端发送 `Authorization: Bearer <token>`。
- 未设 token 时：非回环绑定**拒绝启动**（fail-closed）；回环绑定只接受直接本机连接，带转发头的反代请求返回 403。
- TLS 在 nginx/Caddy 终结，反代到 `127.0.0.1:8080`。后端与 OpenObserve 之间的 TLS 校验由 `OO_VERIFY_SSL` 控制（默认开启，仅可信内网才考虑关闭）。
- `/health` 与 `/healthz` 默认公开供探针使用；设 `OO_HTTP_HEALTH_AUTH=true` 可一并保护（此时探针需带 Bearer token）。
- 优雅关闭：SIGTERM 给进行中的工具调用 / SSE 流 30 秒收尾时间——在 systemd 下天然适配。

nginx 示例（注意关闭缓冲，保证 SSE / Streamable HTTP 流式返回）：

```nginx
location / {
    proxy_pass http://127.0.0.1:8080;
    proxy_http_version 1.1;
    proxy_set_header Host $host;
    proxy_set_header X-Real-IP $remote_addr;
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    proxy_set_header X-Forwarded-Proto $scheme;
    proxy_buffering off;
    proxy_read_timeout 300s;   # 覆盖最长 120s 工具超时
}
```

### 5. Windows

把 `openobserve-mcp-server.exe` 和 `.env` 拷贝到任意目录即可——二进制完全静态。不带参数运行是 stdio 模式，`openobserve-mcp-server.exe http` 是 HTTP 模式。需要常驻 HTTP 服务可用 NSSM 或计划任务。

## 工具

全部 11 个工具均为**只读**——不会修改 stream、dashboard 或组织。单组织工具接受可选 `org_id`（省略时使用配置/默认组织）；两个聚合工具改为接受 `org_ids` 和/或 `all_orgs`。

| 工具 | 用途 | 主要入参 |
|---|---|---|
| `list_streams` | 列出组织内的 stream（默认 `logs`） | `org_id`, `stream_type`, `keyword`, `limit`, `offset`, `sort` |
| `get_stream_schema` | 查看单个 stream 的 schema 与字段预览 | `org_id`, `stream_name`, `fields_limit` |
| `search_logs` | 对日志执行完整 SQL 查询 | `sql`, `start_time`, `end_time`, `limit`, `output_format`, `org_id` |
| `search_around` | 取某条锚点日志前后的记录 | `stream_name`, `key`, `size`, `regions`, `org_id` |
| `search_values` | 查询时间范围内一个或多个字段的去重值 | `stream_name`, `fields`, `start_time`, `end_time`, `filter_query`, `org_id` |
| `list_dashboards` | 列出仪表盘，可按文件夹/标题过滤 | `org_id`, `folder`, `title`, `page_size` |
| `get_dashboard` | 按 id 获取单个仪表盘定义 | `org_id`, `dashboard_id` |
| `get_latest_traces` | 获取 trace stream 中最近的 trace 记录 | `org_id`, `stream_name`, `start_time`, `end_time`, `filter_query`, `size` |
| `list_streams_aggregate` | 一次调用列出多个组织的 stream | `org_ids`, `all_orgs`, `stream_type`, `keyword` |
| `search_logs_aggregate` | 跨多个组织执行同一 SQL 查询并合并结果 | `sql`, `start_time`, `end_time`, `org_ids`, `all_orgs` |
| `list_organizations` | 列出当前凭据可见的所有组织 | `include_raw` |

时间参数（`start_time`、`end_time`、`key`）接受秒/毫秒/微秒/纳秒级的 Unix 时间戳，内部会自动归一化。所有工具都支持 `include_raw` 以附带上游原始响应。聚合工具会展开目标组织并并发查询（最多 50 个 org / 8 个 worker）。

## 配置

| 变量 | 必填 | 说明 |
|---|---|---|
| `OO_BASE_URL` | 是 | OpenObserve 实例的 Base URL |
| `OO_AUTH_MODE` | 是 | `basic` 或 `bearer` |
| `OO_USERNAME` / `OO_PASSWORD` | basic 时 | 登录凭据 |
| `OO_TOKEN` | bearer 时 | Bearer token |
| `OO_ORG_ID` | 否 | 组织 ID；凭据可见多个 org 时必填 |
| `OO_TIMEOUT_SECONDS` | 否 | HTTP 超时，默认 20 |
| `OO_VERIFY_SSL` | 否 | TLS 校验，默认 true |
| `OO_CONFIG_FILE` | 否 | 显式指定 dotenv 配置文件路径 |
| `OO_TOOL_TIMEOUT_SECONDS` | 否 | 单次工具调用截止时间（秒），默认 120，两种模式均生效 |
| `OO_LOG_FORMAT` | 否 | 诊断日志格式：`text`（默认）或 `json` |
| `OO_LOG_LEVEL` | 否 | 诊断日志级别：`debug` / `info`（默认）/ `warn` / `error` |
| `OO_AUDIT_LOG_FILE` | 否 | 工具调用审计 JSONL 文件路径；未设置时写 stderr |

Streamable HTTP 额外变量：

| 变量 | 默认 | 说明 |
|---|---|---|
| `OO_HTTP_AUTH_TOKEN` | 空 | `/mcp` 与 `/stream/tools/*` 的 Bearer token；非回环绑定必须设置，生产（含反代）建议始终设置 |
| `OO_HTTP_HOST` / `OO_HTTP_PORT` | `127.0.0.1` / `8000` | 监听地址与端口（与 `--host`/`--port` 等价） |
| `OO_HTTP_MCP_PATH` | `/mcp` | MCP 挂载路径 |
| `OO_HTTP_STATELESS` | `false` | 无状态会话模式 |
| `OO_HTTP_HEALTH_AUTH` | `false` | 设为 true 时 `/health`、`/healthz`、`/stream/health`、`/metrics` 也要求 token |
| `OO_HTTP_METRICS_OFF` | `false` | 设为 true 关闭 `/metrics` 端点 |
| `OO_HTTP_ALLOW_UNAUTH` | `false` | 显式关闭鉴权（仅可信内网）；非回环绑定无 token 时用它代替拒绝启动 |

> 永远不要提交 `.env`——里面是真实凭据，已被 gitignore。请用 `.env.example` 作为模板。

## 日志与审计

stdio 与 HTTP 两种模式都输出**结构化诊断日志**和**工具调用审计**，全部写往 stderr（stdio 模式下 stdout 是纯 JSON-RPC 通道，绝不混入诊断输出）。

| 变量 | 默认 | 说明 |
|---|---|---|
| `OO_LOG_FORMAT` | `text` | `text` 或 `json`——json 为一行一个 JSON 对象（slog 结构化字段） |
| `OO_LOG_LEVEL` | `info` | `debug` / `info` / `warn` / `error` |
| `OO_AUDIT_LOG_FILE` | 未设置（stderr） | 设置后追加写入该文件（权限 0600）；未设置则输出到 stderr |

### 诊断日志

| 事件 `msg` | 级别 | 主要字段 |
|---|---|---|
| `startup probe OK` / `startup probe failed: backend unreachable` | info / warn | `organizations` 或 `err`（不阻断启动） |
| `OpenObserve MCP HTTP server listening` | info | `addr`、`mcp_path` |
| `http_request`（每请求一条） | info（`/health`、`/healthz`、`/metrics` 为 debug） | `method`、`route`（归一化，未知路径记 `/other`）、`status`、`duration_ms`、`bytes`、`remote_addr`、`request_id`、`user_agent` |
| `auth_denied` | warn | `route`、`reason`（`unauthorized` / `forbidden`）、`remote_addr`、`request_id`、`user_agent` |
| `shutting down gracefully` / `http server failed` | info / error | `grace` 或 `err` |

`Authorization` token **永不写入任何日志或审计记录**。

### Zabbix 监控

仓库提供可直接导入的 Zabbix 7.0 模板：`deploy/zabbix/zbx-template-openobserve-mcp-server.yaml`。模板用 HTTP agent 抓取 `/healthz` 与 `/metrics`，再派生工具与 HTTP 路由发现、调用速率、平均延迟、错误率和可用性触发器。导入路径：*数据采集 → 模板 → 导入*；随后链接到指向 MCP 实例的主机，并把 `{$OO_MCP.PORT}` 设为实际端口（生产为 `18080`）。MCP 主机无需安装 Zabbix agent。

### 工具调用审计

每次工具调用固定产生**一条 JSONL 记录**，不受 `OO_LOG_FORMAT` / `OO_LOG_LEVEL` 影响（满足审计留存要求）。下方示例的 `version` 字段来自早期构建的抓样，该字段始终记录实际产生日志的二进制版本：

```json
{"ts":"2026-12-17T09:57:50.7072094+08:00","event":"tool_call","tool":"search_logs","status":"ok","duration_ms":25.661,"resolved_orgs":["system"],"args":{"sql":"SELECT count(*) FROM \"e9_oa_linuxlog\"","org_id":"system"},"transport":"http","remote_addr":"10.0.0.8:59256","request_id":"dfd952d2a0ae5393","session_id":"SLQGBBLRFECF7H7D4FRAN7RGUY","user_agent":"mcp-client/1.0","user":"oo-mcp","version":"v0.2.6"}
```

| 字段 | 说明 |
|---|---|
| `tool` / `status` / `duration_ms` | 调用的工具、`ok`/`error`、总耗时 |
| `resolved_orgs` | **实际查询的组织**：单组织工具包含默认解析结果（未传 `org_id` 时也记录真实目标）；聚合工具为展开后的全部 org 列表 |
| `args` | 实际入参（字符串截断到 512 字节且不切分 UTF-8；整个对象超 4 KiB 时替换为 `{"_truncated":true,"_bytes":N}`） |
| `transport` | `http` 或 `stdio` |
| `remote_addr` | 调用方地址；反向代理后取 `X-Forwarded-For` 首跳，其次 `X-Real-IP`，否则 TCP 对端地址 |
| `request_id` / `session_id` | 与访问日志关联的请求 ID、MCP 会话 ID |
| `user` / `user_agent` | 运行服务的本机系统用户、客户端 UA |
| `error` | 仅失败时出现（使用脱敏后的错误文本） |

**关联与实现要点**：

- HTTP 每个响应带 `X-Request-Id` 头，与 `http_request` 日志、审计记录中的 `request_id` 一致；审计按 `tool`/`request_id` 可回查到具体 HTTP 请求。
- `/stream/tools/*` 的 SSE 端点在进程内直接调度工具（不再经内部 MCP 会话），请求取消和审计元数据（请求 ID、来源地址）能直达工具处理器；未知参数返回 400。
- `/mcp` 的 tool call 由 SDK 处理，审计从 `CallToolRequest.Extra` 的 HTTP 头补齐 `request_id`、`session_id`、`user_agent` 与代理转发头。
- 未内置文件轮转或 SIGHUP 重开：要么使用 systemd journald（不设 `OO_AUDIT_LOG_FILE`），要么用 `logrotate` 的 `copytruncate`（如示例 systemd unit 的 `LogsDirectory=openobserve-mcp` + `/var/log/openobserve-mcp/audit.jsonl`）。

## 文档

- [Go 版完整文档](go/README.md)——构建、传输模式、端点、安全说明，以及与此前 Python 实现的已知差异。
- [基准测试](benchmarks/README.md)——可复现的 MCP 延迟基准脚本；Go 重写将 MCP 层开销较 Python 实现降低约 3.5 倍。
- [更新日志](CHANGELOG.md)——版本历史。
- [贡献指南](CONTRIBUTING.md)——开发环境、测试、PR 与发布流程。

## 许可证

MIT——详见 [LICENSE](LICENSE)。
