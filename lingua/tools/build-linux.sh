#!/usr/bin/env bash
set -euo pipefail
cd -- "$(dirname -- "$0")/.."
missing=0
for tool in cargo rustc node pkg-config gcc; do
  if ! command -v "$tool" >/dev/null 2>&1; then
    printf 'Missing executable: %s\n' "$tool" >&2
    missing=1
  fi
done
if command -v pkg-config >/dev/null 2>&1; then
  for library in gtk+-3.0 webkit2gtk-4.1 libsoup-3.0 librsvg-2.0 ayatana-appindicator3-0.1; do
    if ! pkg-config --exists "$library"; then
      printf 'Missing development package: %s\n' "$library" >&2
      missing=1
    fi
  done
fi
if [[ $missing == 1 ]]; then
  printf 'Install the required build dependencies in an approved Linux development environment; this script never uses sudo.\n' >&2
  exit 2
fi
# A compile-only sysroot is not a desktop runtime. Report this explicitly.
if ! find /usr/lib /usr/lib64 -path '*/webkit2gtk-4.1/WebKitNetworkProcess' -type f -executable -print -quit 2>/dev/null | grep -q .; then
  printf 'Runtime warning: WebKitGTK 4.1 helper is missing; install libwebkit2gtk-4.1-0 before GUI acceptance.\n' >&2
fi
node build.mjs
cargo build --locked --manifest-path desktop/src-tauri/Cargo.toml "$@"
