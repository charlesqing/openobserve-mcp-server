# 基准测试

`bench_mcp.py` 用于测量 MCP Streamable HTTP 服务器的端到端工具调用延迟，并借助响应中的 `took` 字段把 MCP 层开销从 OpenObserve 后端耗时中剥离出来。用它对比部署在同一后端前的两个服务器——例如本仓库的 Go 实现与旧部署。

## 用法

需要 Python 3.12+ 和官方 MCP SDK（无其他依赖）：

```bash
uv run --with mcp python benchmarks/bench_mcp.py \
  --url http://127.0.0.1:18084/mcp \
  --header "Authorization=Bearer <token>" \
  --tool search_logs \
  --args '{"sql": "SELECT count(*) AS cnt FROM \"e9_oa_linuxlog\"", "org_id": "system"}' \
  --time-range-hours 24 \
  --runs 5
```

每个待测服务器传一次 `--url`，即可在同一次运行中完成对比（各端点获得完全相同的工作负载与输出格式）。需要鉴权的端点可重复传 `--header`。

- `--time-range-hours N` 会附加覆盖最近 N 小时的微秒级 `start_time`/`end_time`——`search_logs` 等工具需要。
- `backend took` 列来自 OpenObserve 本身；wall 时间与 `took` 的差值即 MCP 层开销。
- 时间戳接受秒/毫秒/微秒/纳秒，脚本统一归一化为微秒。

## 实测结果（2026-12-15，真实实例）

同一 OpenObserve 后端（11 个 org）、同样的 `e9_oa_linuxlog` 24 小时 count 查询，各跑 5 次：

| 服务器 | search_logs 中位数 | 后端 took 中位数 | MCP 层开销 |
|---|---|---|---|
| Python 实现（v1.30.0 部署） | 95 ms | 25 ms | ~70 ms |
| **Go 实现（本仓库，v0.2.6）** | **44 ms** | 24 ms | **~20 ms** |

同时测得：`initialize` 39ms → 6ms，`tools/list` 78ms → 18ms，冷启动 `list_organizations` 413ms → 53ms。两侧后端完全相同——全部差距来自 MCP 代理层。

> 表中的 `v0.2.6` 是测量当时的版本，属历史实测记录；当前版本请见仓库根目录 README 与 Releases 页面。

## 说明

- 此处延迟包含 Python 基准客户端自身的 HTTP 处理开销，会同等轻微抬高所有端点的数值；相对比较依然有效。
- `list_organizations`（默认工具）是很好的预热探针；想要更稳定的中位数可用 `--runs 10` 或更多。
