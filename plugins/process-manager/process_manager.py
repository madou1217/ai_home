#!/usr/bin/env python3
"""AIH process manager plugin.

This file has two run modes:

* No CLI arguments and stdin is a pipe: line-delimited JSON-RPC for the AIH
  process plugin host (prepare / activate / invoke / status / ping / dispose).
* CLI arguments, or an interactive terminal: render a process tree directly.

Read actions only observe. Stopping a process requires explicit confirmation.
"""

from __future__ import annotations

import argparse
import json
import math
import os
import platform
import re
import shutil
import signal
import socket
import subprocess
import sys
import time
from datetime import datetime

PLUGIN_ID = "aih.process-manager"
CONTRIBUTION_ID = "aih.process-manager.command"
VERSION = "0.3.5"

DEFAULT_SAMPLE_MS = 300
DEFAULT_MAX_DEPTH = 24
DEFAULT_MAX_NODES = 400
DEFAULT_ORPHAN_LIMIT = 8
NODE_IMAGES = ("node", "nodejs")

PROCESS_LINE = re.compile(r"^\s*(\d+)\s+(\d+)\s+([0-9.]+)\s+(\d+)\s+(\S+)\s+(.*)$")
CPU_TIME_LINE = re.compile(r"^\s*(\d+)\s+(.+)$")
# Process listings can contain quoted arguments, or even a truncated quote.
SECRET_VALUE = r'''(?:"(?:[^"\\]|\\.)*(?:"|$)|'(?:[^'\\]|\\.)*(?:'|$)|\S+)'''
SECRET_FLAG = re.compile(
    r"(?i)((?:--?|/)(?:api[-_]?key|token|secret|password|passwd|authorization|management[-_]?key)(?:\s*=\s*|\s+))"
    r"(?:(?:bearer|basic)\s+)?" + SECRET_VALUE
)
BEARER_TOKEN = re.compile(r"(?i)\bBearer\s+" + SECRET_VALUE)
TOKEN_SHAPE = re.compile(r"\b(?:sk-[A-Za-z0-9_-]{12,}|gh[pousr]_[A-Za-z0-9]{20,}|xox[abp]-[A-Za-z0-9-]{10,})\b")
QUERY_TOKEN = re.compile(r"(?i)\b(access_token|refresh_token|id_token)=([^&\s]+)")

CONFIG = {}
HOST_RPC = None  # Only the actual hosted stdio mode sets this.
HOST_SNAPSHOT = None

ACTIONS = ("tree", "list", "orphans", "inspect", "describe", "stop")


def log(message: str) -> None:
    try:
        sys.stderr.write(f"[{PLUGIN_ID}] {message}\n")
        sys.stderr.flush()
    except Exception:
        pass


def clamp_int(value, low: int, high: int, fallback: int) -> int:
    try:
        number = int(value)
    except (TypeError, ValueError):
        return fallback
    return max(low, min(high, number))


def truthy(value, default: bool = True) -> bool:
    if value is None:
        return default
    if isinstance(value, bool):
        return value
    return str(value).strip().lower() not in ("0", "false", "no", "off", "")


def human_bytes(value) -> str:
    try:
        number = float(value)
    except (TypeError, ValueError):
        number = 0.0
    units = ["B", "KB", "MB", "GB", "TB"]
    for unit in units:
        if number < 1024 or unit == units[-1]:
            if unit == "B":
                return f"{int(number)} B"
            return f"{number:.1f} {unit}"
        number /= 1024.0
    return f"{number:.1f} TB"


def physical_memory_bytes() -> int:
    try:
        return int(os.sysconf("SC_PAGE_SIZE")) * int(os.sysconf("SC_PHYS_PAGES"))
    except (AttributeError, OSError, ValueError):
        return 0


def ps_binary() -> str:
    if platform.system() == "Darwin":
        return "/bin/ps"
    return shutil.which("ps") or "ps"


def parse_elapsed(value: str) -> int:
    """Parse ps etime: MM:SS, HH:MM:SS, or DD-HH:MM:SS."""
    match = re.match(r"^(?:(\d+)-)?(?:(\d+):)?(\d+):(\d+)$", value.strip())
    if not match:
        return 0
    days = int(match.group(1) or 0)
    hours = int(match.group(2) or 0)
    minutes = int(match.group(3))
    seconds = int(match.group(4))
    return days * 86400 + hours * 3600 + minutes * 60 + seconds


def parse_cpu_time(value: str) -> float:
    """Parse ps time: [[dd-]hh:]mm:ss.cc."""
    text = value.strip()
    days = 0
    if "-" in text:
        day_part, text = text.split("-", 1)
        try:
            days = int(day_part)
        except ValueError:
            days = 0
    parts = text.split(":")
    try:
        if len(parts) == 3:
            hours, minutes, seconds = int(parts[0]), int(parts[1]), float(parts[2])
        elif len(parts) == 2:
            hours, minutes, seconds = 0, int(parts[0]), float(parts[1])
        else:
            return 0.0
    except ValueError:
        return 0.0
    return days * 86400.0 + hours * 3600.0 + minutes * 60.0 + seconds


def _is_collector(command: str) -> bool:
    return "pid=,ppid=,pcpu=,rss=,etime=,args=" in command


def collect_windows() -> list[dict]:
    script = (
        "Get-CimInstance Win32_Process | "
        "Select-Object ProcessId,ParentProcessId,WorkingSetSize,Name,CommandLine | "
        "ConvertTo-Json -Compress"
    )
    output = subprocess.check_output(
        ["powershell.exe", "-NoProfile", "-NonInteractive", "-Command", script],
        text=True,
        errors="replace",
        timeout=20,
    )
    data = json.loads(output or "[]")
    if isinstance(data, dict):
        data = [data]
    processes = []
    for item in data:
        if not isinstance(item, dict):
            continue
        pid = int(item.get("ProcessId") or 0)
        ppid = int(item.get("ParentProcessId") or 0)
        if pid <= 0:
            continue
        # CIM can report the image and parent even when argv is inaccessible.
        image = (item.get("Name") or "").lower()
        command = (item.get("CommandLine") or "").replace("\ufffd", "?")
        processes.append(
            {
                "pid": pid,
                "ppid": ppid,
                "image": image[:-4] if image.endswith(".exe") else image,
                "pcpu": 0.0,
                "rssKb": int(int(item.get("WorkingSetSize") or 0) / 1024),
                "etime": "?",
                "args": command,
            }
        )
    return processes


def process_image_reader():
    """Read the executable, never infer a runtime from argv, a role or a path fragment."""
    if sys.platform == "darwin":
        try:
            import ctypes
            pidpath = ctypes.CDLL("/usr/lib/libproc.dylib").proc_pidpath
            buf = ctypes.create_string_buffer(4096)
        except (ImportError, OSError, AttributeError):
            return lambda pid: ""

        def darwin_image(pid):
            if pidpath(pid, buf, len(buf)) <= 0:
                return ""
            return os.path.basename(os.fsdecode(buf.value))

        return darwin_image

    def proc_image(pid):
        try:
            image = os.path.basename(os.readlink(f"/proc/{pid}/exe"))
            suffix = " (deleted)"
            return image[:-len(suffix)] if image.endswith(suffix) else image
        except OSError:
            # A short-lived or inaccessible process is unknown, not evidence of Node.
            return ""

    return proc_image


def collect_processes() -> list[dict]:
    global HOST_SNAPSHOT
    if HOST_RPC is not None:
        HOST_SNAPSHOT = HOST_RPC.snapshot()
        rows = []
        for item in HOST_SNAPSHOT["processes"]:
            if not isinstance(item, dict):
                raise RuntimeError("plugin_host_process_query_failed")
            rows.append({
                "pid": int(item["pid"]), "ppid": int(item["ppid"]),
                "image": str(item.get("image") or ""),
                "pcpu": float(item["pcpu"]), "rssKb": int(item["rssKb"]),
                "etime": str(item["etime"]), "args": str(item["argsRedacted"]),
                "cpuTimeSeconds": float(item["cpuTimeSeconds"]),
                "cpuSource": "ps.pcpu_lifetime_average", "cpuSampleStatus": "not_requested",
            })
        return rows
    if platform.system() == "Windows":
        return collect_windows()
    argv = [ps_binary(), "-axo", "pid=,ppid=,pcpu=,rss=,etime=,args="]
    if platform.system() == "Darwin":
        argv.append("-ww")
    output = subprocess.check_output(argv, text=True, errors="replace", timeout=15)
    processes = []
    image_for = process_image_reader()
    for line in output.splitlines():
        match = PROCESS_LINE.match(line)
        if not match:
            continue
        command = match.group(6).replace("\ufffd", "?")
        if not command or _is_collector(command):
            continue
        pid = int(match.group(1))
        processes.append(
            {
                "pid": pid,
                "ppid": int(match.group(2)),
                "image": image_for(pid),
                "pcpu": float(match.group(3) or 0),
                "rssKb": int(match.group(4) or 0),
                "etime": match.group(5),
                "args": command,
            }
        )
    return processes


def read_cpu_times() -> dict[int, float]:
    if platform.system() == "Windows":
        return {}
    argv = [ps_binary(), "-axo", "pid=,time="]
    try:
        output = subprocess.check_output(argv, text=True, errors="replace", timeout=10)
    except Exception as exc:
        log("read cpu times failed: " + type(exc).__name__)
        return {}
    times = {}
    for line in output.splitlines():
        match = CPU_TIME_LINE.match(line)
        if not match:
            continue
        try:
            times[int(match.group(1))] = parse_cpu_time(match.group(2))
        except ValueError:
            continue
    return times


def host_sample_window(snapshot: dict) -> tuple[int, int]:
    """Actual metric-query bounds from the same original host/parent pipe."""
    window = snapshot.get("metricsWindow") if isinstance(snapshot, dict) else None
    if not isinstance(window, dict) or window.get("clock") != "original-parent-host-monotonic":
        raise RuntimeError("plugin_host_process_sample_unknown")
    start, end = window.get("startNs"), window.get("endNs")
    if (type(start) is not int or type(end) is not int
            or not 0 <= start < end <= 2**63 - 1):
        raise RuntimeError("plugin_host_process_sample_unknown")
    return start, end


def cpu_metadata(process: dict) -> dict:
    if HOST_RPC is None:
        return {}
    return {"cpuSource": process["cpuSource"], "cpuSampleStatus": process["cpuSampleStatus"]}


def sample_cpu(processes: list[dict], interval_ms: int) -> None:
    """Approximate sampled CPU; hosted denominator uses actual query windows."""
    if interval_ms <= 0 or platform.system() == "Windows":
        return
    if HOST_RPC is not None:
        first_start, first_end = host_sample_window(HOST_SNAPSHOT)
        # Requested sleep only schedules the second of this parent's two calls.
        # It is NOT the elapsed denominator and cannot attest atomic PID identity.
        time.sleep(interval_ms / 1000.0)
        after = {item["pid"]: item for item in collect_processes()}
        second_start, second_end = host_sample_window(HOST_SNAPSHOT)
        elapsed_twice_ns = second_start + second_end - first_start - first_end
        seconds = elapsed_twice_ns / 2_000_000_000.0
        if second_start < first_end or not math.isfinite(seconds) or seconds <= 0:
            raise RuntimeError("plugin_host_process_sample_unknown")
        fallback = 0
        for item in processes:
            following = after.get(item["pid"])
            reason = "process_missing_or_changed"
            if (following is not None and following["ppid"] == item["ppid"]
                    and following["image"] == item["image"]):
                start, end = item["cpuTimeSeconds"], following["cpuTimeSeconds"]
                if math.isfinite(start) and math.isfinite(end) and 0 <= start <= end:
                    value = (end - start) / seconds * 100.0
                    if math.isfinite(value):
                        item["cpuNow"] = round(value, 1)
                        item["cpuSource"] = "host_observed_window_midpoints_approx"
                        item["cpuSampleStatus"] = "approximate_non_atomic"
                        continue
                reason = "counter_invalid_or_decreased"
            # An absent/reused PID or counter reset is not zero sampled CPU.
            # Display the first snapshot's explicit lifetime-average fallback.
            item["cpuSampleStatus"] = "unknown_" + reason
            fallback += 1
        HOST_SNAPSHOT["cpuSample"] = {
            "source": "host_observed_window_midpoints_approx",
            "clock": "original-parent-host-monotonic",
            "firstWindowNs": [first_start, first_end],
            "secondWindowNs": [second_start, second_end],
            "observedIntervalSeconds": seconds,
            "atomic": False, "fallbackToLifetimeAverage": fallback,
        }
        HOST_SNAPSHOT["warnings"].append("cpu_sample_non_atomic_window_midpoints_not_pid_identity_attestation")
        if fallback:
            HOST_SNAPSHOT["warnings"].append("cpu_sample_unknown_rows_use_labelled_lifetime_average")
        return
    before = read_cpu_times()
    time.sleep(interval_ms / 1000.0)
    after = read_cpu_times()
    second = max(interval_ms, 1) / 1000.0
    for process in processes:
        start = before.get(process["pid"])
        end = after.get(process["pid"])
        if start is None or end is None:
            continue
        delta = end - start
        if delta < 0:
            delta = 0.0
        process["cpuNow"] = round(delta / second * 100.0, 1)


def executable_name(command: str) -> str:
    text = (command or "").strip()
    if not text:
        return "?"
    if text.startswith('"'):
        end = text.find('"', 1)
        if end > 0:
            return os.path.basename(text[1:end])
    # Only the basename after the bundle marker matters. Searching for a
    # variable-length prefix retries every suffix of long non-bundle argv.
    app_path = re.search(r".\.app/Contents/MacOS/(\S+)", text)
    if app_path:
        return os.path.basename(app_path.group(1))
    token = text.split(None, 1)[0]
    return os.path.basename(token)


def is_aih_process(process: dict) -> bool:
    command = process["args"]
    if process.get("image") in ("aih-server", "aih-go", "aih", "ai-home"):
        return True
    if "AI Home.app" in command or "/ai-home" in command:
        return True
    if "aih-server" in command and re.search(r"(^|[\s/])aih-server(\s|$)", command):
        return True
    if "aih-go" in command and re.search(r"(^|[\s/])aih-go(\s|$)", command):
        return True
    if re.search(r"(^|[\s/])aih(\s|$)", command):
        return True
    if "aih-tmux-" in command:
        return True
    if "/.ai_home/plugins/" in command or "/.ai_home/apps/" in command or "/.ai_home/run/" in command:
        return True
    if "/ai_home/lib/plugins/host/" in command:
        return True
    if "desktop-commander" in command and "/.ai_home/" in command:
        return True
    return False


def role_of(process: dict) -> str:
    command = process["args"]
    image = process.get("image")
    executable = image or executable_name(command)
    if "aih-tmux-" in command and (executable == "tmux" or executable_name(command) == "tmux"):
        return "tmux · aih"
    if not image:
        return "未识别"
    if executable == "ai-home":
        return "AI Home"
    if image == "aih-server":
        if " __codex-local-app-server" in command:
            return "Go · Codex 本地桥"
        if re.search(r"\s__[a-z-]+(?:\s|$)", command):
            return "Go · aih-server 辅助进程"
        return "Go · aih-server"
    if executable == "aih-go":
        return "aih-go · tmux-pane" if "__tmux-pane" in command else "aih-go"
    if executable == "aih":
        return "aih CLI"
    if image in NODE_IMAGES:
        if "host-entry.mjs" in command:
            return "node · plugin-host"
        if re.search(r'[/\\]mcp[/\\]server\.mjs(?:"|\s|$)', command):
            return "node · MCP"
        if "desktop-commander" in command:
            return "node · desktop-commander" + (" · supervisor" if "supervisor.mjs" in command else "")
        if "launcher.js" in command:
            return "node · launcher.js"
        for tool in ("vite", "esbuild", "pnpm", "xcodebuildmcp"):
            if tool in command:
                return "node · " + tool
        return "node"
    if executable.lower().startswith("python"):
        if "process_manager.py" in command:
            return "process-manager"
        if "connector.py" in command:
            return "plugin · connector.py"
    return executable or "?"


def redact(command: str) -> str:
    text = SECRET_FLAG.sub(r"\1***", command)
    text = BEARER_TOKEN.sub("Bearer ***", text)
    text = QUERY_TOKEN.sub(lambda m: m.group(1) + "=***", text)
    text = TOKEN_SHAPE.sub("***", text)
    return text


def short_command(command: str, limit: int = 240) -> str:
    text = re.sub(r"\s+", " ", command or "").strip()
    text = redact(text).replace("\ufffd", "?")
    if len(text) > limit:
        text = text[: limit - 1] + "…"
    return text


def has_aih_ancestor(process: dict, by_pid: dict[int, dict]) -> bool:
    seen = set()
    parent = by_pid.get(process["ppid"])
    while parent and parent["pid"] not in seen:
        if parent["aih"]:
            return True
        seen.add(parent["pid"])
        parent = by_pid.get(parent["ppid"])
    return False


def build_model(processes: list[dict], exclude_pids=None) -> tuple[dict, list[dict]]:
    exclude = set(exclude_pids or ())
    by_pid = {}
    for process in processes:
        if process["pid"] in exclude:
            continue
        process["cpu"] = float(process.get("cpuNow", process["pcpu"]))
        process["cpuAvg"] = float(process["pcpu"])
        process["rssBytes"] = int(process["rssKb"]) * 1024
        process["elapsedSeconds"] = parse_elapsed(process["etime"])
        process["role"] = role_of(process)
        process["aih"] = is_aih_process(process)
        process["children"] = []
        by_pid[process["pid"]] = process
    for process in by_pid.values():
        parent = by_pid.get(process["ppid"])
        process["parentPid"] = process["ppid"]
        process["parentRole"] = parent["role"] if parent else ("launchd" if process["ppid"] == 1 else "?")
        if parent:
            parent["children"].append(process)
    for process in by_pid.values():
        process["children"].sort(key=lambda child: (-child["rssBytes"], child["pid"]))
    roots = []
    for process in by_pid.values():
        if not process["aih"]:
            continue
        if has_aih_ancestor(process, by_pid):
            continue
        roots.append(process)
    roots.sort(key=lambda root: (-root["rssBytes"], root["pid"]))
    return by_pid, roots


def flatten_tree(roots: list[dict], max_depth: int, max_nodes: int) -> tuple[list[dict], list[dict], int]:
    rows: list[dict] = []
    dropped = [0]

    def walk(node: dict, depth: int, root_pid: int):
        if len(rows) >= max_nodes:
            dropped[0] += 1
            return None
        row = {
            "pid": node["pid"],
            "ppid": node["ppid"],
            "parentPid": node.get("parentPid", node["ppid"]),
            "parentRole": node.get("parentRole", "?"),
            "depth": depth,
            "rootPid": root_pid,
            "role": node["role"],
            "cpu": round(node["cpu"], 1),
            "cpuAvg": round(node["cpuAvg"], 1),
            **cpu_metadata(node),
            "rssBytes": node["rssBytes"],
            "rss": human_bytes(node["rssBytes"]),
            "etime": node["etime"],
            "elapsedSeconds": node["elapsedSeconds"],
            "command": short_command(node["args"]),
            "aih": node["aih"],
            "children": [],
        }
        rows.append(row)
        if depth >= max_depth:
            dropped[0] += len(node["children"])
            return row
        for child in node["children"]:
            child_row = walk(child, depth + 1, root_pid)
            if child_row is not None:
                row["children"].append(child_row)
        return row

    root_rows = []
    for root in roots:
        root_rows.append(walk(root, 0, root["pid"]))
    return [row for row in root_rows if row is not None], rows, dropped[0]


def is_orphan_candidate(process: dict) -> bool:
    # PID 1 can also launch services directly. A runtime or provider name
    # alone says nothing about who launched it. A cropped AIH root is not
    # an orphan either, even when the caller requested only a few rows.
    if process["ppid"] != 1 or process.get("aih"):
        return False
    return "/.ai_home/" in process["args"].replace("\\", "/")


def collect_orphans(processes: list[dict], reachable: set[int], limit: int) -> list[dict]:
    items = []
    for process in processes:
        if process["pid"] in reachable:
            continue
        if not is_orphan_candidate(process):
            continue
        items.append(
            {
                "pid": process["pid"],
                "ppid": process["ppid"],
                "role": process.get("role") or role_of(process),
                "cpu": round(float(process.get("cpuNow", process["pcpu"])), 1),
                **cpu_metadata(process),
                "rssBytes": int(process["rssKb"]) * 1024,
                "rss": human_bytes(int(process["rssKb"]) * 1024),
                "etime": process["etime"],
                "command": short_command(process["args"], 160),
            }
        )
    items.sort(key=lambda item: (-item["rssBytes"], item["pid"]))
    return items[:limit] if limit > 0 else []


def aggregate_cpu_metadata(rows: list[dict]) -> dict:
    """Describe precisely the rows whose CPU values build_summary sums."""
    if HOST_RPC is None:
        return {}
    sampled = sum(row.get("cpuSource") == "host_observed_window_midpoints_approx"
                  and row.get("cpuSampleStatus") == "approximate_non_atomic" for row in rows)
    fallback_statuses = ("unknown_process_missing_or_changed", "unknown_counter_invalid_or_decreased")
    lifetime_statuses = ("not_requested", *fallback_statuses)
    lifetime = sum(row.get("cpuSource") == "ps.pcpu_lifetime_average"
                   and row.get("cpuSampleStatus") in lifetime_statuses for row in rows)
    fallback = sum(row.get("cpuSource") == "ps.pcpu_lifetime_average"
                   and row.get("cpuSampleStatus") in fallback_statuses for row in rows)
    unknown = len(rows) - sampled - lifetime
    if not rows:
        source, status = "none", "empty"
    elif unknown:
        source, status = "mixed_or_unknown", "unknown_source"
    elif fallback:
        source = "mixed_sampled_and_lifetime_average" if sampled else "ps.pcpu_lifetime_average"
        status = ("mixed_unknown_with_lifetime_fallback" if sampled or lifetime > fallback
                  else "unknown_with_lifetime_fallback")
    elif sampled == len(rows):
        source, status = "host_observed_window_midpoints_approx", "approximate_non_atomic"
    elif lifetime == len(rows):
        source, status = "ps.pcpu_lifetime_average", "lifetime_average"
    else:
        source, status = "mixed_sampled_and_lifetime_average", "mixed_non_atomic"
    sample = (HOST_SNAPSHOT or {}).get("cpuSample") or {}
    return {
        "cpuSource": source, "cpuSampleStatus": status,
        "cpuSampledRows": sampled, "cpuLifetimeAverageRows": lifetime,
        "cpuFallbackRows": fallback, "cpuUnknownRows": unknown,
        "cpuObservedIntervalSeconds": sample.get("observedIntervalSeconds", 0.0),
        "cpuSampleClock": sample.get("clock", "not_sampled"),
    }


def build_summary(processes: list[dict], rows: list[dict], roots: list[dict], orphans: list[dict], dropped: int) -> dict:
    reachable = {row["pid"] for row in rows}
    non_aih = [process for process in processes if process["pid"] not in reachable]
    non_aih_nodes = [p for p in non_aih if p.get("image") in NODE_IMAGES]
    tree_images = [p.get("image") for p in processes if p["pid"] in reachable]
    largest = max(rows, key=lambda row: row["rssBytes"], default=None)
    largest_non_aih_node = max(non_aih_nodes, key=lambda process: process["rssKb"], default=None)
    return {
        "totalProcesses": len(processes),
        "aihProcesses": len(rows),
        "roots": len(roots),
        "nodeCountSource": "ps.comm" if HOST_RPC is not None else "executable",
        "nodeProcesses": sum(image in NODE_IMAGES for image in tree_images),
        "unidentifiedProcesses": sum(not image for image in tree_images),
        "cpu": round(sum(row["cpu"] for row in rows), 1),
        "cpuAvg": round(sum(row["cpuAvg"] for row in rows), 1),
        **aggregate_cpu_metadata(rows),
        "rssBytes": sum(row["rssBytes"] for row in rows),
        "rss": human_bytes(sum(row["rssBytes"] for row in rows)),
        "systemMemoryBytes": physical_memory_bytes(),
        "systemMemory": human_bytes(physical_memory_bytes()),
        "orphanCount": len(orphans),
        "nonAihProcesses": len(non_aih),
        "nonAihNodeProcesses": len(non_aih_nodes),
        "nonAihNodeRssBytes": sum(int(process["rssKb"]) * 1024 for process in non_aih_nodes),
        "nonAihNodeRss": human_bytes(sum(int(process["rssKb"]) * 1024 for process in non_aih_nodes)),
        "truncated": dropped,
        "largest": None if largest is None else {
            "pid": largest["pid"],
            "role": largest["role"],
            "rss": largest["rss"],
            "etime": largest["etime"],
            "command": largest["command"],
        },
        "largestNonAihNode": None if largest_non_aih_node is None else {
            "pid": largest_non_aih_node["pid"],
            "role": largest_non_aih_node.get("role") or role_of(largest_non_aih_node),
            "rss": human_bytes(int(largest_non_aih_node["rssKb"]) * 1024),
            "etime": largest_non_aih_node["etime"],
            "command": short_command(largest_non_aih_node["args"], 140),
        },
    }


def ancestry_of(process: dict, by_pid: dict[int, dict]) -> list[dict]:
    chain = []
    seen = set()
    current = process
    while current and current["pid"] not in seen and len(chain) < 32:
        chain.append(
            {
                "pid": current["pid"],
                "ppid": current["ppid"],
                "role": current["role"],
                "rss": human_bytes(current["rssBytes"]),
            }
        )
        seen.add(current["pid"])
        current = by_pid.get(current["ppid"])
    return chain


def describe() -> dict:
    text = "\n".join(
        [
            "aih.process-manager · 进程树",
            "",
            "动作：",
            "  tree       aih 进程及其全部后代，按树渲染（默认）",
            "  list       同一批进程的扁平表",
            "  orphans    树外引用 .ai_home 路径的 ppid=1 进程（来源未确认）",
            "  inspect    查看单进程与其父链（需要 pid）",
            ("  stop       托管只读模式未授权结束进程" if HOST_RPC is not None else
             "  stop       结束一个进程及其后代（需要 confirmed；保护进程拒绝）"),
            "  describe   本说明",
            "",
            ("边界：托管模式仅有当前用户进程快照读权；所有结束操作均未授权。" if HOST_RPC is not None else
             "边界：tree/list/orphans/inspect 只读；stop 只允许非保护进程。"),
        ]
    )
    return {
        "schemaVersion": 1,
        "ok": True,
        "action": "describe",
        "pluginId": PLUGIN_ID,
        "version": VERSION,
        "actions": [
            {"id": "tree", "label": "进程树", "params": ["includeOrphans", "sampleMs", "maxDepth", "maxNodes", "compact"]},
            {"id": "list", "label": "扁平列表", "params": ["includeOrphans", "sampleMs"]},
            {"id": "orphans", "label": "未归属候选", "params": ["orphanLimit"]},
            {"id": "inspect", "label": "单进程详情", "params": ["pid"]},
            {"id": "stop", "label": "结束进程及其后代", "params": ["pid", "confirmed"]},
            {"id": "describe", "label": "说明"},
        ],
        "scope": "只列出 aih 进程及其后代；树外候选需同时满足 ppid=1 和命令含 .ai_home 路径。",
        "text": text,
    }


def execute_stop(options: dict) -> dict:
    if HOST_RPC is not None:
        return {"schemaVersion": 1, "ok": False, "action": "stop", "changed": False,
                "error": "plugin_host_permission_denied",
                "message": "本托管版本仅有进程快照读权，未授权结束进程",
                "text": "本托管版本仅有进程快照读权，未授权结束进程"}
    pid = clamp_int(options.get("pid"), 1, 2**31 - 1, 0)
    if pid <= 1:
        return {
            "schemaVersion": 1,
            "ok": False,
            "action": "stop",
            "changed": False,
            "message": "pid 无效",
            "text": "pid 无效",
        }
    if not truthy(options.get("confirmed"), False):
        return {
            "schemaVersion": 1,
            "ok": False,
            "action": "stop",
            "changed": False,
            "message": "结束进程需要确认",
            "text": "结束进程需要确认",
        }
    result = execute("tree", {"sampleMs": 0, "includeOrphans": True, "maxNodes": 512, "maxDepth": 64})
    if not result.get("ok"):
        message = result.get("message", "进程扫描失败")
        return {
            "schemaVersion": 1,
            "ok": False,
            "action": "stop",
            "changed": False,
            "message": message,
            "text": message,
        }
    ok, message = stop_process_tree(pid, result, collect_processes())
    return {
        "schemaVersion": 1,
        "ok": ok,
        "action": "stop",
        "changed": ok,
        "message": message,
        "text": message,
    }


def execute(action: str, options: dict | None = None, *, summary_only: bool = False) -> dict:
    options = options or {}
    action = str(action or "tree").strip().lower()
    if action not in ACTIONS:
        return {
            "schemaVersion": 1,
            "ok": False,
            "action": action,
            "error": "unknown_action",
            "message": "未知动作：" + action,
            "text": "未知动作：" + action + "\n可用动作：" + ", ".join(ACTIONS),
        }
    if action == "describe":
        return describe()
    if action == "stop":
        return execute_stop(options)

    started = time.time()
    try:
        processes = collect_processes()
        sample_ms = clamp_int(options.get("sampleMs", DEFAULT_SAMPLE_MS), 0, 2000, DEFAULT_SAMPLE_MS)
        if sample_ms > 0:
            sample_cpu(processes, sample_ms)
        by_pid, roots = build_model(processes, exclude_pids={os.getpid()})
        max_depth = clamp_int(options.get("maxDepth", DEFAULT_MAX_DEPTH), 1, 64, DEFAULT_MAX_DEPTH)
        max_nodes = clamp_int(options.get("maxNodes", DEFAULT_MAX_NODES), 20, 5000, DEFAULT_MAX_NODES)
        root_rows, rows, dropped = flatten_tree(roots, max_depth, max_nodes)
        reachable = {row["pid"] for row in rows}
        orphan_limit = clamp_int(options.get("orphanLimit", DEFAULT_ORPHAN_LIMIT), 0, 100, DEFAULT_ORPHAN_LIMIT)
        orphans = collect_orphans(processes, reachable, orphan_limit)
        summary = build_summary(processes, rows, roots, orphans, dropped)
        generated_at = datetime.now().astimezone().isoformat(timespec="seconds")
        warnings = []
        if HOST_RPC is not None:
            # Fixed typed codes only: at most five native/sample codes, one
            # aggregate status and two aggregate qualifiers; no raw row/argv.
            snapshot_warnings = (HOST_SNAPSHOT or {}).get("warnings") or []
            warnings = [code for code in (
                "non_atomic_ps_comm_not_executable_attestation", "pcpu_is_lifetime_average",
                "cpu_counters_quantized_non_atomic_window",
                "cpu_sample_non_atomic_window_midpoints_not_pid_identity_attestation",
                "cpu_sample_unknown_rows_use_labelled_lifetime_average",
            ) if code in snapshot_warnings and (
                code != "cpu_sample_unknown_rows_use_labelled_lifetime_average" or summary["cpuFallbackRows"]
            )]  # A fallback outside these summed rows is not an aggregate fallback.
            warnings.append("cpu_aggregate_" + summary["cpuSampleStatus"])
            if summary["cpuFallbackRows"]:
                warnings.append("cpu_aggregate_contains_unknown_lifetime_fallback")
            if dropped:
                warnings.append("cpu_aggregate_truncated_rows")
        if summary_only:
            # app.instances gets bounded aggregate semantics, never process rows.
            projection = {"ok": True, "summary": summary, "generatedAt": generated_at,
                          "warnings": warnings}
            if HOST_RPC is not None:
                projection["cpuSample"] = {
                    "scope": "summary_rows", "source": summary["cpuSource"],
                    "status": summary["cpuSampleStatus"], "atomic": False,
                    "clock": summary["cpuSampleClock"],
                    "observedIntervalSeconds": summary["cpuObservedIntervalSeconds"],
                    "sampledRows": summary["cpuSampledRows"],
                    "lifetimeAverageRows": summary["cpuLifetimeAverageRows"],
                    "fallbackRows": summary["cpuFallbackRows"], "unknownRows": summary["cpuUnknownRows"],
                }
            return projection
        result = {
            "schemaVersion": 1,
            "ok": True,
            "action": action,
            "pluginId": PLUGIN_ID,
            "version": VERSION,
            "generatedAt": generated_at,
            "platform": platform.system(),
            "host": "" if HOST_RPC is not None else socket.gethostname(),
            "summary": summary,
            "roots": root_rows,
            "rows": rows,
            "orphans": orphans,
            "warnings": warnings,
        }
        if HOST_RPC is not None and "cpuSample" in HOST_SNAPSHOT:
            result["cpuSample"] = HOST_SNAPSHOT["cpuSample"]
        if dropped:
            result["warnings"].append(f"进程树已截断，省略 {dropped} 个后代")
        protected = ({row["pid"]: "host-read-only" for row in rows}
                     if HOST_RPC is not None else compute_protected(result, processes))

        # flatten_tree keeps the same node objects in rows and roots.
        for row in rows:
            reason = protected.get(row["pid"], "")
            row["protected"] = reason
            row["canStop"] = bool(row["pid"] > 1 and not reason)
        result["durationMs"] = int((time.time() - started) * 1000)
        if action == "tree" and options.get("compact") is True:
            # Each flat row would serialize its entire subtree again.
            del result["rows"]
            return result
        include_orphans = truthy(options.get("includeOrphans"), True)
        if action == "list":
            result["text"] = render_list(result)
        elif action == "orphans":
            result["text"] = render_orphans(result)
        else:
            result["text"] = render_tree(result, include_orphans=include_orphans)
        if action == "inspect":
            pid = clamp_int(options.get("pid"), 1, 2**31 - 1, 0)
            process = by_pid.get(pid)
            if process is None:
                result.update(
                    {
                        "ok": False,
                        "error": "process_not_found",
                        "message": f"没有找到 pid {pid}（或它是采集器自身）",
                        "text": f"没有找到 pid {pid}（或它是采集器自身）",
                    }
                )
                return result
            result["process"] = {
                "pid": process["pid"],
                "inTree": process["pid"] in reachable,
                "ppid": process["ppid"],
                "parentRole": process.get("parentRole", "?"),
                "role": process["role"],
                "cpu": round(process["cpu"], 1),
                "cpuAvg": round(process["cpuAvg"], 1),
                **cpu_metadata(process),
                "rssBytes": process["rssBytes"],
                "rss": human_bytes(process["rssBytes"]),
                "etime": process["etime"],
                "elapsedSeconds": process["elapsedSeconds"],
                "aih": process["aih"],
                "command": short_command(process["args"]),
            }
            result["ancestry"] = ancestry_of(process, by_pid)
            result["children"] = [
                {"pid": child["pid"], "role": child["role"], "rss": human_bytes(child["rssBytes"])}
                for child in process["children"]
            ]
            result["text"] = render_inspect(result)
        return result
    except Exception as exc:
        log("scan failed: " + type(exc).__name__ + ": " + str(exc))
        return {
            "schemaVersion": 1,
            "ok": False,
            "action": action,
            "error": "process_scan_failed",
            "message": str(exc),
            "text": "进程扫描失败：" + str(exc),
        }


def color_code(role: str) -> str:
    if role.startswith("Go · "):
        return "\033[1;36m"
    if role.startswith("aih-go"):
        return "\033[36m"
    if role == "AI Home":
        return "\033[35m"
    if role == "process-manager":
        return "\033[1;35m"
    if "desktop-commander" in role:
        return "\033[33m"
    if role == "opencode":
        return "\033[33m"
    if role == "codex":
        return "\033[34m"
    if "node" in role:
        return "\033[32m"
    return ""


def paint(text: str, role: str, color: bool) -> str:
    if not color:
        return text
    code = color_code(role)
    return code + text + "\033[0m" if code else text


def render_tree(result: dict, color: bool = False, include_orphans: bool = True, root_pid: int | None = None) -> str:
    if not result.get("ok"):
        return result.get("text") or result.get("message") or "进程扫描失败"
    summary = result["summary"]
    roots = result.get("roots") or []
    if root_pid is not None:
        roots = [root for root in roots if root["pid"] == root_pid]
        if not roots:
            return f"根进程 {root_pid} 已不存在或已不在 aih 树内。\n"
    if root_pid is not None:
        root = roots[0]
        lines = [
            f"aih 根进程 · {result['generatedAt']} · {result['platform']}",
            (
                f"根进程 {root['role']} · pid {root['pid']} · CPU {root['cpu']:.1f}% · "
                f"RSS {root['rss']} · UP {root['etime']}"
            ),
        ]
    else:
        lines = [
            f"aih 进程树 · {result['generatedAt']} · {result['platform']}",
            (
                f"aih 树 {summary['aihProcesses']} 个进程 · 已确认 Node.js {summary['nodeProcesses']} 个 · "
                f"CPU {summary['cpu']:.1f}% · RSS {summary['rss']} · 系统内存 {summary['systemMemory']}"
            ),
            (
                f"非 aih {summary['nonAihProcesses']} 个进程 · 已确认 Node.js {summary['nonAihNodeProcesses']} 个 · "
                f"RSS {summary['nonAihNodeRss']}"
            ),
        ]
        if summary["orphanCount"]:
            lines.append(f"未归属候选 {summary['orphanCount']} 个（ppid=1，来源未确认）")
        if summary["truncated"]:
            lines.append(f"树已截断：省略 {summary['truncated']} 个后代")
    lines.append("")

    rows = result.get("rows") or []
    role_width = max([18] + [len(row["role"]) for row in rows])
    role_width = min(role_width, 32)

    def node_line(row: dict, prefix: str, connector: str) -> str:
        role = row["role"]
        role_padded = f"{role:<{role_width}}"
        role_text = paint(role_padded, role, color)
        memory = f"{row['rss']:>9}"
        if color and row["rssBytes"] >= 512 * 1024 * 1024:
            memory = "\033[31m" + memory + "\033[0m"
        cpu = f"{row['cpu']:>5.1f}%"
        return (
            f"{prefix}{connector}{role_text}  {row['pid']:>7}  {cpu}  "
            f"{memory}  {row['etime']:>10}"
        )

    def walk(row: dict, prefix: str, connector: str, is_root: bool) -> None:
        lines.append(node_line(row, prefix, connector))
        if is_root:
            if row["ppid"] == 1:
                lines.append(prefix + "  ↑ 当前父进程为 PID 1")
            elif row.get("parentRole") and row.get("parentRole") != "?":
                lines.append(prefix + f"  ↑ 由 {row['parentRole']} 拉起 (pid {row['ppid']})")
        children = row.get("children") or []
        if not children:
            return
        child_prefix = prefix + ("   " if connector.startswith("└") else "│  ") if connector else prefix + "  "
        for index, child in enumerate(children):
            last = index == len(children) - 1
            walk(child, child_prefix, "└─ " if last else "├─ ", False)

    for root in roots:
        walk(root, "", "● ", True)
        lines.append("")

    if root_pid is not None:
        return "\n".join(lines).rstrip() + "\n"

    if summary.get("largest"):
        largest = summary["largest"]
        lines.append(
            f"最大 aih 进程: {largest['role']} pid {largest['pid']} · {largest['rss']} · {largest['etime']}"
        )
    if summary.get("largestNonAihNode"):
        largest = summary["largestNonAihNode"]
        lines.append(
            f"最大非 aih Node.js: {largest['role']} pid {largest['pid']} · {largest['rss']} · {largest['etime']}"
        )
        lines.append("  " + largest["command"])

    if include_orphans and result.get("orphans"):
        lines.append("")
        lines.append("未归属候选（不在 aih 树内，ppid=1）")
        for item in result["orphans"]:
            role = item["role"]
            role_padded = f"{role:<{role_width}}"
            lines.append(
                f"  ○ {paint(role_padded, role, color)}  {item['pid']:>7}  "
                f"{item['cpu']:>5.1f}%  {item['rss']:>9}  {item['etime']:>10}"
            )
            lines.append("      " + item["command"])
        lines.append("  说明：命令含 .ai_home 路径；仅凭 ppid=1 不能确定启动者或判断进程已废弃。")

    return "\n".join(lines).rstrip() + "\n"


def render_list(result: dict, color: bool = False) -> str:
    if not result.get("ok"):
        return result.get("text") or result.get("message") or "进程扫描失败"
    summary = result["summary"]
    lines = [
        f"aih 进程列表 · {result['generatedAt']} · {result['platform']}",
        f"aih 树 {summary['aihProcesses']} 个进程 · CPU {summary['cpu']:.1f}% · RSS {summary['rss']}",
        "",
        f"{'PID':>7}  {'PPID':>7}  {'DEPTH':>5}  {'CPU':>5}  {'RSS':>9}  {'UP':>10}  ROLE / COMMAND",
    ]
    for row in result.get("rows") or []:
        role = row["role"]
        lines.append(
            f"{row['pid']:>7}  {row['ppid']:>7}  {row['depth']:>5}  {row['cpu']:>5.1f}%  "
            f"{row['rss']:>9}  {row['etime']:>10}  {paint(role, role, color)} · {row['command']}"
        )
    if result.get("warnings"):
        lines.append("")
        lines.extend("! " + warning for warning in result["warnings"])
    return "\n".join(lines).rstrip() + "\n"


def render_orphans(result: dict, color: bool = False) -> str:
    if not result.get("ok"):
        return result.get("text") or result.get("message") or "进程扫描失败"
    lines = [
        f"未归属候选 · {result['generatedAt']} · {result['platform']}",
        "这些进程在 aih 树外，ppid=1 且命令含 .ai_home 路径；启动者未确认。",
        "",
        f"{'PID':>7}  {'CPU':>5}  {'RSS':>9}  {'UP':>10}  ROLE",
    ]
    for item in result.get("orphans") or []:
        role = item["role"]
        lines.append(
            f"{item['pid']:>7}  {item['cpu']:>5.1f}%  {item['rss']:>9}  {item['etime']:>10}  "
            f"{paint(role, role, color)}"
        )
        lines.append("        " + item["command"])
    if not result.get("orphans"):
        lines.append("（没有符合条件的未归属候选）")
    return "\n".join(lines).rstrip() + "\n"


def render_inspect(result: dict, color: bool = False) -> str:
    if not result.get("ok"):
        return result.get("text") or result.get("message") or "进程扫描失败"
    process = result.get("process") or {}
    lines = [
        f"{process.get('role', '?')} · pid {process.get('pid', '?')}",
        f"ppid {process.get('ppid', '?')} · 父进程 {process.get('parentRole', '?')}",
        f"CPU {process.get('cpu', 0):.1f}% · RSS {process.get('rss', '?')} · 运行 {process.get('etime', '?')}",
        f"属于 aih 树: {'是' if process.get('inTree') else '否'}",
        f"命令: {process.get('command', '?')}",
    ]
    ancestry = result.get("ancestry") or []
    if ancestry:
        lines.append("")
        lines.append("父链:")
        for item in ancestry:
            lines.append(f"  {item['role']} (pid {item['pid']}, ppid {item['ppid']})")
    children = result.get("children") or []
    if children:
        lines.append("")
        lines.append(f"直接子进程 {len(children)} 个:")
        for child in children:
            lines.append(f"  {child['role']} (pid {child['pid']}, {child['rss']})")
    return "\n".join(lines).rstrip() + "\n"


def tmux_socket_from_command(command: str) -> str:
    match = re.search(r"(?:^|\s)-L\s+(\S+)", command or "")
    return match.group(1) if match else ""


def tmux_client_attached(socket: str) -> bool:
    if not socket:
        return True
    binary = shutil.which("tmux")
    if not binary:
        return True
    try:
        output = subprocess.check_output(
            [binary, "-L", socket, "list-clients", "-F", "#{client_pid}"],
            text=True,
            errors="replace",
            timeout=2,
        )
    except Exception:
        return True
    return bool(output.strip())


def mark_protected(node: dict, reason: str, protected: dict[int, str]) -> None:
    stack = [node]
    while stack:
        current = stack.pop()
        protected.setdefault(current["pid"], reason)
        stack.extend(current.get("children") or [])


def compute_protected(result: dict, processes: list[dict]) -> dict[int, str]:
    if HOST_RPC is not None:
        return {item["pid"]: "host-read-only" for item in processes}
    protected: dict[int, str] = {}
    by_pid = {process["pid"]: process for process in processes}
    for row in result.get("rows") or []:
        by_pid.setdefault(row["pid"], {
            "pid": row["pid"],
            "ppid": row["ppid"],
            "args": row.get("command") or "",
        })
    current = by_pid.get(os.getpid())
    seen = set()
    while current and current["pid"] > 1 and current["pid"] not in seen:
        protected[current["pid"]] = "self"
        seen.add(current["pid"])
        current = by_pid.get(current["ppid"])
    for process in by_pid.values():
        command = process.get("args") or ""
        if process.get("image") in ("aih-server", "ai-home") or any(
            marker in command for marker in ("aih-server", "AI Home.app", "host-entry.mjs", "process_manager.py")
        ):
            protected.setdefault(process["pid"], "core")
        elif not command:
            protected.setdefault(process["pid"], "unknown-command")
    for root in result.get("roots") or []:
        if root.get("role") != "tmux · aih":
            continue
        socket = tmux_socket_from_command(root.get("command", ""))
        if not tmux_client_attached(socket):
            continue
        mark_protected(root, "attached-tmux", protected)
    children: dict[int, list[int]] = {}
    for process in by_pid.values():
        children.setdefault(process["ppid"], []).append(process["pid"])
    queue = [pid for pid, reason in protected.items() if reason in ("self", "core", "unknown-command")]
    seen = set()
    while queue:
        pid = queue.pop()
        if pid in seen or pid <= 1:
            continue
        seen.add(pid)
        for child in children.get(pid, []):
            protected.setdefault(child, "protected-ancestor")
            queue.append(child)
    for pid in list(protected.keys()):
        current = by_pid.get(pid)
        parent = by_pid.get(current["ppid"]) if current else None
        while parent and parent["pid"] > 1 and parent["pid"] not in protected:
            protected[parent["pid"]] = "protected-descendant"
            parent = by_pid.get(parent["ppid"])
    return protected


def parse_instance_pid(instance_id: str) -> int:
    match = re.search(r"pid-(\d+)$", str(instance_id or ""))
    try:
        return int(match.group(1)) if match else 0
    except (TypeError, ValueError):
        return 0


def stop_process_tree(pid: int, result: dict, processes: list[dict]) -> tuple[bool, str]:
    if HOST_RPC is not None:
        return False, "plugin_host_permission_denied"
    if pid <= 1:
        return False, "不能结束 pid 1"
    by_pid = {process["pid"]: process for process in processes}
    if pid not in by_pid:
        return False, f"pid {pid} 已不存在"
    protected = compute_protected(result, processes)
    children: dict[int, list[int]] = {}
    for process in processes:
        children.setdefault(process["ppid"], []).append(process["pid"])
    order = []
    stack = [pid]
    while stack:
        current = stack.pop()
        order.append(current)
        stack.extend(children.get(current, []))
    blocked = [(current, protected[current]) for current in order if current in protected]
    if blocked:
        blocked_pid, reason = blocked[0]
        return False, f"受保护，不能结束 pid {blocked_pid}（{reason}）"
    killed = []
    for current in reversed(order):
        try:
            os.kill(current, signal.SIGTERM)
            killed.append(current)
        except ProcessLookupError:
            continue
        except PermissionError:
            return False, f"没有权限结束 pid {current}"
    time.sleep(0.35)
    for current in killed:
        try:
            os.kill(current, 0)
        except ProcessLookupError:
            continue
        except PermissionError:
            continue
        try:
            os.kill(current, signal.SIGKILL)
        except Exception:
            pass
    return True, f"已结束 {len(killed)} 个进程（pid {pid} 及其后代）"


def instances_list(options: dict | None = None) -> dict:
    """app.instances list: one summary row that points at the command tree."""
    options = options or {}
    sample_ms = clamp_int(options.get("sampleMs"), 0, 2000, 0)
    result = execute("tree", {"sampleMs": sample_ms, "maxNodes": 512, "maxDepth": 64}, summary_only=True)
    if not result.get("ok"):
        return {"instances": [], "actions": [], "warnings": [result.get("message", "进程扫描失败")]}
    summary = result["summary"]
    # runtimeIdentity has EIGHT display slots TOTAL, separate from kind/view/
    # contributionId. Keep all eight original summary fields unchanged; CPU
    # provenance uses one bounded existing warnings entry, not extra identities.
    warnings = result["warnings"]
    if HOST_RPC is not None:
        interval = (str(summary["cpuObservedIntervalSeconds"])
                    if summary["cpuSampleClock"] != "not_sampled" else "not_sampled")
        cpu_summary = (
            "process_cpu_summary_v1 scope=summary_rows "
            f"source={summary['cpuSource']} status={summary['cpuSampleStatus']} "
            f"sampledRows={summary['cpuSampledRows']} lifetimeRows={summary['cpuLifetimeAverageRows']} "
            f"fallbackRows={summary['cpuFallbackRows']} unknownRows={summary['cpuUnknownRows']} "
            "fallbackSubset=lifetimeRows "
            f"observed_dt_s={interval} clock={summary['cpuSampleClock']} "
            "nonAtomic=true pidAttestation=false"
        )
        # Actual app_instances.go consumer: 200 warnings, 512 BYTES per text.
        # execute supplies at most8 fixed typed warnings; this adds one (<=9).
        # Check before publishing; never depend on sanitizer truncation. The
        # numbers are exact summary-row counts, not whole-snapshot fallbacks.
        if len(warnings) >= 200 or len(cpu_summary.encode("utf-8")) > 512:
            return {"instances": [], "actions": [],
                    "warnings": ["plugin_host_cpu_summary_projection_invalid"]}
        warnings = [*warnings, cpu_summary]
    return {
        "instances": [
            {
                "instanceId": "aih-tree",
                "label": f"aih 进程树 · {summary['aihProcesses']} 个进程",
                "state": "online",
                "online": True,
                "identity": {
                    "kind": "summary",
                    "view": "process-tree",
                    "contributionId": "aih.process-manager.command",
                    "total": str(summary["aihProcesses"]),
                    "node": str(summary["nodeProcesses"]),
                    "nodeCountSource": summary["nodeCountSource"],
                    "unidentifiedProcesses": str(summary["unidentifiedProcesses"]),
                    "cpu": f"{summary['cpu']:.1f}%",
                    "rss": summary["rss"],
                    "roots": str(summary["roots"]),
                    "orphans": str(summary["orphanCount"]),
                },
                "actions": [],
                "updatedAt": result["generatedAt"],
            }
        ],
        "actions": [],
        "warnings": warnings,
    }


def instances_operate(
    instance_id: str,
    action: str,
    confirmed: bool = False,
    values: dict | None = None,
) -> dict:
    action = str(action or "").strip().lower()
    instance_id = str(instance_id or "aih-tree").strip()
    if action == "refresh":
        return {"ok": True, "changed": False, "message": "已刷新"}
    if action == "stop":
        if HOST_RPC is not None:
            return {"ok": False, "changed": False, "message": "未授权结束进程",
                    "error": "plugin_host_permission_denied"}
        if not confirmed:
            return {"ok": False, "changed": False, "message": "结束进程需要确认"}
        pid = parse_instance_pid(instance_id)
        if not pid:
            return {"ok": False, "changed": False, "message": "只能结束具体进程"}
        result = execute("tree", {"sampleMs": 0, "includeOrphans": True, "maxNodes": 512, "maxDepth": 64})
        if not result.get("ok"):
            return {"ok": False, "changed": False, "message": result.get("message", "进程扫描失败")}
        processes = collect_processes()
        ok, message = stop_process_tree(pid, result, processes)
        return {"ok": ok, "changed": ok, "message": message}
    if action != "inspect":
        return {"ok": False, "changed": False, "message": f"不支持的动作：{action}"}
    result = execute("tree", {"sampleMs": 0, "includeOrphans": False, "maxNodes": 512, "maxDepth": 64})
    if not result.get("ok"):
        return {"ok": False, "changed": False, "message": result.get("message", "进程扫描失败")}
    if instance_id in ("summary", "aih-tree"):
        summary = result["summary"]
        largest = summary.get("largest") or {}
        message = (
            f"aih 树 {summary['aihProcesses']} 个进程 · 已确认 Node.js {summary['nodeProcesses']} · "
            f"CPU {summary['cpu']:.1f}% · RSS {summary['rss']} · 根 {summary['roots']} 个"
        )
        if largest:
            message += f"；最大 {largest['role']} pid {largest['pid']} {largest['rss']}"
        return {"ok": True, "changed": False, "message": message}
    return {"ok": False, "changed": False, "message": "未知实例"}


def instances_logs(instance_id: str, lines: int = 200) -> dict:
    instance_id = str(instance_id or "aih-tree").strip()
    result = execute("tree", {"sampleMs": 0, "includeOrphans": True})
    if not result.get("ok"):
        return {
            "instanceId": instance_id,
            "logPath": "",
            "lines": [result.get("message", "进程扫描失败")],
        }
    if instance_id in ("summary", "aih-tree"):
        text = render_tree(result, include_orphans=True)
    else:
        text = render_tree(result, include_orphans=False)
    limit = clamp_int(lines, 1, 500, 200)
    selected = text.splitlines()[:limit]
    protected = [("\u200b" + line) if line else "\u200b" for line in selected]
    return {
        "instanceId": instance_id,
        "logPath": "aih process tree",
        "lines": protected,
    }

def respond(request_id, result=None, error=None) -> None:
    message = {"id": request_id}
    if error is not None:
        message["error"] = error
    else:
        message["result"] = result if result is not None else {}
    sys.stdout.write(json.dumps(message, ensure_ascii=False, default=str) + "\n")
    sys.stdout.flush()


def rpc_loop() -> None:
    global HOST_RPC
    from host_rpc import HostRPC, HostRPCError
    HOST_RPC = HostRPC()
    log("read-only broker process runtime started")
    while HOST_RPC.active:
        request_id = ""
        try:
            request = HOST_RPC.next_request()
            request_id = request.get("id", "")
            method = request.get("method", "")
            HOST_RPC.begin(request_id)
            params = request.get("params") or {}
            if method == "prepare":
                plugins = params.get("plugins") or []
                if plugins and isinstance(plugins[0], dict):
                    plugin = plugins[0]
                    CONFIG["instanceId"] = plugin.get("instanceId") or "default"
                    configuration = plugin.get("configuration")
                    if isinstance(configuration, dict):
                        CONFIG["configuration"] = configuration
                respond(request_id, {"state": "prepared"})
            elif method == "activate":
                respond(request_id, {"state": "active"})
            elif method == "invoke":
                contribution_id = str(params.get("contributionId") or "")
                value = params.get("value") or {}
                if not isinstance(value, dict):
                    value = {}
                if contribution_id.endswith(".instances") or (
                    contribution_id == "" and value.get("kind") in ("list", "logs", "operate")
                ):
                    kind = str(value.get("kind") or "").strip().lower()
                    if kind == "list":
                        respond(request_id, instances_list(value))
                    elif kind == "logs":
                        respond(
                            request_id,
                            instances_logs(
                                value.get("instanceId", "summary"),
                                value.get("lines", 200),
                            ),
                        )
                    elif kind == "operate":
                        respond(
                            request_id,
                            instances_operate(
                                value.get("instanceId", "summary"),
                                value.get("action", ""),
                                bool(value.get("confirmed")),
                                value,
                            ),
                        )
                    else:
                        respond(
                            request_id,
                            error={
                                "code": "app_instance_operation_invalid",
                                "message": "未知 app.instances 动作",
                            },
                        )
                else:
                    options = dict(CONFIG.get("configuration") or {})
                    options.update(value)
                    # RPC is a snapshot by default. Keep explicit interval
                    # sampling and the standalone CLI's existing default.
                    options.setdefault("sampleMs", 0)
                    result = execute(options.get("action", "tree"), options)
                    respond(request_id, result)
            elif method == "status":
                respond(request_id, {"state": "ready"})
            elif method == "ping":
                respond(request_id, {"state": "pong"})
            elif method == "dispose":
                respond(request_id, {"state": "disposed"})
            elif method == "shutdown":
                respond(request_id, {"state": "shutdown"})
                return
            else:
                respond(request_id, error={"code": "plugin_rpc_method_unknown", "message": "unknown method"})
        except EOFError:
            return
        except HostRPCError as exc:
            if request_id:
                respond(request_id, error={"code": exc.code, "message": "受限宿主快照未完成"})
        except Exception:
            if request_id:
                respond(request_id, error={"code": "process_manager_error", "message": "进程快照解析失败"})
        finally:
            HOST_RPC.end()


def build_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(
        prog="aih-process-manager",
        description="列出 aih 进程及其全部后代（只读）。",
    )
    parser.add_argument("action", nargs="?", default="tree", choices=ACTIONS, help="tree / list / orphans / inspect / describe")
    parser.add_argument("pid", nargs="?", type=int, help="inspect 需要 pid")
    parser.add_argument("--json", action="store_true", help="输出完整 JSON")
    parser.add_argument("--color", action="store_true", help="强制彩色输出")
    parser.add_argument("--no-color", action="store_true", help="禁用彩色输出")
    parser.add_argument("--no-orphans", action="store_true", help="树末尾不显示未归属候选")
    parser.add_argument("--sample-ms", type=int, default=DEFAULT_SAMPLE_MS, help="CPU 采样窗口，0 表示只用 ps 均值")
    parser.add_argument("--max-depth", type=int, default=DEFAULT_MAX_DEPTH, help="最大展开深度")
    parser.add_argument("--max-nodes", type=int, default=DEFAULT_MAX_NODES, help="最多渲染节点数")
    parser.add_argument("--orphan-limit", type=int, default=DEFAULT_ORPHAN_LIMIT, help="未归属候选条数")
    parser.add_argument("--yes", action="store_true", help="stop 动作必须显式确认")
    return parser


def run_cli(argv=None) -> int:
    parser = build_parser()
    args = parser.parse_args(argv)
    if args.action == "inspect" and not args.pid:
        parser.error("inspect 需要 pid，例如：process_manager.py inspect 12345")
    options = {
        "action": args.action,
        "pid": args.pid or 0,
        "includeOrphans": not args.no_orphans,
        "sampleMs": args.sample_ms,
        "maxDepth": args.max_depth,
        "maxNodes": args.max_nodes,
        "orphanLimit": args.orphan_limit,
        "confirmed": args.yes,
    }
    result = execute(args.action, options)
    if args.json:
        sys.stdout.write(json.dumps(result, ensure_ascii=False, indent=2) + "\n")
        return 0 if result.get("ok") else 1
    use_color = (args.color or sys.stdout.isatty()) and not args.no_color
    if result.get("ok"):
        if args.action == "list":
            text = render_list(result, use_color)
        elif args.action == "orphans":
            text = render_orphans(result, use_color)
        elif args.action == "inspect":
            text = render_inspect(result, use_color)
        elif args.action == "describe":
            text = result.get("text", "")
        else:
            text = render_tree(result, use_color, include_orphans=not args.no_orphans)
    else:
        text = result.get("text") or result.get("message") or "进程扫描失败"
    sys.stdout.write(text.rstrip() + "\n")
    return 0 if result.get("ok") else 1


def main() -> int:
    if len(sys.argv) > 1 or sys.stdin.isatty():
        return run_cli()
    rpc_loop()
    return 0


if __name__ == "__main__":
    sys.exit(main())
