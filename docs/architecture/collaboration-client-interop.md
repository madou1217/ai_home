# Collaboration client interoperability — real model acceptance

This acceptance uses the Mac mini, actual vendor clients and the existing AIH
gateway. The selected inference account is Claude #24 and the requested model
is deepseek-v4.1-flash. No alternate model or auto route is accepted. The
account is a verification parameter, not a production default. The isolated
client settings do not change the account catalog, host MCP configuration,
or global tool approval policies.

## Client configuration

The collab config command emits a fragment only. It never installs or changes
credentials or grants tool approval.

- Claude Code: mcpServers stdio JSON.
- CodeBuddy / CodeBuddy CN: mcpServers stdio JSON, with defer_loading=false
  on the collaboration server alone. This prevents required collaboration
  tools from being hidden behind a generic deferred execution tool. Do not
  grant a broad deferred executor approval.
- OpenCode: local MCP command array in JSON.
- Gemini: mcpServers JSON. For the validation, the operator limited the
  private server to collab_reply_ack and explicitly trusted only that tool.
- Grok: mcp_servers TOML, as with Codex.
- Cline: cline_mcp_settings.json shape. An enabled server does not constitute
  permission to execute its tools.
- Kimi: mcp.json with stdio transport. The operator may restrict enabledTools.
- DSH / DSH TUI: the existing Cordis overlay format; this host-scoped
  configuration is not a native session binding. Prefer dsh-extension for
  explicit session-scoped MCP and optional native delivery.

Model and account routing are separate from these configuration fragments.
For clients using custom models, the verified protocol choices include
Anthropic Messages (OpenCode, Kimi, Grok) and Gemini streamGenerateContent
(Gemini CLI). OpenAI Chat Completions was exercised with CodeBuddy and Cline.
Do not infer wire-protocol compatibility from model-list availability.

## Observed results

| Entry | Model and collaboration evidence | Remaining boundary |
| --- | --- | --- |
| Pi | Native wake, exact reply and ACK, complete | wider live-session acceptance |
| DSH | SDK native wake, exact reply and ACK, turn/end; independent session tools 7/0 | frontend and descendant guard regression |
| Claude | Complete explicit invocation, exact reply and ACK | arbitrary live session push not validated |
| Codex | Complete explicit invocation, exact reply and ACK | arbitrary live session push not validated |
| OpenCode | Anthropic route: exact reply and ACK, exit 0 | Chat Completions follow-up returned HTTP 400 |
| Gemini | Two real streamGenerateContent requests returned 200; exact reply and ACK, exit 0 | native push not validated |
| Grok | Exact reply and ACK, end_turn, exit 0 | native push not validated |
| Kimi | 2.8.1; doctor passed; generated MCP fragment + actual reply and ACK, exit 0 | native push not validated |
| CodeBuddy | Exact reply and ACK; one successful complete turn | later scoped-config run returned HTTP 400 after ACK |
| CodeBuddy CN | Exact reply and ACK | follow-up HTTP 400 despite process exit 0 |
| Cline | Actual TTY approval for the exact tool; exact reply and ACK | follow-up HTTP 503, process exit 1 |
| Qoder | Official npm 1.1.101 binary version/help verified | BYOK model configuration and inference not verified |
| DSH TUI | Official bundle 0.20.2 installed privately; CLI help verified | live TUI validation not executed |
| AGY, Kiro, Qoder CN, WorkBuddy, WorkBuddy CN, ZCode | No executable verified in this environment | install and real model/agent acceptance |

The CodeBuddy init event reports seven connected MCP tools even when the
model sees only deferred tools. Direct loading is not an approval grant.
The generated per-server option was exercised on both CodeBuddy entries:
both wrote the exact reply and ACK; the later provider error is a separate
failure. Do not treat process exit 0 as proof of successful inference;
inspect the actual terminal event and durable message ledger.

The Cline first request was successful, the real isolated TTY requested
approval, and the test operator granted only the exact collaboration reply
tool. The ledger committed both reply and ACK; subsequent requests failed
with service unavailable. A committed receipt remains valid even if the
provider's next inference fails. It does not prove task completion.

Raw transient validation output stays in the ignored task evidence directory
.test-artifacts/collaboration-deepseek24. No new unit-test fixtures or
credentials are committed. Native push, remote transports and all 19
entries are not claimed to be complete.

Independent Claude review timed out at 25 seconds. Self-review, scoped
real client runs, go build, go vet and git diff --check were used as the
documented fallback for this non-destructive scoped delivery.

## 2026-11-29 follow-up: native client tool histories

The following actual client runs supersede the earlier installation-only
observations. All inference used Claude account #24 / deepseek-v4.1-flash.
The shared gateway was not replaced during these runs.

- AGY 1.5.20 (official macOS ARM64 binary, downloaded via AIH AWS proxy,
  SHA-512 and codesign verified): initial request and exact MCP reply/ACK
  succeeded, then the native result-only model-role functionResponse
  failed decoding. The Gemini adapter now normalizes only pure result
  envelopes to Canonical user role, preserving tool-call ID validation.
  Recompiled decoder accepted the actual request; a private relay applied
  the equivalent wire normalization before the existing gateway. Two
  successful complete native runs, HTTP 200 throughout, SUCCESS, exit 0.
- ZCode desktop 4.0.0, embedded CLI 0.18.0: private official provider
  registry, Anthropic Messages, generated nested mcp.servers fragment.
  Two successful runs, exact reply/ACK, two HTTP 200 requests per run,
  native final response and idle projection, exit 0.
- WorkBuddy and WorkBuddy CN, embedded runtime 2.176.0: explicit relay
  startup resolves each actual desktop bundle; bare desktop launch is
  unchanged. Generated MCP fragment uses the shared CodeBuddy family
  format. Both native runs passed two inference requests, exact reply/ACK,
  success terminal and exit 0 using the compiled decoder and private
  equivalent metadata normalization with explicit reasoning_effort=none.
  Only known, bounded, role-checked client metadata is accepted; it never
  changes trusted identity, account or routing. The reasoning alias is
  preserved as reasoning content and conflicting aliases are rejected.
  Reasoning-enabled Claude signature replay remains unverified.
- Qoder and Qoder CN 1.1.101 and Kiro 3.7.1 were installed through Toolkit;
  Qoder config output is a stdio fragment, not proof of authenticated BYOK
  inference. Local Qoder account #2 is disabled; no Qoder CN or Kiro account.
  DSH TUI 0.20.2 installed privately but native TUI run remains unverified.

Evidence directory (ignored): .test-artifacts/collab-remaining.
Successful run identifiers: agy-retry-2ad76725, agy-retry-c4534f04,
zcode-retry-45d8ad25, zcode-retry-41ebedc4, workbuddy-retry-143ebb90,
workbuddycn-retry-65196ee9. CodeBuddy and Cline stability, reasoning-on
history replay, production gateway deployment, and four remaining native
client inference runs are not claimed complete.
