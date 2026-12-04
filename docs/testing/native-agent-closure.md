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
- Specified-account Codex `CODEX_HOME` projection: a missing account-local
  `hooks.json` links to an existing regular host file; existing account-local
  definitions and unmanaged links are preserved; only a managed dangling link is
  removed; missing and non-regular host targets are not linked.
- Provider Hook installation, managed event coverage, user-hook preservation and
  idempotency.
- Hook event handling, Native Run turn claims, Native Tool attribution, duplicate
  and out-of-order phases, conflict rejection and terminal outcomes.
- Native Tool observations remain separate from Gateway usage accounting; stored
  tool events do not persist tool input or output content.

The package list is intentionally explicit in the script so the regression boundary
is reviewable and repeatable. The account-projection regression is part of the same
gate so the missing-`hooks.json` defect cannot silently return.

## Acceptance boundary

This gate validates the HTTP proxy behavior and the Go Hook / Native Run / Tool Event
layers. It does not automate interactive terminal rendering or the Codex TUI's
`codex_tui` MCP client/server startup.

The real Codex TUI MCP handshake and the Codex 44 Native Run / Hook / Tool Event
execution path were separately verified on 2026-12-04.

A separate isolated lifecycle probe also used the actual installed Codex 0.173.0
binary, the real Go CLI/Server/Hook sender, a synthetic API-key account and a
deterministic loopback Responses SSE endpoint. Native `exec` and `exec resume`
both exited zero, produced distinct Run IDs for the same session, claimed one exact
Turn each, and attributed 25 tokens to each Run (50 for the ordinary session).
The Gateway ledger stayed empty and the upstream auth/header contract was unchanged.
A third launch without the fixture-only trust option returned a response but
produced no Hook claim, proving that the product does not fabricate attribution or
grant native trust. The probe also verified preservation of existing account-local
hooks, linking a missing file, removal of only the managed dangling link, and no
migration of account-local hooks into an absent host config. Evidence is retained
under `.test-artifacts/attachment-runtime/codex-resume/`; this is synthetic-upstream
lifecycle acceptance, not live OAuth/WebSocket account acceptance.

The earlier managed-preferences synchronization error was observed when Codex was
started from a remote background-service context. The logged-in user-context run
was required for the native fixture. A subsequent diagnostic fixture also changed
the CLI child's `HOME` without changing `AIH_HOST_HOME` and `CODEX_HOME`, creating
an internally inconsistent test environment; that failed run is not counted as a
product regression or a passing test. Keep the isolated home variables consistent.
No production Codex configuration or account was changed.
