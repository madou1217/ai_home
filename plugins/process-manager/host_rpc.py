"""Bounded, parent-bound stdio reverse calls for this process plugin only.

No socket, service, secret, user confirmation, or native process privilege is
created here. Replies and actual host lifecycle frames share the original pipe.
"""
from __future__ import annotations

import json
import os
import select
import sys
import time
from collections import deque

MAX_FRAME = (2 << 20) + 4096
MAX_QUEUED = 8
MAX_QUEUED_BYTES = 65536


class HostRPCError(RuntimeError):
    def __init__(self, code: str):
        self.code = code
        super().__init__(code)


class HostRPC:
    def __init__(self):
        self.parent = ""
        self.sequence = 0
        self.calls = 0
        self.queue = deque()
        self.queued_bytes = 0
        self.active = True
        self.input = bytearray()

    def read_frame(self, deadline=None):
        # One original pipe, no text-buffer/raw-fd mixing. A timed-out parent
        # does not strand this plugin in readline or consume future lifecycle IO.
        while True:
            newline = self.input.find(b"\n")
            if newline >= 0:
                raw = bytes(self.input[:newline + 1])
                del self.input[:newline + 1]
                break
            remaining = MAX_FRAME - len(self.input)
            if remaining <= 0:
                self.active = False
                raise HostRPCError("plugin_host_broker_budget")
            timeout = None if deadline is None else max(0.0, deadline - time.monotonic())
            if timeout == 0.0:
                raise HostRPCError("plugin_host_parent_expired")
            readable, _, _ = select.select([sys.stdin.fileno()], [], [], timeout)
            if not readable:
                raise HostRPCError("plugin_host_parent_expired")
            chunk = os.read(sys.stdin.fileno(), min(32768, remaining))
            if not chunk:
                self.active = False
                raise EOFError("host stdio EOF")
            self.input.extend(chunk)
        if not raw.strip():
            return {}, len(raw)
        value = json.loads(raw)
        if not isinstance(value, dict):
            raise HostRPCError("plugin_rpc_invalid")
        return value, len(raw)

    def next_request(self):
        if self.queue:
            value, size = self.queue.popleft()
            self.queued_bytes -= size
            return value
        while self.active:
            value, _ = self.read_frame()
            if value.get("method"):
                return value
        raise EOFError("host stdio closed")

    def begin(self, request_id):
        self.parent = request_id
        self.calls = 0

    def end(self):
        self.parent = ""

    def snapshot(self):
        if not self.active or not self.parent or self.calls >= 2:
            raise HostRPCError("plugin_host_parent_expired")
        self.calls += 1
        self.sequence += 1
        call_id = "snapshot-" + str(self.sequence)
        request = {"id": call_id, "parent": self.parent,
                   "method": "host.process.snapshot", "params": {"schemaVersion": 1}}
        sys.stdout.write(json.dumps(request, separators=(",", ":")) + "\n")
        sys.stdout.flush()
        deadline = time.monotonic() + 3.0
        while self.active:
            reply, size = self.read_frame(deadline)
            method = reply.get("method")
            if method:
                # Never swallow a lifecycle request or execute another invoke
                # recursively under the old parent's authority.
                if len(self.queue) >= MAX_QUEUED or size > MAX_QUEUED_BYTES - self.queued_bytes:
                    self.active = False
                    raise HostRPCError("plugin_host_broker_budget")
                self.queue.append((reply, size))
                self.queued_bytes += size
                if method in ("retiring", "dispose", "shutdown"):
                    raise HostRPCError("plugin_host_parent_expired")
                continue
            if reply.get("id") != call_id:
                # Late/unknown replies are bounded and carry no authority.
                continue
            error = reply.get("error")
            if isinstance(error, dict):
                code = str(error.get("code") or "plugin_host_process_query_failed")
                raise HostRPCError(code if len(code) <= 96 else "plugin_host_process_query_failed")
            result = reply.get("result")
            if not isinstance(result, dict) or result.get("schemaVersion") != 1:
                raise HostRPCError("plugin_host_process_query_failed")
            if result.get("scope") != "current-effective-user" or result.get("truncated") is not False:
                raise HostRPCError("plugin_host_process_query_failed")
            rows = result.get("processes")
            if not isinstance(rows, list) or not rows or len(rows) > 4096:
                raise HostRPCError("plugin_host_process_query_failed")
            return result
        raise HostRPCError("plugin_host_parent_expired")
