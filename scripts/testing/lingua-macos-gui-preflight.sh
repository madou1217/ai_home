#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
SOURCE="$SCRIPT_DIR/lingua-macos-gui-preflight.swift"
OUTPUT="${1:-/tmp/lingua-macos-gui-preflight-$(date +%Y%m%d-%H%M%S).json}"
BUILD_DIR="$(mktemp -d "${TMPDIR:-/tmp}/lingua-macos-gui-preflight.XXXXXX")"
trap 'rm -rf "$BUILD_DIR"' EXIT

mkdir -p "$BUILD_DIR/modules"
swiftc -module-cache-path "$BUILD_DIR/modules" "$SOURCE" -o "$BUILD_DIR/lingua-macos-gui-preflight"
"$BUILD_DIR/lingua-macos-gui-preflight" "$OUTPUT"
