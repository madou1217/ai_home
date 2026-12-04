#!/usr/bin/env bash
# Build the portable Python/GTK client with its freedesktop launcher and icon.
set -euo pipefail
root=$(cd "$(dirname "$0")/.." && pwd)
out=$(realpath -m "${1:?usage: package-deb.sh OUTPUT.deb}")
version=$(PYTHONPATH="$root/src" python3 -c 'from lumen_linux import __version__; print(__version__)')
stage=$(mktemp -d)
trap 'rm -rf -- "$stage"' EXIT
chmod 755 "$stage"
app="$stage/usr/lib/aih-lumen"
mkdir -p "$app/src" "$stage/DEBIAN" "$stage/usr/bin" "$stage/usr/share/applications" "$stage/usr/share/icons/hicolor/128x128/apps"
(cd "$root/src" && tar --exclude='__pycache__' --exclude='._*' -cf - lumen_linux) | tar -C "$app/src" -xf -
install -m755 "$root/aih-lumen" "$app/aih-lumen"
ln -s ../lib/aih-lumen/aih-lumen "$stage/usr/bin/aih-lumen"
id=io.meadeo.AIHome.Lumen
sed 's|^Exec=aih-lumen|Exec=/usr/bin/aih-lumen|' "$root/packaging/$id.desktop" > "$stage/usr/share/applications/$id.desktop"
install -m644 "$root/src/lumen_linux/icons/hicolor/128x128/apps/$id.png" "$stage/usr/share/icons/hicolor/128x128/apps/$id.png"
cat > "$stage/DEBIAN/control" <<EOF
Package: aih-lumen
Version: $version
Architecture: all
Maintainer: AI Home
Depends: python3 (>= 3.10), python3-gi, python3-xlib, gir1.2-gtk-4.0
Recommends: gir1.2-adw-1, scrot, xdg-desktop-portal
Description: Paste Lumen native clipboard library and Orbit rail
EOF
mkdir -p "$(dirname "$out")"
dpkg-deb --root-owner-group --build "$stage" "$out"
