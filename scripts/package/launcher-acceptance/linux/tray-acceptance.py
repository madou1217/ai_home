#!/usr/bin/env python3
"""Exercise the shipped GTK tray in a disposable X11/DBus session.

This drives real GTK windows, X11 input, focus and DBus tray callbacks. Run under
dbus-run-session with a separate Xvfb/Xorg display and a real window manager.
"""
import argparse
import hashlib
import json
import os
import pathlib
import re
import subprocess
import sys
import tempfile
import time


def command(*args, check=True):
    return subprocess.run(args, check=check, capture_output=True, text=True,
                          timeout=10).stdout.strip()


def wait_for(check, message, seconds=10):
    until = time.monotonic() + seconds
    while time.monotonic() < until:
        value = check()
        if value:
            return value
        time.sleep(0.05)
    raise RuntimeError(message)


def windows(pid, title, visible=False):
    args = ["xdotool", "search", "--all", "--pid", str(pid), "--name",
            "^" + re.escape(title) + "$"]
    if visible:
        args.insert(2, "--onlyvisible")
    result = subprocess.run(args, capture_output=True, text=True, timeout=5)
    return result.stdout.split()


def geometry(window):
    info = command("xwininfo", "-id", window)
    names = ("Absolute upper-left X", "Absolute upper-left Y", "Width", "Height")
    bounds = []
    for name in names:
        value = re.search(re.escape(name) + r":\s*(-?\d+)", info)
        if value is None:
            raise RuntimeError("missing window geometry: " + info)
        bounds.append(int(value.group(1)))
    return bounds


def mapped(window):
    return "Map State: IsViewable" in command("xwininfo", "-id", window)


def pointer_path():
    """Return the real X11 window ancestry under the pointer, including WM frames."""
    import ctypes
    x11 = ctypes.CDLL("libX11.so.6")
    x11.XOpenDisplay.argtypes = [ctypes.c_char_p]
    x11.XOpenDisplay.restype = ctypes.c_void_p
    x11.XDefaultRootWindow.argtypes = [ctypes.c_void_p]
    x11.XDefaultRootWindow.restype = ctypes.c_ulong
    x11.XQueryPointer.argtypes = [ctypes.c_void_p, ctypes.c_ulong,
                                 ctypes.POINTER(ctypes.c_ulong), ctypes.POINTER(ctypes.c_ulong),
                                 ctypes.POINTER(ctypes.c_int), ctypes.POINTER(ctypes.c_int),
                                 ctypes.POINTER(ctypes.c_int), ctypes.POINTER(ctypes.c_int),
                                 ctypes.POINTER(ctypes.c_uint)]
    x11.XCloseDisplay.argtypes = [ctypes.c_void_p]
    display = x11.XOpenDisplay(None)
    if not display:
        raise RuntimeError("Cannot inspect pointer target")
    try:
        window = x11.XDefaultRootWindow(display)
        path = []
        for _ in range(20):
            path.append(window)
            root, child = ctypes.c_ulong(), ctypes.c_ulong()
            rx, ry, wx, wy = (ctypes.c_int() for _ in range(4))
            mask = ctypes.c_uint()
            if not x11.XQueryPointer(display, window, ctypes.byref(root), ctypes.byref(child),
                                     ctypes.byref(rx), ctypes.byref(ry), ctypes.byref(wx),
                                     ctypes.byref(wy), ctypes.byref(mask)):
                break
            if not child.value:
                break
            window = child.value
        return path
    finally:
        x11.XCloseDisplay(display)


def focus_probe(title):
    import gi
    gi.require_version("Gtk", "4.0")
    from gi.repository import Gtk
    app = Gtk.Application(application_id="dev.aih.tray.acceptance.focus")
    def activate(application):
        window = Gtk.ApplicationWindow(application=application, title=title)
        window.set_default_size(220, 100)
        window.set_decorated(False)
        window.set_child(Gtk.Label(label="AIH tray focus acceptance"))
        window.present()
    app.connect("activate", activate)
    return app.run([])


def main():
    if len(sys.argv) == 3 and sys.argv[1] == "--focus-probe":
        return focus_probe(sys.argv[2])
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--native", type=pathlib.Path, required=True)
    parser.add_argument("--evidence", type=pathlib.Path, required=True)
    parser.add_argument("--scale", type=int, choices=(1, 2, 3), default=1)
    parser.add_argument("--expect-monitors", type=int, default=1)
    parser.add_argument("--disposable-display", required=True)
    args = parser.parse_args()
    display = os.environ.get("DISPLAY", "")
    if display != args.disposable_display or not re.fullmatch(r":[1-9]\d*(?:\.0)?", display):
        raise RuntimeError("Refusing input outside the explicitly selected disposable X11 display")
    if not os.environ.get("DBUS_SESSION_BUS_ADDRESS"):
        raise RuntimeError("Run under dbus-run-session")
    os.environ.update(GDK_BACKEND="x11", GDK_SCALE=str(args.scale),
                      GSK_RENDERER="cairo", LIBGL_ALWAYS_SOFTWARE="1",
                      GSETTINGS_BACKEND="memory", XDG_CURRENT_DESKTOP="AIH_ACCEPTANCE",
                      XDG_SESSION_TYPE="x11")
    os.environ.pop("WAYLAND_DISPLAY", None)
    import gi
    gi.require_version("Gtk", "4.0")
    from gi.repository import Gtk, Gdk, Gio, GLib
    Gtk.init()
    monitors = []
    for monitor in Gdk.Display.get_default().get_monitors():
        area = monitor.get_geometry()
        monitors.append(dict(x=area.x, y=area.y, width=area.width,
                             height=area.height, scale=monitor.get_scale_factor(),
                             connector=monitor.get_connector()))
    if len(monitors) != args.expect_monitors:
        raise RuntimeError(f"GDK sees {len(monitors)} monitors, expected {args.expect_monitors}: {monitors}")
    if any(m["scale"] != args.scale for m in monitors):
        raise RuntimeError("GDK did not apply requested scale: " + repr(monitors))
    evidence = args.evidence.resolve()
    evidence.mkdir(parents=True, exist_ok=True)
    binary = args.native.resolve()
    result = dict(architecture=os.uname().machine, native=str(binary),
                  sha256=hashlib.sha256(binary.read_bytes()).hexdigest(),
                  display=display, scale=args.scale, monitors=monitors, cases=[])
    native = probe = None
    log = (evidence / f"native-scale-{args.scale}.log").open("w")
    try:
        with tempfile.TemporaryDirectory(prefix="aih-tray-acceptance-") as runtime:
            os.chmod(runtime, 0o700)
            sock = pathlib.Path(runtime) / "launcher.sock"
            env = dict(os.environ, XDG_RUNTIME_DIR=runtime, AIH_LAUNCH_SOCKET=str(sock))
            native = subprocess.Popen([str(binary)], env=env, stdin=subprocess.PIPE,
                                      stdout=log, stderr=subprocess.STDOUT, text=True)
            native.stdin.write("END\n")
            native.stdin.flush()
            bus = Gio.bus_get_sync(Gio.BusType.SESSION, None)
            def call(destination, path, interface, method, params=None):
                return bus.call_sync(destination, path, interface, method, params,
                                     None, Gio.DBusCallFlags.NONE, 3000, None)
            def owner():
                names = call("org.freedesktop.DBus", "/org/freedesktop/DBus",
                             "org.freedesktop.DBus", "ListNames").unpack()[0]
                for name in names:
                    if not name.startswith(":"):
                        continue
                    try:
                        pid = call("org.freedesktop.DBus", "/org/freedesktop/DBus",
                                   "org.freedesktop.DBus", "GetConnectionUnixProcessID",
                                   GLib.Variant("(s)", (name,))).unpack()[0]
                        if pid == native.pid:
                            xml = call(name, "/StatusNotifierItem", "org.freedesktop.DBus.Introspectable",
                                       "Introspect").unpack()[0]
                            if "org.kde.StatusNotifierItem" in xml:
                                return name
                    except GLib.Error:
                        pass
                if native.poll() is not None:
                    raise RuntimeError("Native helper exited during startup")
                return None
            destination = wait_for(owner, "Native SNI object never became available")
            def toggle(x, y):
                call(destination, "/StatusNotifierItem", "org.kde.StatusNotifierItem",
                     "ContextMenu", GLib.Variant("(ii)", (x, y)))
            def panel():
                found = windows(native.pid, "AI Home Launch menu", True)
                return found[0] if len(found) == 1 else None
            def focused(window):
                return command("xdotool", "getwindowfocus") == str(window)
            scale = args.scale
            for index, monitor in enumerate(monitors):
                x, y = monitor["x"] * scale, monitor["y"] * scale
                width, height = monitor["width"] * scale, monitor["height"] * scale
                corners = [(x + 2, y + 2), (x + width - 2, y + 2),
                           (x + 2, y + height - 2), (x + width - 2, y + height - 2)]
                for corner, anchor in enumerate(corners):
                    toggle(*anchor)
                    window = wait_for(panel, "Tray did not map")
                    wait_for(lambda: focused(window), "Tray did not receive keyboard focus")
                    time.sleep(0.3)
                    px, py, pw, ph = geometry(window)
                    if (pw, ph) != (260 * scale, 184 * scale):
                        raise RuntimeError(f"Tray scaled size mismatch {(px,py,pw,ph)}")
                    if not (x <= px and y <= py and px + pw <= x + width and py + ph <= y + height):
                        raise RuntimeError(f"Tray escaped anchor monitor {monitor}: {(px,py,pw,ph)}")
                    case = dict(monitor=index, corner=corner, anchor=anchor,
                                bounds=[px, py, pw, ph], status="PASS")
                    result["cases"].append(case)
                    print("PASS", json.dumps(case), flush=True)
                    if corner == 1:
                        subprocess.run(["import", "-window", window,
                                        str(evidence / f"tray-scale-{scale}-monitor-{index}.png")],
                                       check=True, timeout=10)
                    command("xdotool", "key", "--clearmodifiers", "Escape")
                    wait_for(lambda: not mapped(window), "Escape did not dismiss")
            monitor = monitors[0]
            anchor = ((monitor["x"] + monitor["width"]) * scale - 2, monitor["y"] * scale + 2)
            title = f"AIH Tray Focus {os.getpid()}"
            probe = subprocess.Popen([sys.executable, __file__, "--focus-probe", title],
                                     env=os.environ, stdout=log, stderr=subprocess.STDOUT)
            probe_window = wait_for(lambda: next(iter(windows(probe.pid, title, True)), None),
                                    "Focus probe did not map")
            command("xdotool", "windowmove", probe_window,
                    str(monitor["x"] * scale + 10), str(monitor["y"] * scale + 400))
            time.sleep(0.2)
            toggle(*anchor)
            window = wait_for(panel, "Tray did not reopen")
            wait_for(lambda: focused(window), "Tray did not focus")
            time.sleep(0.3)
            px, py, pw, ph = geometry(probe_window)
            command("xdotool", "mousemove", str(px + pw // 2), str(py + ph // 2))
            hit = pointer_path()
            if int(probe_window) not in hit:
                raise RuntimeError(f"Outside-click target mismatch {hit}, expected {probe_window}")
            command("xdotool", "click", "1")
            wait_for(lambda: not mapped(window) and focused(probe_window),
                     "Outside click did not dismiss and focus the exact probe")
            result["outside_click"] = "PASS"
            print("PASS outside click on exact probe", flush=True)
            activation_started = time.monotonic()
            toggle(*anchor)
            window = wait_for(panel, "Tray did not reopen for focus test")
            wait_for(lambda: focused(window), "Tray did not focus")
            command("xdotool", "windowactivate", "--sync", probe_window)
            result["activation_confirmed_ms"] = round((time.monotonic() - activation_started) * 1000, 1)
            wait_for(lambda: not mapped(window), "Application activation did not dismiss")
            result["activation_focus_loss"] = "PASS"
            print("PASS activation focus loss", result["activation_confirmed_ms"], "ms after tray request", flush=True)
            toggle(*anchor)
            window = wait_for(panel, "Tray did not reopen for toggle")
            toggle(*anchor)
            wait_for(lambda: not mapped(window), "Second tray request did not close")
            result["repeat_toggle"] = "PASS"
            toggle(*anchor)
            window = wait_for(panel, "Tray did not reopen for quit")
            wait_for(lambda: focused(window), "Quit target did not focus")
            command("xdotool", "key", "--clearmodifiers", "Tab")
            command("xdotool", "key", "--clearmodifiers", "Return")
            if native.wait(timeout=8) != 0 or sock.exists():
                raise RuntimeError("Quit did not cleanly exit/remove control socket")
            result["keyboard_quit"] = "PASS"
            result["status"] = "PASS"
            print("PASS native keyboard quit and socket cleanup", flush=True)
    except Exception as error:
        result["status"] = "FAIL"
        result["error"] = str(error)
        raise
    finally:
        for process in (probe, native):
            if process is not None and process.poll() is None:
                process.terminate()
                try:
                    process.wait(timeout=5)
                except subprocess.TimeoutExpired:
                    process.kill()
                    process.wait(timeout=5)
        log.close()
        (evidence / f"tray-scale-{args.scale}.json").write_text(
            json.dumps(result, ensure_ascii=False, indent=2) + "\n")


if __name__ == "__main__":
    sys.exit(main() or 0)
