"""Interactive region capture for the graphical session."""
import os
import shutil
import tempfile
import uuid
from pathlib import Path

from .capabilities import Gdk, Gio, GLib


class Screenshot:
    def __init__(self, notify):
        self.notify = notify
        self.pending = False

    def take(self):
        if self.pending:
            return
        self.pending = True
        try:
            wayland = os.environ.get("WAYLAND_DISPLAY") or os.environ.get("XDG_SESSION_TYPE") == "wayland"
            if not wayland and (shutil.which("scrot") or shutil.which("import")):
                self._x11()
            else:
                self._portal()
        except Exception as exc:
            self._finish(error=exc)

    def _finish(self, file=None, error=None):
        self.pending = False
        try:
            if error:
                raise error
            if file:
                texture = Gdk.Texture.new_from_file(file)
                png = Gdk.ContentProvider.new_for_bytes("image/png", texture.save_to_png_bytes())
                if not Gdk.Display.get_default().get_clipboard().set_content(png):
                    raise RuntimeError("无法写入剪贴板")
        except Exception as exc:
            self.notify(f"截屏失败 · {exc}")

    def _x11(self):
        temp = tempfile.TemporaryDirectory(prefix="lumen-screenshot-")
        path = os.path.join(temp.name, "selection.png")
        cmd = ["scrot", "--select", path] if shutil.which("scrot") else ["import", "-silent", "png:" + path]
        process = Gio.Subprocess.new(cmd, Gio.SubprocessFlags.STDERR_SILENCE)

        def completed(proc, result):
            try:
                proc.wait_finish(result)
                self._finish(Gio.File.new_for_path(path) if proc.get_successful() and Path(path).is_file() else None)
            except GLib.Error as exc:
                self._finish(error=exc)
            finally:
                temp.cleanup()

        process.wait_async(None, completed)

    def _portal(self):
        bus = Gio.bus_get_sync(Gio.BusType.SESSION, None)
        service = "org.freedesktop.portal.Desktop"
        token = "lumen" + uuid.uuid4().hex
        sender = bus.get_unique_name()[1:].replace(".", "_")
        path = f"/org/freedesktop/portal/desktop/request/{sender}/{token}"
        subscription = 0

        def response(_bus, _sender, _path, _interface, _signal, parameters):
            bus.signal_unsubscribe(subscription)
            code, values = parameters.unpack()
            uri = values.get("uri")
            if code == 0 and uri:
                self._finish(Gio.File.new_for_uri(uri))
            elif code == 1:
                self._finish()
            else:
                self._finish(error=RuntimeError("桌面截图服务无法完成选区截图"))

        def subscribe(request):
            return bus.signal_subscribe(service, "org.freedesktop.portal.Request", "Response", request,
                                        None, Gio.DBusSignalFlags.NONE, response)

        subscription = subscribe(path)

        def requested(conn, result):
            nonlocal subscription
            try:
                returned, = conn.call_finish(result).unpack()
                if returned != path:
                    conn.signal_unsubscribe(subscription)
                    subscription = subscribe(returned)
            except GLib.Error as exc:
                conn.signal_unsubscribe(subscription)
                self._finish(error=exc)

        options = {"interactive": GLib.Variant("b", True), "handle_token": GLib.Variant("s", token)}
        bus.call(service, "/org/freedesktop/portal/desktop", "org.freedesktop.portal.Screenshot",
                 "Screenshot", GLib.Variant("(sa{sv})", ("", options)), GLib.VariantType("(o)"),
                 Gio.DBusCallFlags.NONE, -1, None, requested)
