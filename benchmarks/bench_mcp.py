#!/usr/bin/env python3
"""Benchmark one or more MCP Streamable HTTP servers against each other.

Measures end-to-end tool-call latency (client → MCP server → OpenObserve →
back) plus the per-call overhead by comparing the wall time against the
backend's own `took` field when present. Multiple endpoints can be compared
in one run; each gets the identical workload.

Requires the official MCP Python SDK (no other dependencies):

    uv run --with mcp python benchmarks/bench_mcp.py \
        --url http://mcp-server.internal:8000/mcp \
        --url http://127.0.0.1:18084/mcp \
        --header "Authorization=Bearer $TOKEN" \
        --runs 5

A second header can be passed by repeating --header. Only endpoints that
share the same backend will produce a meaningful comparison — the backend
`took` column shows whether the observed difference comes from the MCP layer
or from OpenObserve itself.
"""

from __future__ import annotations

import argparse
import asyncio
import json
import statistics
import time
from typing import Any

from mcp import ClientSession
from mcp.client.streamable_http import create_mcp_http_client, streamable_http_client


def parse_headers(pairs: list[str]) -> dict[str, str]:
    headers: dict[str, str] = {}
    for item in pairs or []:
        name, sep, value = item.partition("=")
        if not sep:
            raise SystemExit(f"--header expects Name=Value, got: {item!r}")
        headers[name.strip()] = value.strip()
    return headers


def build_args(args: argparse.Namespace) -> dict[str, Any]:
    call_args: dict[str, Any] = json.loads(args.args) if args.args else {}
    if args.time_range_hours:
        now = time.time()
        call_args.setdefault("start_time", int((now - args.time_range_hours * 3600) * 1_000_000))
        call_args.setdefault("end_time", int(now * 1_000_000))
    return call_args


def backend_took(text: str) -> int | None:
    """Extract the backend-reported took (ms) from a search response, if any."""
    try:
        return int(json.loads(text).get("took"))
    except Exception:
        return None


async def bench_endpoint(index: int, args: argparse.Namespace) -> None:
    headers = parse_headers(args.header)
    call_args = build_args(args)
    label = args.label[index] if index < len(args.label) else args.url[index]

    http = create_mcp_http_client(headers=headers, timeout=float(args.timeout))
    async with streamable_http_client(args.url[index], http_client=http) as (read, write):
        async with ClientSession(read, write) as session:
            t0 = time.perf_counter()
            init = await asyncio.wait_for(session.initialize(), args.timeout)
            init_ms = (time.perf_counter() - t0) * 1000

            t1 = time.perf_counter()
            tools = await asyncio.wait_for(session.list_tools(), args.timeout)
            list_ms = (time.perf_counter() - t1) * 1000

            print(f"== [{index + 1}] {label} ==")
            print(f"   server: {init.server_info.name} {init.server_info.version}")
            print(f"   initialize: {init_ms:.0f}ms | tools/list: {list_ms:.0f}ms | {len(tools.tools)} tools")

            if args.tool and args.tool not in {t.name for t in tools.tools}:
                print(f"   ! tool {args.tool!r} not offered by this endpoint; skipping calls\n")
                return

            samples: list[float] = []
            tooks: list[int] = []
            for run in range(1, args.runs + 1):
                t = time.perf_counter()
                try:
                    res = await asyncio.wait_for(
                        session.call_tool(args.tool, call_args), args.timeout
                    )
                except Exception as exc:  # noqa: BLE201 — report and keep going
                    print(f"   run{run}: FAILED {type(exc).__name__}: {str(exc)[:120]}")
                    continue
                ms = (time.perf_counter() - t) * 1000
                samples.append(ms)
                text = res.content[0].text if res.content else ""
                took = backend_took(text)
                if took is not None:
                    tooks.append(took)
                took_note = f" (backend took={took}ms)" if took is not None else ""
                print(f"   run{run}: {ms:.0f}ms{took_note}")

            if samples:
                median = statistics.median(samples)
                mean = statistics.mean(samples)
                backend_note = ""
                if tooks:
                    overhead = statistics.median(samples) - statistics.median(tooks)
                    backend_note = f" | backend median {statistics.median(tooks):.0f}ms | MCP-layer overhead ~{overhead:.0f}ms"
                print(
                    f"   -> median {median:.0f}ms / mean {mean:.0f}ms / "
                    f"min {min(samples):.0f}ms / max {max(samples):.0f}ms{backend_note}\n"
                )


async def main_async(args: argparse.Namespace) -> None:
    for i in range(len(args.url)):
        await bench_endpoint(i, args)


def main() -> None:
    p = argparse.ArgumentParser(
        description="Benchmark MCP Streamable HTTP endpoints for tool-call latency.",
        formatter_class=argparse.RawDescriptionHelpFormatter,
        epilog=__doc__.split("Requires the official")[0],
    )
    p.add_argument("--url", action="append", required=True,
                   help="MCP endpoint URL (repeatable — one per server under test)")
    p.add_argument("--label", action="append", default=[],
                   help="Display name for the --url at the same position (repeatable)")
    p.add_argument("--header", action="append", default=[],
                   help='Extra HTTP header "Name=Value", e.g. Authorization=Bearer abc (repeatable)')
    p.add_argument("--tool", default="list_organizations",
                   help="Tool to call (default: list_organizations, the cheapest read-only call)")
    p.add_argument("--args", default="",
                   help='Tool arguments as JSON, e.g. \'{"sql": "SELECT count(*) FROM \\"s\\""}\'')
    p.add_argument("--time-range-hours", type=float, default=0,
                   help="Add start_time/end_time (microseconds) spanning the last N hours to the tool args")
    p.add_argument("--runs", type=int, default=5,
                   help="Tool calls per endpoint (default 5)")
    p.add_argument("--timeout", type=int, default=60,
                   help="Per-operation timeout in seconds (default 60)")
    args = p.parse_args()

    if len(args.label) > len(args.url):
        p.error("more --label values than --url values")
    asyncio.run(main_async(args))


if __name__ == "__main__":
    main()
