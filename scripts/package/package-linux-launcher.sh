#!/usr/bin/env bash
# Bundle the GTK helper with its matching Go catalog and singleton supervisor.
set -euo pipefail
if [ "$#" -ne 4 ]; then echo "usage: $0 AIH_GO AIH_LAUNCH_UI RELEASE_VERSION OUTPUT.deb" >&2; exit 2; fi
cli=$(realpath "$1"); helper=$(realpath "$2"); version=$3; out=$(realpath -m "$4")
case "$version" in ''|*[!a-zA-Z0-9.+-]*) echo "Invalid release version" >&2; exit 2;; esac
repo=$(cd "$(dirname "$0")/../.." && pwd)
arch=$(dpkg --print-architecture)
case "$arch" in amd64) target=x64;; arm64) target=arm64;; *) echo "Unsupported architecture: $arch" >&2; exit 2;; esac
stage=$(mktemp -d); trap 'rm -rf -- "$stage"' EXIT; chmod 755 "$stage"
app="$stage/usr/lib/aih-launcher"; rel="bin/native/linux-$target/aih-launch-ui"
id=dev.aih.launch.ui
mkdir -p "$stage/DEBIAN" "$stage/usr/bin" "$stage/usr/share/applications" "$stage/usr/share/icons/hicolor/128x128/apps" "$app/$(dirname "$rel")"
install -m755 "$cli" "$app/aih-go"
mkdir -p "$app/lumen_linux"
install -m644 "$repo/native/linux-clipboard/src/lumen_linux/"{__init__,releases}.py "$app/lumen_linux/"
install -m644 "$repo/scripts/package/launcher/launcher-about.py" "$app/"
install -m755 "$helper" "$app/$rel"
icon="$repo/assets/launcher/porcelain/app-icon.png"
install -m644 "$icon" "$stage/usr/share/icons/hicolor/128x128/apps/$id.png"
printf '{"name":"ai-home","version":"%s"}\n' "$version" > "$app/package.json"
digest=$(sha256sum "$helper" | cut -d' ' -f1)
printf '{"version":"%s","go_core":{"launcher":{"binary":"%s","sha256":"%s"}}}\n' "$version" "$rel" "$digest" > "$app/BUILD_INFO.json"
cat > "$app/aih-launch" <<'WRAPPER'
#!/usr/bin/env bash
set -eu
root=$(dirname "$(readlink -f "$0")")
export AIH_PACKAGE_ROOT="$root" AIH_LAUNCH_STANDALONE=1
if [ "${1:-}" = --about ]; then exec /usr/bin/python3 "$root/launcher-about.py"; fi
if [ "${1:-}" = --version ]; then python3 -c 'import json, sys; print("AIH Launch", json.load(open(sys.argv[1]))["version"])' "$root/package.json"; exit; fi
/usr/bin/python3 "$root/launcher-about.py" --background </dev/null >/dev/null 2>&1 &
sock="${AIH_LAUNCH_SOCKET:-}"
if [ -z "$sock" ]; then
  if [ -n "${XDG_RUNTIME_DIR:-}" ] && [ -O "$XDG_RUNTIME_DIR" ]; then sock="$XDG_RUNTIME_DIR/aih-launch.sock"
  else sock="${AIH_HOME_DIR:-$HOME/.ai_home}/run/launcher/linux/aih-launch.sock"; fi
fi
"$root/aih-go" launch ui --daemon --socket "$sock"
for i in $(seq 1 80); do
  if "$root"/bin/native/linux-*/aih-launch-ui --show-socket "$sock"; then exit 0; fi
  sleep .1
done
echo "AIH Launch failed to present its window." >&2
exit 1
WRAPPER
chmod 755 "$app/aih-launch"
ln -s ../lib/aih-launcher/aih-launch "$stage/usr/bin/aih-launch"
cat > "$stage/usr/share/applications/$id.desktop" <<EOF
[Desktop Entry]
Type=Application
Name=AIH Launch
Comment=Search and open installed applications
Exec=aih-launch
Icon=$id
Terminal=false
Categories=Utility;
StartupNotify=true
X-AIH-Version=$version
EOF
cat > "$stage/DEBIAN/control" <<EOF
Package: aih-launcher
Version: ${version/-/\~}
Architecture: $arch
Maintainer: AI Home
Depends: python3, python3-gi, gir1.2-gtk-4.0, libnotify-bin, libgtk-4-1, libwebkitgtk-6.0-4, libjson-glib-1.0-0, libx11-6
Description: AIH native application launcher, keyboard shortcut and desktop catalog
EOF
mkdir -p "$(dirname "$out")"
dpkg-deb --root-owner-group -Zzstd --build "$stage" "$out"
