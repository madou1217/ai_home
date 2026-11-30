#!/usr/bin/env python3
"""Native Linux release gate. Run in a disposable graphical session (Xvfb/DBus)."""
import argparse
import hashlib
import json
import os
import pathlib
import shutil
import socket
import subprocess
import tempfile
import time

def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--cli", required=True, type=pathlib.Path)
    parser.add_argument("--native", required=True, type=pathlib.Path)
    parser.add_argument("--arch", required=True, choices=["x64", "arm64"])
    args = parser.parse_args()
    cli, native = args.cli.resolve(), args.native.resolve()
    with tempfile.TemporaryDirectory(prefix="aih-lifecycle-", dir="/tmp") as tmp:
        root = pathlib.Path(tmp)
        runtime = root / "runtime"
        runtime.mkdir(mode=0o700)
        sock = runtime / "launcher.sock"
        base = dict(os.environ, AIH_HOME_DIR=str(root / "state"),
                    XDG_RUNTIME_DIR=str(runtime), XDG_CURRENT_DESKTOP="",
                    XDG_SESSION_TYPE="x11", LIBGL_ALWAYS_SOFTWARE="1")
        base.pop("WAYLAND_DISPLAY", None)
        base.pop("AIH_LAUNCH_SOCKET", None)
        processes = []
        logs = []

        def fixture(label, version, revision, binary):
            package = root / label
            rel = f"bin/native/linux-{args.arch}/aih-launch-ui"
            dest = package / rel
            dest.parent.mkdir(parents=True)
            shutil.copy2(binary, dest)
            (package / "BUILD_INFO.json").write_text(json.dumps({
                "name": "ai-home", "version": version, "desktop_revision": str(revision),
                "go_core": {"launcher": {"binary": rel, "sha256": hashlib.sha256(dest.read_bytes()).hexdigest()}}
            }))
            return package

        def start(package):
            log = root / f"process-{len(processes)}.log"
            with log.open("wb") as out:
                p = subprocess.Popen([str(cli), "launch", "ui", "--socket", str(sock)],
                                     env=dict(base, AIH_PACKAGE_ROOT=str(package)),
                                     stdout=out, stderr=subprocess.STDOUT)
            processes.append(p)
            logs.append(log)
            return p

        def ready():
            try:
                with socket.socket(socket.AF_UNIX) as c:
                    c.settimeout(0.3)
                    c.connect(str(sock))
                    c.sendall(b"ready-key\n")
                    response = c.makefile("rb").readline(4096).decode().rstrip("\n")
                    if response.startswith("ready-key\t"):
                        return response.split("\t", 1)[1]
            except (OSError, UnicodeError):
                pass
            return None

        def wait_ready(predicate, timeout=20):
            deadline = time.monotonic() + timeout
            while time.monotonic() < deadline:
                key = ready()
                if key and predicate(key):
                    return key
                time.sleep(0.1)
            raise AssertionError("renderer never reported expected ready-key")

        try:
            rc8 = fixture("rc8", "1.0.17-rc.1", 8, native)
            rc9 = fixture("rc9", "1.0.17-rc.1", 9, native)
            older = fixture("older", "1.0.16", 999, native)
            bad = fixture("bad", "1.0.17", 1, pathlib.Path("/bin/false"))
            stable = fixture("stable", "1.0.17", 2, native)
            p = start(rc8)
            key8 = wait_ready(lambda k: k.endswith("00000000000000000008"))
            for denied in (rc8, older):
                assert start(denied).wait(timeout=15) == 0
                assert ready() == key8 and p.poll() is None
            q = start(rc9)
            key9 = wait_ready(lambda k: k.endswith("00000000000000000009"))
            assert key9 > key8
            assert p.wait(timeout=15) == 0
            # The bad candidate is a valid, hashed ELF, but exits before readiness.
            broken = start(bad)
            assert broken.wait(timeout=15) != 0
            assert wait_ready(lambda k: k == key9) == key9
            assert q.poll() is None
            r = start(stable)
            key_stable = wait_ready(lambda k: k.endswith("00000000000000000002") and k > key9)
            assert q.wait(timeout=15) == 0
            assert start(rc9).wait(timeout=15) == 0
            assert ready() == key_stable and r.poll() is None
            print("PASS: native readiness, lower/equal rejection, revision upgrade, crash rollback, stable release precedence", flush=True)
        finally:
            for p in processes:
                if p.poll() is None:
                    p.terminate()
            for p in processes:
                try:
                    p.wait(timeout=5)
                except subprocess.TimeoutExpired:
                    p.kill()
                    p.wait()
            for log in logs:
                print(f"--- {log.name} ---")
                print(log.read_text(errors="replace"))

if __name__ == "__main__":
    main()
