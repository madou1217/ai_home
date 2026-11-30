#!/bin/bash
set -euo pipefail
repo="$(cd "$(dirname "$0")/../../../.." && pwd)"
out="${1:-$repo/.test-artifacts/launcher-acceptance/macos}"
mkdir -p "$out"
work="$(mktemp -d "${TMPDIR:-/tmp}/aih-appkit-acceptance.XXXXXX")"
trap 'rm -rf "$work"' EXIT
python3 - "$repo" "$work" <<'PY'
from pathlib import Path
import sys
repo,work=map(Path,sys.argv[1:])
s=(repo/'native/launcher/LauncherPanelViews.swift').read_text()
marker='final class LauncherTrayPopover: NSObject {'
assert s.count(marker)==1
(work/'LauncherTrayPopover.swift').write_text('import AppKit\n'+s[s.index(marker):])
(work/'main.swift').write_bytes((repo/'scripts/package/launcher-acceptance/macos/main.swift').read_bytes())
PY
xcrun swiftc -O "$work/LauncherTrayPopover.swift" "$work/main.swift" -o "$work/aih-appkit-acceptance"
"$work/aih-appkit-acceptance" "$out" | tee "$out/native-appkit.log"
