#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

RACE=0
# External Codex selection must not leak into tests that verify installation state.
unset AIH_CODEX_BINARY || true

for arg in "$@"; do
  case "$arg" in
    --race) RACE=1 ;;
    -h|--help)
      cat <<'EOF'
Usage: scripts/test-native-agent-closure.sh [--race]

Runs the focused Go regression suite for Codex proxy handling, provider Hooks,
Native Run claims and Native Tool attribution.

  --race  Run concurrency-sensitive packages again with the Go race detector.

No installed Codex CLI, production account, upstream API key or paid inference
is required.
EOF
      exit 0
      ;;
    *)
      echo "unknown option: $arg" >&2
      exit 2
      ;;
  esac
done

packages=(
  ./core/providers
  ./core/usageledger
  ./internal/runtime/providercli
  ./internal/runtime/accountprojection
  ./internal/runtime/managementops
  ./internal/runtime/nativeagentrun
  ./internal/runtime/toolkit/apps
  ./internal/transport/http/webuisessionhookapi
  ./internal/transport/http/webuiproviderhooksapi
  ./internal/transport/http/usagestatsapi
  ./internal/transport/http/codexappserverapi
)

echo "[native-closure] focused Go regressions"
go test -count=1 "${packages[@]}"

if [[ "$RACE" == "1" ]]; then
  echo "[native-closure] race regressions"
  go test -race -count=1 \
    ./internal/runtime/providercli \
    ./internal/runtime/managementops \
    ./internal/transport/http/webuisessionhookapi
fi

echo "[native-closure] PASS"
