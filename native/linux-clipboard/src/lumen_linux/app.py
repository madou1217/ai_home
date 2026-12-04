"""Paste Lumen V15 Linux Native Application entrypoint and IPC coordinator.

Hosts the three strictly separate native GTK4 surfaces sharing one reactive
`ClipboardStore`, one `PreviewRegistry`, and one `BoundedPreviewCache`:
1. `V15LibraryWindow` (V15 GNOME/GTK4 3-pane App Management Window — Phase L2)
2. `V15OrbitController` (V15 multi-display continuous screen-edge Orbit rail — Phase L1)
3. `V15QuickLookWindow` (V15 640px floating Quick Look peek modal — Phase L3)
"""

from __future__ import annotations

import argparse
import json
import os
import sys
import socket
import threading
from pathlib import Path
from typing import Any, Optional

from . import APP_ID, __version__
from .instance import listen
from .entrypoint import main
from .api import ClipboardStore
from .capabilities import Adw, CAPABILITIES, Gdk, Gio, GLib, Gtk
from .theme import CssThemeManager
from .v15.library_tokens import V15LibCssProvider, V15LibraryPrefs
from .v15.library_window import V15LibraryWindow
from .v15.orbit_controller import V15OrbitController
from .v15.platform_orbit import V15LinuxPlatformOrbitHelper
from .v15.quicklook_window import V15QuickLookCssProvider, V15QuickLookWindow
from .v15.tokens import V15CssProvider


_BaseApplication = Adw.Application if Adw is not None else Gtk.Application


def _build_arg_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(
        prog="aih-lumen",
        description="Paste Lumen V15 — Native Linux GTK4/Adwaita Clipboard Client",
    )
    parser.add_argument("--app", "--workspace", action="store_true", help="Open App Management Window (default)")
    parser.add_argument("--orbit", action="store_true", help="Open separate Orbit screen-edge rail")
    parser.add_argument("--toggle-orbit", action="store_true", help="Toggle Orbit screen-edge rail")
    parser.add_argument("--screenshot", action="store_true", help="Select a screen region and copy it")
    parser.add_argument("--both", action="store_true", help="Open both App Management Window and Orbit rail")
    parser.add_argument("--preview", nargs="+", metavar="FILE", help="Open shared native Quick Look on local files")
    parser.add_argument("--position", choices=["bottom", "left", "right"], help="Override Orbit edge anchor")
    parser.add_argument("--origin", default="", help="AIH Server origin URL (key read from env/IPC/aih.db)")
    parser.add_argument("--ipc", action="store_true", help="Read NDJSON control commands from stdin")
    parser.add_argument("--non-unique", action="store_true", help=argparse.SUPPRESS)
    parser.add_argument("--capabilities", action="store_true", help="Print detected GTK4/Linux capabilities and exit")
    parser.add_argument("--version", action="version", version=f"aih-lumen {__version__}")
    return parser


class LumenLinuxApplication(_BaseApplication):
    def __init__(self, listener: socket.socket) -> None:
        super().__init__(application_id=APP_ID, flags=Gio.ApplicationFlags.HANDLES_COMMAND_LINE)
        self._listener = listener
        self._store = ClipboardStore.shared()
        self._workspace: Optional[V15LibraryWindow] = None
        self._orbit: Optional[V15OrbitController] = None
        self._preview: Optional[V15QuickLookWindow] = None
        self._retiring = False
        from .screenshot import Screenshot
        self._screenshot = Screenshot(self._capture_error)
        self._capture_shortcut = None
        self._orbit_shortcut = None
        self._shortcut_started = False
        self._ipc_started = False
        self._holding = False

    def do_startup(self) -> None:
        _BaseApplication.do_startup(self)
        display = Gdk.Display.get_default()
        if display:
            Gtk.IconTheme.get_for_display(display).add_search_path(str(Path(__file__).parent / "icons"))
        Gtk.Window.set_default_icon_name(APP_ID)
        listen(self._listener, lambda request, result: GLib.idle_add(self._receive, request, result))
        from .releases import release_check
        def notify_update(message, latest):
            if latest:
                notice = Gio.Notification.new("Lumen 有新版本")
                notice.set_body(message)
                notice.set_default_action("app.show-app")
                self.send_notification("release", notice)
        release_check.check(notify_update)
        CssThemeManager.ensure_installed()
        V15CssProvider.ensure_installed()
        V15LibCssProvider.ensure_installed()
        V15QuickLookCssProvider.ensure_installed()

        for name, cb in (
            ("show-app", lambda _a, _p: self.show_app()),
            ("screenshot", lambda _a, _p: self._screenshot.take()),
            ("show-orbit", lambda _a, _p: self.show_orbit()),
            ("toggle-orbit", lambda _a, _p: self.toggle_orbit()),
            ("hide-orbit", lambda _a, _p: self.hide_orbit()),
            ("new-clip", lambda _a, _p: self.open_new_clip()),
            ("quit", lambda _a, _p: self._request_quit()),
        ):
            act = Gio.SimpleAction.new(name, None)
            act.connect("activate", cb)
            self.add_action(act)

    def _ensure_surfaces(self) -> None:
        if self._preview is None:
            self._preview = V15QuickLookWindow.shared(self)
        if self._workspace is None:
            self._workspace = V15LibraryWindow(application=self)
            self._workspace.settings_view.capture_button.connect("clicked", lambda _button: self._screenshot.take())
            self._workspace.settings_view.bind_shortcut = self._bind_orbit_shortcut
            self._workspace.on_open_orbit = self.show_orbit
            self._workspace.on_quick_orbit_position_changed = self._on_orbit_position_changed
        if self._orbit is None:
            self._orbit = V15OrbitController(application=self)
            self._orbit.on_open_workspace = self.show_app
            self._orbit.on_open_workspace_with_selection = self.show_app
            self._orbit.get_own_windows = self._own_windows

    def _bind_orbit_shortcut(self, value: str) -> str:
        from .orbit_shortcut import create
        try:
            if self._orbit_shortcut is None:
                self._orbit_shortcut = create(self.toggle_orbit)
            self._orbit_shortcut.bind(value)
            return ""
        except Exception as exc:
            return f"快捷键不可用 · {exc}"

    def _capture_error(self, message):
        notice = Gio.Notification.new("Lumen 区域截屏")
        notice.set_body(message)
        self.send_notification("screenshot", notice)
        if self._workspace is not None:
            self._workspace.settings_view.capture_status.set_text(message)

    def _own_windows(self) -> list[Gtk.Window]:
        wins: list[Gtk.Window] = []
        for w in (self._workspace, self._preview):
            if w is not None:
                wins.append(w)
        if self._orbit is not None:
            wins.extend(self._orbit.own_windows())
        return wins

    def _on_orbit_position_changed(self, pos: str) -> None:
        if self._orbit is not None:
            self._orbit.set_edge_position(pos)

    def show_app(self, select_item_id: Optional[str] = None) -> None:
        self._ensure_surfaces()
        assert self._workspace is not None
        if select_item_id:
            if hasattr(self._workspace, "select_item_by_id"):
                self._workspace.select_item_by_id(select_item_id)
            elif hasattr(self._workspace, "_selected_id"):
                self._workspace._selected_id = select_item_id
        self._workspace.show_workspace()

    def show_orbit(self) -> None:
        self._ensure_surfaces()
        assert self._orbit is not None
        self._orbit.show_rail()

    def toggle_orbit(self) -> None:
        self._ensure_surfaces()
        assert self._orbit is not None
        self._orbit.toggle_rail()

    def hide_orbit(self) -> None:
        if self._orbit is not None:
            self._orbit.hide_rail(restore_focus=True)

    def open_new_clip(self) -> None:
        self.show_app()
        assert self._workspace is not None
        self._workspace.open_new_clip_dialog()

    def do_activate(self) -> None:
        self._store.ensure_configured_from_local()
        self.show_app()

    def do_command_line(self, command_line: Gio.ApplicationCommandLine) -> int:
        return self._activate_args(command_line.get_arguments()[1:], command_line.get_cwd() or os.getcwd(), local=True)

    def _receive(self, request, result) -> bool:
        events = []
        try:
            args = request.get("argv")
            if isinstance(args, list) and all(isinstance(arg, str) for arg in args):
                version = str(request.get("version") or "").split(".")
                newer = len(version) == 3 and all(v.isdecimal() and len(v) <= 6 for v in version) and (
                    tuple(map(int, version)) > tuple(map(int, __version__.split(".")))
                )
                editing = any(w.get_modal() and w.get_visible() for w in self.get_windows())
                if self._retiring or (newer and not editing):
                    result.set_result({"handoff": True})
                    if not self._retiring:
                        self._retiring = True
                        GLib.timeout_add(150, self._request_quit)
                    return False
                code = self._activate_args(args, str(request.get("cwd") or ""), local=False)
                if code == 0 and "--ipc" in args:
                    events.append(self._ready())
            elif isinstance(request.get("message"), dict):
                self._handle_ipc_message(request["message"], events.append)
                code = 0
            else:
                code = 1
            result.set_result({"code": code, "events": events})
        except Exception as err:
            result.set_result({"code": 1, "events": [{"event": "error", "message": str(err)}]})
        return False

    def _activate_args(self, argv: list[str], cwd: str, local: bool) -> int:
        parser = _build_arg_parser()
        try:
            args = parser.parse_args(argv)
        except SystemExit as exc:
            return int(exc.code or 0)

        if args.origin:
            self._store.configure(origin=args.origin, management_key="")
        else:
            self._store.ensure_configured_from_local()

        self._ensure_surfaces()
        if not self._shortcut_started and not args.preview:
            self._shortcut_started = True
            from .orbit_shortcut import create
            try:
                self._capture_shortcut = create(self._screenshot.take, screenshot=True)
                self._capture_shortcut.bind("Ctrl+Alt+S")
            except Exception as exc:
                self._workspace.settings_view.capture_status.set_text(str(exc))
            value = V15LibraryPrefs.orbit_hotkey()
            error = self._bind_orbit_shortcut(value)
            self._workspace.settings_view.hotkey_status.set_text(error or f"已启用 {value}")
        if args.position and self._orbit is not None:
            self._orbit.set_edge_position(args.position)

        if args.ipc and local and not self._ipc_started:
            self._ipc_started = True
            if not self._holding:
                self.hold()
                self._holding = True
            self._start_ipc_reader()

        if args.preview:
            assert self._preview is not None
            self._preview.present_local_files([os.path.join(cwd, path) for path in args.preview])
            return 0

        if args.screenshot:
            self._screenshot.take()
        elif args.both:
            self.show_app()
            self.show_orbit()
        elif args.toggle_orbit:
            self.toggle_orbit()
        elif args.orbit:
            self.show_orbit()
        elif not args.ipc or args.app:
            self.show_app()
        return 0

    def _start_ipc_reader(self) -> None:
        """NDJSON stdin IPC compatible with server-managed helper protocol."""

        def _emit(payload: dict[str, Any]) -> None:
            try:
                sys.stdout.write(json.dumps(payload, ensure_ascii=False) + "\n")
                sys.stdout.flush()
            except OSError:
                pass

        _emit(self._ready())

        def _reader() -> None:
            for raw in sys.stdin:
                line = raw.strip()
                if not line:
                    continue
                try:
                    msg = json.loads(line)
                except ValueError:
                    continue
                if isinstance(msg, dict):
                    GLib.idle_add(self._handle_ipc_message, msg, _emit, priority=GLib.PRIORITY_DEFAULT)
            GLib.idle_add(self._request_quit, priority=GLib.PRIORITY_DEFAULT)

        threading.Thread(target=_reader, name="lumen-ipc", daemon=True).start()

    def _ready(self) -> dict:
        orbit_cap = (
            self._orbit.capability_report.to_dict()
            if self._orbit is not None
            else V15LinuxPlatformOrbitHelper.probe_capability_summary().to_dict()
        )
        return {
            "event": "ready",
            "version": __version__,
            "capabilities": CAPABILITIES.summary_lines(),
            "v15_orbit": orbit_cap,
        }

    def _request_quit(self) -> bool:
        for win in (self._preview, self._workspace):
            if win is not None:
                try:
                    win.set_hide_on_close(False)
                    win.shutdown()
                    win.destroy()
                except Exception:
                    pass
        if self._orbit is not None:
            try:
                self._orbit.shutdown()
            except Exception:
                pass
        self._preview = None
        self._orbit = None
        self._workspace = None
        if self._holding:
            self._holding = False
            try:
                self.release()
            except Exception:
                pass
        self.quit()
        return False

    def _handle_ipc_message(self, msg: dict[str, Any], emit: Any) -> bool:
        cmd = str(msg.get("type") or msg.get("event") or msg.get("command") or "").strip()
        if cmd == "configure":
            origin = str(msg.get("clipboardOrigin") or msg.get("origin") or "")
            key = str(msg.get("clipboardKey") or msg.get("managementKey") or "")
            pos = str(msg.get("quickOrbitPosition") or "")
            self._store.configure(origin=origin, management_key=key)
            if pos and self._orbit is not None:
                self._orbit.set_edge_position(pos)
            emit({"event": "configured", "ok": self._store.is_configured})
        elif cmd in ("clipboard.open", "app.show"):
            self.show_app()
        elif cmd == "orbit.show":
            self.show_orbit()
        elif cmd == "orbit.hide":
            self.hide_orbit()
        elif cmd == "orbit.toggle":
            self.toggle_orbit()
        elif cmd == "preview.files":
            files = msg.get("files") or []
            if isinstance(files, list) and files:
                self._ensure_surfaces()
                assert self._preview is not None
                self._preview.present_local_files([str(p) for p in files])
        elif cmd == "quit":
            emit({"event": "quitting"})
            self._request_quit()
        return False

    def do_shutdown(self) -> None:
        for binding in (self._orbit_shortcut, self._capture_shortcut):
            if binding is not None:
                binding.close()
        if self._preview is not None:
            self._preview.shutdown()
            self._preview = None
        if self._orbit is not None:
            self._orbit.shutdown()
            self._orbit = None
        if self._workspace is not None:
            self._workspace.shutdown()
            self._workspace = None
        self._store.shutdown()
        _BaseApplication.do_shutdown(self)


def run(raw_argv: list[str], listener: Optional[socket.socket] = None) -> int:
    # Fast-path flags that do not need a display server
    if "--capabilities" in raw_argv:
        orbit_report = V15LinuxPlatformOrbitHelper.probe_capability_summary()
        print(json.dumps({
            "version": __version__,
            "gtk": CAPABILITIES.gtk_version,
            "summary": [*CAPABILITIES.summary_lines(), orbit_report.summary_line()],
            "details": CAPABILITIES.__dict__,
            "v15_orbit": orbit_report.to_dict(),
        }, ensure_ascii=False, indent=2))
        return 0
    if "-h" in raw_argv or "--help" in raw_argv or "--version" in raw_argv:
        _build_arg_parser().parse_args(raw_argv)
        return 0

    if listener is None:
        raise RuntimeError("Paste Lumen has no activation socket")
    app = LumenLinuxApplication(listener)
    return int(app.run([sys.argv[0], *raw_argv]))


if __name__ == "__main__":
    raise SystemExit(main())
