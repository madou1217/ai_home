"""Own Lumen shortcuts in the current graphical session."""
import os
import shutil

from .capabilities import Gio, GLib, Gtk


class X11Binding:
    def __init__(self, activate, key="v"):
        from Xlib import X, XK, display, error
        self.x, self.error = X, error
        self.display = display.Display()
        self.root = self.display.screen().root
        self.key = self.display.keysym_to_keycode(XK.string_to_keysym(key))
        num = self.display.keysym_to_keycode(XK.string_to_keysym("Num_Lock"))
        num_mask = next((1 << i for i, keys in enumerate(self.display.get_modifier_mapping()) if num and num in keys), 0)
        self.locks = {0, X.LockMask, num_mask, num_mask | X.LockMask}
        self.active = None
        self.activate = activate
        self.watch = GLib.io_add_watch(self.display.fileno(), GLib.IO_IN | GLib.IO_HUP, self._event)

    def _event(self, _fd, condition):
        if condition & GLib.IO_HUP:
            self.watch = 0
            return False
        while self.display.pending_events():
            event = self.display.next_event()
            if event.type == self.x.KeyPress and event.detail == self.key:
                self.activate()
        return True

    def _release(self, mods):
        for lock in self.locks:
            self.root.ungrab_key(self.key, mods | lock)
        self.display.sync()

    def bind(self, value):
        x = self.x
        mods = {"Alt+V": x.Mod1Mask, "Ctrl+Shift+V": x.ControlMask | x.ShiftMask,
                "Ctrl+Alt+V": x.ControlMask | x.Mod1Mask, "Ctrl+Alt+S": x.ControlMask | x.Mod1Mask}[value]
        if mods == self.active:
            return
        rejected = self.error.CatchError(self.error.BadAccess)
        for lock in self.locks:
            self.root.grab_key(self.key, mods | lock, False, x.GrabModeAsync, x.GrabModeAsync, onerror=rejected)
        self.display.sync()
        if rejected.get_error():
            self._release(mods)
            raise ValueError(f"{value} 已被系统或其他应用占用")
        if self.active is not None:
            self._release(self.active)
        self.active = mods

    def close(self):
        if self.watch:
            GLib.source_remove(self.watch)
        self.display.close()


class GnomeBinding:
    media = "org.gnome.settings-daemon.plugins.media-keys"
    def __init__(self, screenshot=False):
        action = "screenshot" if screenshot else "orbit"
        self.name = "Lumen 区域截屏" if screenshot else "Lumen Orbit"
        self.path = f"/org/gnome/settings-daemon/plugins/media-keys/custom-keybindings/aih-lumen-{action}/"
        flag = "--screenshot" if screenshot else "--toggle-orbit"
        self.source = Gio.SettingsSchemaSource.get_default()
        self.schema = self.source.lookup(self.media + ".custom-keybinding", True)
        app = shutil.which("aih-lumen")
        if not self.schema or not self.source.lookup(self.media, True) or not app:
            raise RuntimeError(f"请在系统快捷键设置中绑定 aih-lumen {flag}")
        self.command = GLib.shell_quote(app) + " " + flag
        self.settings = Gio.Settings.new(self.media)
        self.binding = Gio.Settings.new_full(self.schema, None, self.path)

    @staticmethod
    def same(a, b):
        valid, key, mods = Gtk.accelerator_parse(a)
        return bool(valid and (valid, key, mods) == tuple(Gtk.accelerator_parse(b)))

    def bind(self, value):
        desired = {"Alt+V": "<Alt>v", "Ctrl+Alt+V": "<Control><Alt>v",
                   "Ctrl+Shift+V": "<Control><Shift>v", "Ctrl+Alt+S": "<Control><Alt>s"}[value]
        paths = self.settings.get_strv("custom-keybindings")
        current = self.binding.get_string("command")
        if current and current != self.command:
            raise ValueError("同名系统快捷键归其他程序使用")
        others = [Gio.Settings.new_full(self.schema, None, p).get_string("binding") for p in paths if p != self.path]
        for name in (self.media, "org.gnome.desktop.wm.keybindings", "org.gnome.mutter.keybindings", "org.gnome.shell.keybindings"):
            schema = self.source.lookup(name, True)
            if not schema:
                continue
            settings = Gio.Settings.new_full(schema, None, None)
            for key in schema.list_keys():
                variant = settings.get_value(key)
                if key == "custom-keybindings":
                    continue
                if variant.get_type_string() == "as":
                    others.extend(variant.unpack())
                elif variant.get_type_string() == "s":
                    others.append(variant.unpack())
        if any(accel and self.same(accel, desired) for accel in others):
            raise ValueError(f"{value} 已被系统或其他应用占用")
        self.binding.delay()
        if not all(self.binding.set_string(k, v) for k, v in (("name", self.name), ("command", self.command), ("binding", desired))):
            self.binding.revert()
            raise ValueError("系统拒绝写入快捷键")
        if self.path not in paths and not self.settings.set_strv("custom-keybindings", paths + [self.path]):
            self.binding.revert()
            raise ValueError("系统拒绝启用快捷键")
        self.binding.apply()
        Gio.Settings.sync()

    def close(self):
        # GNOME launches the app on demand. Keep the user's system binding after exit.
        pass


def create(activate, *, screenshot=False):
    if os.environ.get("XDG_SESSION_TYPE") == "wayland" or os.environ.get("WAYLAND_DISPLAY"):
        if "GNOME" in os.environ.get("XDG_CURRENT_DESKTOP", "").upper():
            return GnomeBinding(screenshot)
        flag = "--screenshot" if screenshot else "--toggle-orbit"
        raise RuntimeError(f"请在当前桌面的系统快捷键设置中绑定 aih-lumen {flag}")
    return X11Binding(activate, "s" if screenshot else "v")
