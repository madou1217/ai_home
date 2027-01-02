#!/usr/bin/env python3
"""Pure lifecycle adapter for the host-owned scoped SOCKS bridge.

This child never opens sockets, spawns threads or reads upstream files/secrets.
The Go host handles network.connector through the original published generation.
Configuration remains in the canonical instance CAS store, not this process.
"""
import json
import sys

MAX_FRAME = 65536


def respond(request_id, result=None, code=None):
    message = {"id": request_id}
    if code:
        message["error"] = {"code": code, "message": "host-owned bridge lifecycle request rejected"}
    else:
        message["result"] = result or {}
    sys.stdout.write(json.dumps(message, separators=(",", ":")) + "\n")
    sys.stdout.flush()


def main():
    prepared = False
    active = False
    while True:
        line = sys.stdin.buffer.readline(MAX_FRAME + 1)
        if not line:
            return
        if len(line) > MAX_FRAME or not line.endswith(b"\n"):
            return
        request = json.loads(line)
        if not isinstance(request, dict) or not isinstance(request.get("id"), str):
            return
        request_id = request["id"]
        method = request.get("method")
        if method == "prepare":
            prepared = True
            respond(request_id, {"state": "prepared", "lifecycleVersion": 1})
        elif method == "activate" and prepared:
            active = True
            respond(request_id, {"state": "active"})
        elif method == "published" and active:
            # This is only the child's ACK. The host subsequently binds its
            # original listener and does not advertise READY on bind failure.
            respond(request_id, {"ok": True})
        elif method == "retiring":
            active = False
            # Host native resources are collected before this child is asked.
            respond(request_id, {"ok": True})
        elif method in ("dispose", "shutdown"):
            respond(request_id, {"state": "disposed" if method == "dispose" else "shutdown"})
            return
        elif method in ("ping", "status"):
            respond(request_id, {"state": "pong" if method == "ping" else "ready"})
        else:
            respond(request_id, code="plugin_host_permission_unsupported")


if __name__ == "__main__":
    main()
