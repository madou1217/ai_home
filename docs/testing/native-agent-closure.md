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
  bypass entries to both NO_PROXY and no_proxy.
- A child process exercises Go's real http.ProxyFromEnvironment: the local HTTP
  endpoint receives exactly one request while a deliberately failing local proxy
  receives zero. This guards the local codex_tui MCP HTTP 502 regression.
- Specified-account Codex CODEX_HOME projection: a missing account-local hooks.json
  links to an existing regular host file; existing account-local definitions and
  unmanaged links are preserved; only a managed dangling link is removed; missing
  and non-regular host targets are not linked.
- Provider Hook installation, managed event coverage, user-hook preservation and
  idempotency.
- Hook event handling, Native Run turn claims, Native Tool attribution, duplicate
  and out-of-order phases, conflict rejection and terminal outcomes.
- Native Tool observations remain separate from Gateway usage accounting; stored
  tool events do not persist tool input or output content.

The package list is intentionally explicit in the script so the regression boundary
is reviewable and repeatable. The account-projection regression is part of the same
gate so the missing hooks.json defect cannot silently return.

## Optional real Codex CLI gate

The deterministic native CLI lifecycle probe is available separately:

```bash
AIH_FIXTURE_CODEX_BINARY=/absolute/path/to/native/codex scripts/test-native-agent-closure-live.sh
```

It is macOS-only and must be launched from a shell that can access the logged-in
user's GUI launchd domain. The script checks launchctl print gui/UID before
building. A logged-in Terminal works; on this machine, the existing user-context
server tmux -L aih-tmux-codex also works. A temporary default tmux server created
by a remote background process is not an equivalent user session. `AIH_FIXTURE_CODEX_BINARY`
must point to the upstream native Mach-O executable inside the installed Codex
release runtime; `command -v codex` may resolve AIH's shell wrapper and is rejected
by the preflight. It builds
task-local Go CLI/Server binaries, creates a disposable HOME and AIH data root,
seeds a synthetic API-key account, and sends requests only to a loopback mock
Responses endpoint. It never uses OAuth, a production account, a paid upstream,
or the user's real Codex configuration.

The fixture sets HOME and AIH_HOST_HOME to the same temporary home and places
CODEX_HOME under that home. Do not rewrite only the Codex child's HOME while
leaving the other paths unchanged. The fixture-only native trust option applies
only to generated local hook commands in the disposable test; the third launch
omits it and asserts that no untrusted Hook claim is fabricated. Set
AIH_NATIVE_CLOSURE_KEEP_TMP=1 to retain build/server diagnostics on failure.

This gate verifies native exec and exec resume; it does not replace the separate
interactive Codex TUI MCP handshake test.

## Acceptance boundary

The unit gate validates the HTTP proxy behavior and the Go Hook / Native Run / Tool
Event layers. It does not automate interactive terminal rendering or the Codex TUI's
codex_tui MCP client/server startup.

The real Codex TUI MCP handshake and the Codex 44 Native Run / Hook / Tool Event
execution path were separately verified on 2026-12-04.

A separate isolated lifecycle probe also used the actual installed Codex 0.173.0
binary, the real Go CLI/Server/Hook sender, a synthetic API-key account and a
deterministic loopback Responses SSE endpoint. Native exec and exec resume both
exited zero, produced distinct Run IDs for the same session, claimed one exact Turn
each, and attributed 25 tokens to each Run (50 for the ordinary session). The
Gateway ledger stayed empty and the upstream auth/header contract was unchanged.
A third launch without the fixture-only trust option returned a response but
produced no Hook claim, proving that the product does not fabricate attribution or
grant native trust. The probe also verified preservation of existing account-local
hooks, linking a missing file, removal of only the managed dangling link, and no
migration of account-local hooks into an absent host config. Evidence is retained
under .test-artifacts/attachment-runtime/codex-resume/; this is synthetic-upstream
lifecycle acceptance, not live OAuth/WebSocket account acceptance.

The managed-preferences synchronization error was reproduced from a remote
background-service context and is now rejected by the live gate's GUI launchd
preflight before any build or CLI launch. Running the same fixture from the existing
user-context tmux server passed. The fixture also asserts HOME equals AIH_HOST_HOME
and CODEX_HOME is rooted inside that isolated HOME, preventing the earlier
diagnostic-fixture mismatch. On 2026-12-05, Codex 0.173.0 completed the live gate
with exit code 0 and CODEX_PROJECTION_AND_RESUME_OK. No production Codex
configuration or account was changed.
