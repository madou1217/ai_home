#!/bin/sh
set -eu
umask 022
# Run on Linux after npm run package -- linux x64 (or arm64).
bundle=$(cd "${1:?Pass the packaged Linux directory}" && pwd)
output=${2:?Pass the output .deb path}
package_root=$(cd "$(dirname "$0")/.." && pwd)
version=${3:-$(node -p "require(process.argv[1]).version" "$package_root/package.json")}
arch=${4:-amd64}
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT
app="$stage/opt/aih-recorder"
mkdir -p "$app" "$stage/DEBIAN" "$stage/usr/bin" "$stage/usr/share/applications" "$stage/usr/share/icons/hicolor/512x512/apps"
cp -R "$bundle/." "$app/"
chmod -R a+rX,go-w "$app"
chmod 4755 "$app/chrome-sandbox"
ln -s /opt/aih-recorder/aih-recorder "$stage/usr/bin/aih-recorder"
cp "$app/aih-recorder.png" "$stage/usr/share/icons/hicolor/512x512/apps/aih-recorder.png"
cat > "$stage/usr/share/applications/aih-recorder.desktop" <<'DESKTOP'
[Desktop Entry]
Type=Application
Name=AIH Recorder
Name[zh_CN]=AIH 录屏
Exec=/opt/aih-recorder/aih-recorder
Icon=aih-recorder
Terminal=false
Categories=AudioVideo;Recorder;
DESKTOP
cat > "$stage/DEBIAN/control" <<CONTROL
Package: aih-recorder
Version: $version
Architecture: $arch
Maintainer: AI Home
Section: video
Priority: optional
Depends: libasound2t64 | libasound2, libatk-bridge2.0-0t64 | libatk-bridge2.0-0, libatk1.0-0t64 | libatk1.0-0, libc6, libcairo2, libcups2t64 | libcups2, libdbus-1-3, libexpat1, libgbm1, libglib2.0-0t64 | libglib2.0-0, libgtk-3-0t64 | libgtk-3-0, libnspr4, libnss3, libpango-1.0-0, libx11-6, libxcb1, libxcomposite1, libxdamage1, libxext6, libxfixes3, libxkbcommon0, libxrandr2, xdg-utils
Description: Record screens and windows locally with AIH Recorder
 Capture a selected screen or window, record optional microphone narration,
 and review saved WebM videos and PNG screenshots.
CONTROL
chmod 755 "$stage" "$stage/DEBIAN"
dpkg-deb -Zxz -z3 --root-owner-group --build "$stage" "$output"
