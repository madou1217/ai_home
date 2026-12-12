#!/bin/bash
set -euo pipefail
ROOT=$(cd "$(dirname "$0")/.." && pwd)
case "$(uname -m)" in
  arm64) TARGET="arm64-apple-macosx13.0"; KEY="darwin-arm64" ;;
  x86_64) TARGET="x86_64-apple-macosx13.0"; KEY="darwin-x64" ;;
  *) echo "unsupported arch" >&2; exit 1 ;;
esac
STAGE=$(mktemp -d)
APP="$STAGE/AI Home.app"
mkdir -p "$APP/Contents/MacOS" "$APP/Contents/Resources"
cp "$ROOT/native/desktop/icons/AIHome.icns" "$APP/Contents/Resources/AIHome.icns"
swiftc -O -target "$TARGET" -o "$APP/Contents/MacOS/ai-home" \
  "$ROOT/native/clipboard/DesktopRelease.swift" \
  "$ROOT/native/desktop/ShortcutRegistry.swift" \
  "$ROOT/native/desktop/SharedWebKit.swift" \
  "$ROOT/native/clipboard/LumenScreenshot.swift" \
  "$ROOT/native/clipboard/LumenInstance.swift" \
  "$ROOT/native/clipboard/LumenModels.swift" \
  "$ROOT/native/clipboard/LumenContentIdentity.swift" \
  "$ROOT/native/clipboard/LumenLocalConfig.swift" \
  "$ROOT/native/clipboard/LumenClipboardAPI.swift" \
  "$ROOT/native/clipboard/LumenClipboardOperations.swift" \
  "$ROOT/native/clipboard/LumenTheme.swift" \
  "$ROOT/native/clipboard/LumenPreviewRegistry.swift" \
  "$ROOT/native/clipboard/LumenPreviewRenderers.swift" \
  "$ROOT/native/clipboard/LumenPreviewZipRenderer.swift" \
  "$ROOT/native/clipboard/LumenPreviewURLRenderer.swift" \
  "$ROOT/native/clipboard/LumenPreviewFolderRenderer.swift" \
  "$ROOT/native/clipboard/v15/V15Tokens.swift" \
  "$ROOT/native/clipboard/v15/V15Glyphs.swift" \
  "$ROOT/native/clipboard/v15/V15Materials.swift" \
  "$ROOT/native/clipboard/v15/V15OpticalDots.swift" \
  "$ROOT/native/clipboard/v15/V15OrbitParticles.swift" \
  "$ROOT/native/clipboard/v15/V15OrbitRail.swift" \
  "$ROOT/native/clipboard/v15/V15OrbitController.swift" \
  "$ROOT/native/clipboard/v15/V15LibraryTokens.swift" \
  "$ROOT/native/clipboard/v15/V15LibrarySidebar.swift" \
  "$ROOT/native/clipboard/v15/V15LibraryHistory.swift" \
  "$ROOT/native/clipboard/v15/V15LibraryInspector.swift" \
  "$ROOT/native/clipboard/v15/V15LibraryTransportPanel.swift" \
  "$ROOT/native/clipboard/v15/V15LibrarySettings.swift" \
  "$ROOT/native/clipboard/v15/V15LibraryWindow.swift" \
  "$ROOT/native/clipboard/v15/V15QuickLookWindow.swift" \
  "$ROOT/native/aihome-app/main.swift" \
  -framework AppKit -framework ApplicationServices -framework CoreGraphics \
  -framework QuartzCore -framework PDFKit -framework AVFoundation -framework AVKit \
  -framework WebKit -lsqlite3
cp "$ROOT/native/aihome-app/Info.plist" "$APP/Contents/Info.plist"
codesign --force --sign - --identifier com.meadeo.aihome \
  -r '=designated => identifier "com.meadeo.aihome"' "$APP"
codesign --verify --strict "$APP"
OUT="${1:-$ROOT/bin/native/$KEY/AI Home.app}"
if [[ "$(basename "$OUT")" != "AI Home.app" || -L "$OUT" ]]; then
  echo "Expected an AI Home.app bundle destination" >&2
  exit 1
fi
if [[ -e "$OUT" ]] && [[ "$(plutil -extract CFBundleIdentifier raw -o - "$OUT/Contents/Info.plist" 2>/dev/null)" != "com.meadeo.aihome" ]]; then
  echo "Destination belongs to another application" >&2
  exit 1
fi
mkdir -p "$(dirname "$OUT")"
rm -rf "$OUT"
mv "$APP" "$OUT"
rmdir "$STAGE" 2>/dev/null || true
echo "$OUT"
