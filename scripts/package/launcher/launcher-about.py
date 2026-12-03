"""Installed Linux launcher's native About window and background release prompt."""

import fcntl
import json
import subprocess
import sys
import time
from pathlib import Path

import gi

gi.require_version("Gtk", "4.0")
from gi.repository import GLib, Gtk

from lumen_linux.releases import ReleaseCheck


version = json.loads(Path(__file__).with_name("package.json").read_text())["version"]
release = ReleaseCheck("launcher-linux", "AIH-Launcher", version)


def background():
    cache = Path(GLib.get_user_cache_dir()) / "aih-launcher"
    cache.mkdir(parents=True, exist_ok=True)
    with (cache / "release-check").open("a+") as stamp:
        try:
            fcntl.flock(stamp, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            return
        stamp.seek(0)
        if stamp.read().strip() == version and time.time() - stamp.stat().st_mtime < 21600:
            return
        stamp.seek(0)
        stamp.truncate()
        stamp.write(version)
        stamp.flush()
        loop = GLib.MainLoop()

        def finished(message, latest):
            if latest:
                subprocess.Popen(["notify-send", "--app-name=AIH Launcher", "AIH Launcher 有更新",
                                  message + " · 打开启动器的「关于与更新」即可下载"])
            loop.quit()

        release.check(finished)
        loop.run()


def present(app):
    if app.get_active_window():
        app.get_active_window().present()
        return
    window = Gtk.ApplicationWindow(application=app, title="关于与更新")
    window.set_default_size(340, 190)
    box = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=10)
    for edge in ("top", "bottom", "start", "end"):
        getattr(box, "set_margin_" + edge)(22)
    title = Gtk.Label(label="AIH Launcher", xalign=0)
    title.add_css_class("title-2")
    box.append(title)
    box.append(Gtk.Label(label="版本 " + version, xalign=0))
    status = Gtk.Label(xalign=0, wrap=True)
    status.set_accessible_role(Gtk.AccessibleRole.STATUS)
    box.append(status)
    button = Gtk.Button(label="检查更新", halign=Gtk.Align.START)
    box.append(button)

    def finished(message, latest):
        status.set_text(message)
        button.set_label("下载新版本" if latest else "再次检查")
        button.set_sensitive(True)

    def check(_):
        if release.latest:
            release.open_latest()
        else:
            status.set_text("正在检查 GitHub 发行版…")
            button.set_sensitive(False)
            release.check(finished)

    button.connect("clicked", check)
    window.set_child(box)
    window.present()
    check(button)


if __name__ == "__main__":
    if "--background" in sys.argv:
        background()
    else:
        application = Gtk.Application(application_id="dev.aih.launch.about")
        application.connect("activate", present)
        sys.exit(application.run())
