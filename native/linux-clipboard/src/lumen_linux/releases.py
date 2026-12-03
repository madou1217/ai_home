"""Check official platform-specific desktop packages off the GTK main thread."""

import json
import platform
import re
import threading
import time
from urllib.request import Request, urlopen

from gi.repository import Gio, GLib
from . import __version__


class ReleaseCheck:
    def __init__(self, channel="lumen-linux", package="Lumen", installed=__version__):
        self.channel = channel
        self.package = package
        self.installed = installed
        self.busy = False
        self.checked = 0.0
        self.latest = None

    def check(self, done):
        if self.busy:
            return
        self.busy = True

        def worker():
            try:
                arch = {"x86_64": "x64", "aarch64": "arm64"}[platform.machine()]
                versions = []
                page = 1
                while True:
                    url = f"https://api.github.com/repos/madou1217/ai_home/releases?per_page=100&page={page}"
                    with urlopen(Request(url, headers={"User-Agent": self.package + "/" + self.installed}), timeout=15) as response:
                        rows = json.load(response)
                    for row in rows:
                        match = re.fullmatch(re.escape(self.channel) + r"-v((?:0|[1-9][0-9]*)(?:\.(?:0|[1-9][0-9]*)){2})", row["tag_name"])
                        if not match or row["draft"] or row["prerelease"]:
                            continue
                        version = match[1]
                        pkg = f"{self.package}-{version}-linux-{arch}.deb"
                        if any(a["name"] == pkg and a["size"] > 0 and a["state"] == "uploaded" for a in row["assets"]):
                            versions.append(tuple(map(int, version.split("."))))
                    if len(rows) < 100:
                        break
                    page += 1
                latest = max(versions, default=())
                base = self.installed.split("+", 1)[0]
                stable, prerelease, _ = base.partition("-")
                local = tuple(map(int, stable.split(".")))
                newer = latest > local or (latest == local and bool(prerelease))
                value = ".".join(map(str, latest)) if newer else None
                message = f"可更新至 {value}" if newer else "已是最新可用版本" if latest else "GitHub 暂无适用于此系统的正式安装包"
            except (OSError, ValueError, KeyError, TypeError):
                value, message = None, "无法读取 GitHub 发行信息，请稍后重试"
            GLib.idle_add(self._finish, done, value, message)

        threading.Thread(target=worker, daemon=True).start()

    def _finish(self, done, value, message):
        self.busy = False
        self.latest = value
        self.checked = time.monotonic()
        done(message, value)
        return False

    def open_latest(self):
        if self.latest:
            Gio.AppInfo.launch_default_for_uri("https://github.com/madou1217/ai_home/releases/tag/" + self.channel + "-v" + self.latest, None)


release_check = ReleaseCheck()
