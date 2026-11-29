# Collaboration inference stability — 2026-11-29

Acceptance model: deepseek-v4.1-flash, Claude relay account #24. No alternate
model was used. Client configuration and the gateway source fix are distinct.

## Actual client regressions

All results below refer to actual installed clients and actual inference.
The exact reply and durable ACK do not by themselves prove a successful turn.
CodeBuddy can exit 0 with an error_during_execution terminal record.

| Entry | New real acceptance evidence | Disposition |
| --- | --- | --- |
| CodeBuddy | Two runs, both exact reply and ACK; one success, one error_during_execution (HTTP 400) | unstable |
| CodeBuddy CN | Two runs, both exact reply, ACK, successful terminal record, exit 0 | current regression passed; older 400 not fully diagnosed |
| Cline | Two runs with actual single-tool TTY approval; first both HTTP requests 200, exit 0; second reply+ACK followed by four HTTP 503 responses, exit 1 | unstable |
| Cline Anthropic | Auth command rejected custom base URL for Anthropic | unsupported on installed CLI |
| Qoder | Actual 1.1.101 --list-models under an isolated config: Not logged in | official account/BYOK setup required |
| AGY | Official macOS ARM64 1.5.19 manifest retrieved; storage.googleapis.com payload download timed out | no binary/inference verification |
| DSH TUI | Previously installed 0.20.2 bundle; actual native launch validation was blocked by an execution safety check | not verified |
| Kiro, Qoder CN, WorkBuddy, WorkBuddy CN, ZCode | No verified native executable and exact model route on the available device | not verified |

CodeBuddy runs used the original AIH pinned relay, per-server direct MCP
exposure, an explicit minimal effort and validation-only system prompt.
The failed CodeBuddy sample contained a visible thinking block; successful
samples inspected did not. This association is not conclusive proof of the
exact rejected request field. The existing Messages encoder deliberately
rejects unsigned reasoning summaries rather than pretending they are signed
native thinking. No fabricated signatures or blanket permission changes.

## Gateway source changes

Chat Completions tool-only assistant history may legitimately use empty text
or an empty array for content. Empty reasoning/refusal strings also denote
absence, not new content. Normalize those exact placeholders at the wire
boundary, preserving nonempty data, strict tool call validation and the
Canonical message invariant. Return the typed decoder-generated field path
in error.param without echoing values or arbitrary request fields.

For a typed ErrRequestNotRepresentable, streaming execution now uses the
same 400 unsupported_parameter classification as nonstreaming execution
before SSE commit. A failure after commit is represented in the SSE terminal
error as nonretryable. Other transient errors retain their existing behavior.
This fixes an observable error classification inconsistency; it is not a
claim that every upstream 503 has this cause.

## Actual isolated HTTP verification

A newly built aih-server ran with a fresh private home, temporary loopback
port and disposable client/management keys. There was deliberately no
inference account in this isolated server. Actual HTTP requests established:

- Tool-only assistant history with empty text/reasoning/refusal reached model
  routing and returned 404 model_not_found, rather than decode rejection.
- A completely empty assistant was rejected with 400 and
  error.param=messages[0].content.
- A user message containing an invalid reasoning field was rejected with 400
  and error.param=messages[0].

Build, vet and diff check passed. The shared running gateway was not restarted
or overwritten. The final patched gateway has not yet been exercised with
the real pinned inference account; in particular the typed streaming 400
branch and full reasoning-bearing continuation still need live-model
acceptance. No generated unit-test files, model credentials, or raw request
bodies are committed. One direct gateway diagnostic was blocked by the tool
safety layer and not retried through another mechanism.

## 2026-11-29 follow-up: explicit non-thinking compatibility

The actual CodeBuddy-family clients and Cline can use an explicit
non-thinking request to avoid unsigned reasoning replay across the
Chat Completions to Claude Messages boundary. This is an opt-in mode,
not a global reasoning downgrade or a signature fabrication.

For CodeBuddy/CodeBuddy CN/WorkBuddy/WorkBuddy CN gateway relay launches,
set AIH_CHAT_REASONING=none for that invocation. The launcher adds the
X-Aih-Chat-Reasoning: none header to the existing managed gateway headers.
The Go Chat Completions handler binds the explicit Canonical none intent.
A contradictory body setting, invalid or duplicate header, or existing
reasoning history is rejected; existing history is not discarded.
The option does not modify models.json or native-direct launches.
Use matching updated CLI and Server builds. For Cline use its native
--thinking none option instead.

Actual Claude #24 / deepseek-v4.1-flash acceptance:

- CodeBuddy and CodeBuddy CN: two runs each, native success terminal,
  exact reply/ACK, both model requests 200, process exit 0. A private
  validation relay explicitly supplied reasoning_effort=none.
- Cline: three runs using the same explicit request intent, plus two
  further runs with native --thinking none and no request rewrite.
  All five had exact reply/ACK, both requests 200 and exit 0; the initial
  three run_result events had finishReason=completed.
- DSH TUI 0.20.2 on DSH 0.2.2-rc.5: actual interactive terminal, explicit
  AIH route, generated MCP overlay, read-only permission preset. First
  run returned exact reply/ACK but was terminated before a verified
  terminal event. Second run dsh-tui-real-3ef14cc6 returned exact
  reply/ACK, native TUI state=done, final OK, normal exit 0. This verifies
  the actual TUI explicit prompt path, not arbitrary native push adoption.
- Fresh private aih-server build: five HTTP boundary checks passed.
  Absent header and none reached model routing (no account: 404);
  conflicting effort, unsupported header and existing reasoning returned
  400 conflicting_reasoning_option.
- A second private aih-server with a disposable relay account and a
  scoped upstream forwarding route to the existing #24 gateway returned
  actual HTTP 200 with a real completion. The emitted Claude request
  explicitly contained thinking.type=disabled. This validates the
  compiled gateway option with actual inference, without replacing
  the shared server or copying upstream account credentials.
- The final combined native-launch/new-server regression was blocked
  by the execution environment's safety check and was not retried by
  another mechanism. Full thinking-on signature continuity is still
  not implemented by this compatibility mode.

Qoder and Qoder CN 1.1.101 both report Not logged in; the local Qoder
account is disabled and no official PAT is configured. Custom model
configuration is not an authentication substitute. Kiro 3.7.1 is
installed; no Kiro API key is configured and no supported custom
inference endpoint for the required pinned account has been established.
Do not count a different vendor-managed DeepSeek model as the specified
account acceptance.

Build, vet, actual client runs, actual isolated HTTP and real model
verification, and self-review are the scoped delivery evidence. No
independent review verdict was obtained. Shared running gateway and main
working directory were not modified. Evidence remains in the ignored
.test-artifacts/collab-remaining directory.
