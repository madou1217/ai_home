#!/usr/bin/env python3
"""Collect Linux renderer startup evidence without changing sandbox policy."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import shutil
import signal
import subprocess
import sys
import tempfile
import time


def capture(command, timeout=15):
    try:
        result = subprocess.run(command, text=True, capture_output=True, timeout=timeout)
        return {"command": command, "exit_code": result.returncode,
                "stdout": result.stdout[-32000:], "stderr": result.stderr[-16000:]}
    except (OSError, subprocess.TimeoutExpired) as error:
        return {"command": command, "error": str(error)}


def renderer_probe(native, evidence):
    # Stage only the production executable and its five runtime resources. The
    # checkout, user's display and existing native helper are never changed.
    source_assets = native.parent / "launcher-porcelain"
    if not source_assets.is_dir():
        source_assets = Path(__file__).resolve().parents[4] / "assets/launcher/porcelain"
    with tempfile.TemporaryDirectory(prefix="aih-renderer-diagnostics-") as temporary:
        root = Path(temporary)
        executable = root / "aih-launch-ui"
        shutil.copy2(native, executable)
        for name in ("index.html", "fonts/Inter.ttf", "fonts/NotoSansSC.ttf",
                     "fonts/Inter-OFL.txt", "fonts/NotoSansSC-OFL.txt"):
            destination = root / "launcher-porcelain" / name
            destination.parent.mkdir(parents=True, exist_ok=True)
            shutil.copy2(source_assets / name, destination)
        runtime = root / "runtime"
        runtime.mkdir(mode=0o700)
        environment = dict(os.environ, XDG_RUNTIME_DIR=str(runtime),
                           AIH_HOME_DIR=str(root / "state"),
                           AIH_LAUNCH_SOCKET=str(runtime / "launcher.sock"),
                           GDK_BACKEND="x11", GSK_RENDERER="cairo",
                           XDG_SESSION_TYPE="x11", XDG_CURRENT_DESKTOP="",
                           LIBGL_ALWAYS_SOFTWARE="1")
        environment.pop("WAYLAND_DISPLAY", None)
        environment.pop("AIH_LAUNCH_RESTORE_QUERY", None)
        environment.pop("AIH_LAUNCH_RESTORE_VISIBLE", None)
        output = evidence / "renderer-direct.log"
        result = {"binary_sha256": hashlib.sha256(native.read_bytes()).hexdigest(),
                  "ready_seen": False, "display": environment.get("DISPLAY")}
        with output.open("w") as log:
            process = subprocess.Popen([str(executable)], env=environment,
                                       stdin=subprocess.PIPE, stdout=log,
                                       stderr=subprocess.STDOUT, text=True,
                                       start_new_session=True)
            try:
                try:
                    process.stdin.write("END\n")
                    process.stdin.flush()
                except BrokenPipeError:
                    pass
                deadline = time.monotonic() + 18
                while process.poll() is None and time.monotonic() < deadline:
                    if "renderer-ready" in output.read_text(errors="replace"):
                        result["ready_seen"] = True
                        break
                    time.sleep(0.1)
                result["natural_exit_code"] = process.poll()
                result["ready_seen"] = "renderer-ready" in output.read_text(errors="replace")
            finally:
                if process.poll() is None:
                    # This new session contains only our isolated renderer tree.
                    try:
                        os.killpg(process.pid, signal.SIGTERM)
                    except ProcessLookupError:
                        pass
                    try:
                        process.wait(timeout=5)
                    except subprocess.TimeoutExpired:
                        try:
                            os.killpg(process.pid, signal.SIGKILL)
                        except ProcessLookupError:
                            pass
                        process.wait()
                try:
                    process.stdin.close()
                except BrokenPipeError:
                    pass
        (evidence / "renderer-direct.json").write_text(json.dumps(result, indent=2) + "\n")
        print(json.dumps(result), flush=True)
        print(output.read_text(errors="replace"), flush=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("native", type=Path)
    parser.add_argument("evidence", type=Path)
    parser.add_argument("--renderer-probe", action="store_true")
    args = parser.parse_args()
    native, evidence = args.native.resolve(), args.evidence.resolve()
    evidence.mkdir(parents=True, exist_ok=True)
    if args.renderer_probe:
        renderer_probe(native, evidence)
        return
    result = {"architecture": os.uname().machine, "native": str(native), "policy": {}}
    for name in ("/proc/sys/kernel/apparmor_restrict_unprivileged_userns",
                 "/proc/sys/kernel/unprivileged_userns_clone", "/proc/self/attr/current"):
        try:
            result["policy"][name] = Path(name).read_text().strip()
        except OSError as error:
            result["policy"][name] = str(error)
    result["sandbox_environment"] = {name: os.environ.get(name) for name in
                                     ("WEBKIT_DISABLE_SANDBOX_THIS_IS_DANGEROUS",
                                      "WEBKIT_FORCE_SANDBOX")}
    commands = [
        ["dpkg-query", "-W", "bubblewrap", "xdg-dbus-proxy", "libwebkitgtk-6.0-4", "apparmor"],
        ["bwrap", "--version"], ["xdg-dbus-proxy", "--version"],
        ["unshare", "--user", "--map-root-user", "/bin/true"],
        ["bwrap", "--unshare-user", "--uid", "0", "--gid", "0", "--ro-bind", "/", "/", "/bin/true"],
        ["sudo", "-n", "aa-status", "--json"],
    ]
    result["probes"] = [capture(command) for command in commands]
    direct = capture(["xvfb-run", "-a", "-s", "-screen 0 1920x1080x24",
                      "dbus-run-session", "--", sys.executable, str(Path(__file__).resolve()),
                      str(native), str(evidence), "--renderer-probe"], timeout=35)
    (evidence / "renderer-direct-session.log").write_text(direct.get("stdout", "") + direct.get("stderr", ""))
    result["renderer_probe"] = direct
    kernel = capture(["sudo", "-n", "journalctl", "-k", "--since", "5 minutes ago",
                      "--no-pager", "-n", "300"])
    if "stdout" in kernel:
        kernel["stdout"] = "\n".join(line for line in kernel["stdout"].splitlines()
                                      if any(word in line.lower() for word in
                                             ("apparmor", "denied", "userns", "bwrap", "aih-launch")))
    result["kernel_security_log"] = kernel
    (evidence / "linux-startup-diagnostics.json").write_text(json.dumps(result, indent=2) + "\n")
    print(json.dumps(result, indent=2), flush=True)


if __name__ == "__main__":
    main()
