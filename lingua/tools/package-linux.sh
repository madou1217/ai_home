#!/usr/bin/env bash
# Debian/Ubuntu desktop package; use apt install ./...deb to resolve runtime deps.
set -euo pipefail
cd -- "$(dirname -- "$0")/.."
binary=$(realpath "$1")
out=$(realpath -m "$2")
version=$(python3 -c 'import json;print(json.load(open("package.json"))["version"])')
[[ "$(dpkg --print-architecture)" == amd64 ]] || { echo 'This package requires an amd64 build host.' >&2; exit 2; }
test -x "$binary"
"$binary" --build-info | grep -F "\"version\": \"$version\"" >/dev/null
stage=$(mktemp -d)
# The DEB root is installed as a filesystem hierarchy, not a private temp dir.
chmod 0755 "$stage"
trap 'rm -rf -- "$stage"' EXIT
mkdir -p "$stage/DEBIAN" "$stage/usr/bin" "$stage/usr/share/applications"
install -m 755 "$binary" "$stage/usr/bin/lingua-desktop"
for n in 16 24 32 48 64 128 256 512; do
  dir="$stage/usr/share/icons/hicolor/${n}x${n}/apps"
  mkdir -p "$dir"
  install -m 644 "desktop/src-tauri/icons/${n}x${n}.png" "$dir/lingua.png"
done
cat > "$stage/DEBIAN/control" <<EOF
Package: lingua-desktop
Version: $version
Architecture: amd64
Maintainer: AI Home
Section: utils
Priority: optional
Depends: libc6 (>= 2.39), libwebkit2gtk-4.1-0, libgtk-3-0 | libgtk-3-0t64, libayatana-appindicator3-1, libglib2.0-0 | libglib2.0-0t64, xdg-utils, tesseract-ocr
Recommends: tesseract-ocr-eng, tesseract-ocr-chi-sim
Description: Lingua desktop translation workspace
 Native translation, selection translation and browser integration.
EOF
cat > "$stage/usr/share/applications/com.aihome.lingua.desktop" <<'EOF'
[Desktop Entry]
Type=Application
Name=Lingua
Comment=Translation workspace
Exec=lingua-desktop
Icon=lingua
Terminal=false
Categories=Utility;
StartupWMClass=Lingua-desktop
EOF
mkdir -p "$(dirname "$out")"
dpkg-deb --root-owner-group --build "$stage" "$out"
dpkg-deb --field "$out" Version Architecture Depends
sha256sum "$out"
