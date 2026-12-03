"""One Linux UI owner per uid, including callers on different D-Bus sessions."""

from __future__ import annotations

import errno
import json
import os
import socket
import struct
import sys
import threading
import time
from concurrent.futures import Future
from typing import Any, Callable

from . import APP_ID, __version__

_MAX_FRAME = 262144


def _address() -> str:
    # The kernel releases an abstract socket on process exit, even after SIGKILL.
    return "\0" + APP_ID + "." + str(os.getuid())


def _verify_peer(conn: socket.socket) -> None:
    size = struct.calcsize("3i")
    _, uid, _ = struct.unpack("3i", conn.getsockopt(socket.SOL_SOCKET, socket.SO_PEERCRED, size))
    if uid != os.getuid():
        raise PermissionError("Paste Lumen peer belongs to another user")


def _send(stream: Any, payload: dict) -> None:
    data = json.dumps(payload, ensure_ascii=False).encode() + b"\n"
    if len(data) > _MAX_FRAME:
        raise ValueError("Paste Lumen IPC message is too large")
    stream.write(data)
    stream.flush()


def _read(stream: Any) -> dict | None:
    data = stream.readline(_MAX_FRAME + 1)
    if not data:
        return None
    if len(data) > _MAX_FRAME or not data.endswith(b"\n"):
        raise ValueError("Invalid Paste Lumen IPC frame")
    message = json.loads(data)
    if not isinstance(message, dict):
        raise ValueError("Invalid Paste Lumen IPC object")
    return message


def claim() -> tuple[socket.socket, bool]:
    until = time.monotonic() + 4
    while True:
        sock = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        try:
            sock.bind(_address())
            sock.listen(16)
            return sock, True
        except OSError as err:
            if err.errno != errno.EADDRINUSE:
                sock.close()
                raise
        try:
            sock.connect(_address())
            _verify_peer(sock)
            return sock, False
        except OSError as err:
            sock.close()
            if err.errno != errno.ECONNREFUSED or time.monotonic() >= until:
                raise
            time.sleep(.025)


def forward(sock: socket.socket, argv: list[str]) -> int | None:
    with sock.makefile("rwb") as stream:
        _send(stream, {"argv": argv, "cwd": os.getcwd(), "version": __version__})
        response = _read(stream)
        if response and response.get("handoff"):
            return None
        if not response or response.get("code") != 0:
            return 1
        if "--ipc" not in argv:
            return 0

        def emit(reply: dict | None) -> bool:
            if reply is None:
                return False
            for event in reply.get("events", []):
                print(json.dumps(event, ensure_ascii=False), flush=True)
            return True

        emit(response)
        for line in sys.stdin:
            try:
                message = json.loads(line)
            except ValueError:
                continue
            if isinstance(message, dict):
                _send(stream, {"message": message})
                if not emit(_read(stream)):
                    break
    return 0


def listen(sock: socket.socket, dispatch: Callable[[dict, Future], None]) -> None:
    def client(conn: socket.socket) -> None:
        with conn:
            try:
                _verify_peer(conn)
                with conn.makefile("rwb") as stream:
                    while (request := _read(stream)) is not None:
                        result = Future()
                        dispatch(request, result)
                        _send(stream, result.result(timeout=30))
            except (OSError, ValueError, TimeoutError):
                return

    def accept() -> None:
        while True:
            try:
                conn, _ = sock.accept()
            except OSError:
                return
            threading.Thread(target=client, args=(conn,), daemon=True).start()

    threading.Thread(target=accept, name="lumen-activation", daemon=True).start()
