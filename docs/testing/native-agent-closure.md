# Native Agent Closure Regression

## Run

Focused regression suite:

```bash
scripts/test-native-agent-closure.sh
```

Include the race detector for concurrency-sensitive paths:

```bash
scripts/test-native-agent-closure.sh --race
```

The gate requires only the Go toolchain. It does not require an installed Codex CLI,
a production account, an upstream API key, or paid inference.

## Coverage

- Codex process environment preserves existing proxy settings and adds loopback
  bypass entries to both `NO_PROXY` and `no_proxy`.
- A child process exercises Go's real `http.ProxyFromEnvironment`: the local HTTP
  endpoint receives exactly one request while a deliberately failing local proxy
  receives zero. This guards the local `codex_tui` MCP HTTP 502 regression.
- Provider Hook installation, managed event coverage, user-hook preservation and
  idempotency.
- Hook event handling, Native Run turn claims, Native Tool attribution, duplicate
  and out-of-order phases, conflict rejection and terminal outcomes.
- Native Tool observations remain separate from Gateway usage accounting; stored
  tool events do not persist tool input or output content.

The package list is intentionally explicit in the script so the regression boundary
is reviewable and repeatable.

## Acceptance boundary

This gate validates the HTTP proxy behavior and the Go Hook / Native Run / Tool Event
layers. It does not automate interactive terminal rendering or the Codex TUI's
`codex_tui` MCP client/server startup.

The real Codex TUI MCP handshake and the Codex 44 Native Run / Hook / Tool Event
execution path were separately verified on 2026-12-04. An isolated non-interactive
Codex fixture was explored but is not counted as a passing test: with the current
installed CLI it stops at `thread/start` with a managed-preferences synchronization
error before sending a request to the local mock upstream. No production Codex
configuration or account was changed during that attempt.
