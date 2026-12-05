#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

if [[ "$(uname -s)" != "Darwin" ]]; then
  echo "live Codex closure requires macOS and the native Codex binary" >&2
  exit 2
fi

USER_ID="$(id -u)"
if ! launchctl print "gui/$USER_ID" >/dev/null 2>&1; then
  cat >&2 <<'EOF'
The current shell cannot access the logged-in user's GUI launchd domain.
Codex managed-preferences synchronization fails in this background
service context. Run this gate from the logged-in user's Terminal or an
existing user-context tmux server (on this machine: tmux -L aih-tmux-codex).
A temporary default tmux server created by a remote background process is
not an equivalent user session.
EOF
  exit 2
fi

CODEX_BIN="${AIH_FIXTURE_CODEX_BINARY:-}"
if [[ -z "$CODEX_BIN" || "$CODEX_BIN" != /* || ! -x "$CODEX_BIN" ]]; then
  cat >&2 <<'EOF'
Set AIH_FIXTURE_CODEX_BINARY to the absolute path of the native Codex executable.
Do not point it at the AIH wrapper (for example, ~/.local/bin/codex).

Example:
  AIH_FIXTURE_CODEX_BINARY=/path/to/native/codex scripts/test-native-agent-closure-live.sh
EOF
  exit 2
fi

# `command -v codex` can resolve AIH's shell wrapper rather than the upstream
# Mach-O executable. Reject wrappers here, before building or starting the
# disposable fixture, so a path-selection mistake has an actionable error.
CODEX_FILE_KIND="$(file -b "$CODEX_BIN" 2>/dev/null || true)"
if [[ "$CODEX_FILE_KIND" != *Mach-O* ]]; then
  printf 'AIH_FIXTURE_CODEX_BINARY must be the native Mach-O Codex executable; got: %s\n' "${CODEX_FILE_KIND:-unknown file type}" >&2
  printf 'Resolve the upstream binary under the Codex release runtime, not the AIH shell wrapper.\n' >&2
  exit 2
fi

if ! command -v go >/dev/null 2>&1 || ! command -v python3 >/dev/null 2>&1; then
  echo "go and python3 are required" >&2
  exit 2
fi

CODEX_VERSION="$("$CODEX_BIN" --version 2>&1 | head -1)"
printf '[native-closure-live] Codex: %s\n' "$CODEX_VERSION"

WORK="$(mktemp -d "${TMPDIR:-/tmp}/aih-native-closure-live.XXXXXX")"
KEEP_TMP="${AIH_NATIVE_CLOSURE_KEEP_TMP:-0}"
cleanup() {
  if [[ "$KEEP_TMP" == "1" ]]; then
    printf '[native-closure-live] retained diagnostics: %s\n' "$WORK"
  else
    rm -rf "$WORK"
  fi
}
trap cleanup EXIT

echo "[native-closure-live] build isolated CLI, Server and fixture seeder"
go build -o "$WORK/aih-go" ./cmd/aih
go build -o "$WORK/aih-server" ./cmd/aih-server
go build -o "$WORK/seed" ./scripts/testing/native-agent-closure-live/seed.go
cp scripts/testing/native-agent-closure-live/codex_resume.py "$WORK/codex_resume.py"

echo "[native-closure-live] run native exec/resume against loopback-only fixture"
AIH_FIXTURE_CODEX_BINARY="$CODEX_BIN" python3 "$WORK/codex_resume.py"
