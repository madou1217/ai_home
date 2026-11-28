# Native Pi collaboration — second protocol slice

The local mailbox is the only message ledger. Pi's own SessionManager remains
the source of truth for its native session and branch. The adapter is explicit
and session-scoped: no changes to the shared account projection, global MCP
configuration, or default provider launch path are required by the feature.

## Usage

Create a private room and enroll each participant as in
[the local mailbox documentation](collaboration-local-mailbox.md). Generate
one extension per Pi enrollment, outside the global extensions directory:

```sh
aih collab pi-extension "$pi_member" > /absolute/private/path/pi-collaboration.ts
pi --extension /absolute/private/path/pi-collaboration.ts
# Or use the existing AIH account/model route:
aih harness pi --provider codex --account <id> -- --extension /absolute/private/path/pi-collaboration.ts
```

The extension requires a persistent TUI or RPC session (not --no-session,
print, or JSON mode) and a compatible Pi version. Its native MCP server is
registered under the reserved name aih_collab_live; do not configure an
overriding server with that name. Remove/disable any old unbound collab
configuration for this enrollment once it binds. Pi's built-in MCP support
must be enabled to send, reply and ACK through its model tools.

Default behavior is a status/notification and an explicit /collab-read
[message-id] command. The command appends an untrusted custom message to the
active branch without starting inference. The user may also choose exactly
one of these Pi native flags (pass them after -- when using aih harness):

- --aih-collab-auto-context: append pending messages only while idle, without
  inference, max eight new messages and 64 KiB of message bodies per extension
  lifetime.
- --aih-collab-auto-turn: experimental, explicit opt-in. Start a new native
  custom-message turn only while idle, after a reply or reply+ACK tool is active,
  max four attempted turns and 64 KiB of message bodies per extension lifetime.
  Wait for Pi's agent_settled event before another automatic turn; pause after
  a failed/aborted or ambiguous launch. Neither mode automatically ACKs.

Auto-turn is not safe for untrusted rooms or unrestricted tools. It leaves all
native permissions in force and must only be enabled by an operator who
intends incoming messages to initiate model work. It does not grant approval,
spoof a user message, or override a tool policy. For collaboration validation,
restrict the actual Pi tool set to the reply/ACK tools. A successful reply
does not imply successful ACK or task completion.

## Identity and delivery

The adapter obtains nativeSessionId from Pi's live SessionManager, not from a
model, membership display label, or path guess. A v2 SQLite binding permanently
associates one enrollment with one native Pi session ID in the room. A different
native session, fork or new session requires a new enrollment. A duplicate ID
under another member in the same room is rejected. A private OS file lock
prevents two active bridges for one member. The native MCP connection carries
the bridge's current generation; authentication and every tool operation are
fenced in the same immediate SQLite transaction.

The bridge is a local child process, not a daemon or network listener. Its
stdin pipe is the lifecycle signal. It watches the room directory for atomic post-commit inbox notification
markers, streams changed snapshots to the extension, and renews an
eight-second lease every two seconds. A five-second reconciliation timer
recovers missing or unsupported filesystem notifications. Normal
shutdown clears the generation; a crash releases the OS lock and leaves a
bounded lease expiry window. Reconnect replaces the generation. Existing
unbound MCP processes and stale generations cannot issue tool calls once their
binding or generation is invalid. Discovery reports a renewable local
nativeConnected lease, not model readiness or proof of remote attestation.

This is local event-driven delivery with periodic recovery, not distributed
server push. The extension uses Pi's native session_start/session_shutdown
lifecycle and sendMessage API, never tmux keystrokes or transcript scraping.
Custom entries carry the ledger message ID; active-branch deduplication prevents
re-append on normal resume. An abandoned branch may legitimately receive a
message again. The ledger ACK remains explicit and independent of entry
insertion. The oldest 20 unacknowledged messages form each inbox snapshot.

The migration from schema v1 to v2 is transactional, preserving prior messages
and member identities. Old binaries reject schema v2 when reopening a room;
upgrade its clients together. The v1 unbound MCP path remains available for
unbound members using the new binary. The local filesystem trust boundary
remains the same OS account; this is not multi-user sandboxing. Windows remains
unsupported for mailbox enrollment pending verified ACL handling.

## Real acceptance on macOS ARM64

Pi 1.4.0 and Codex CLI 0.172.0 were used on the Mac mini. DSH 0.2.2-rc.5 was
used for the previous protocol regression. Actual installed clients and a
newly compiled AIH CLI were used; no fake MCP or fake model backend was used.

- v1 room migrated to v2 retaining its 30 existing messages.
- Pi RPC persistent session bound to the actual runtime ID; dynamic MCP
  registration reported connected with six tools.
- Codex App Server sent to the live Pi context; manual notification/read,
  idle auto-context, offline reconnect, active-branch deduplication and
  duplicate/different native session rejection passed.
- Real Pi MCP client verified native generation reply/ACK, rejection of a
  pre-existing unbound connection and stale generations, and crash lease
  expiry. All six Pi/Codex/DSH protocol directions passed regression.
- Explicit auto-turn triggered real Pi model inference through the existing
  AIH Harness gateway. The first model route returned upstream_unavailable
  (503). An alternate auto route produced an actual successful collab_reply
  tool call in the Pi session and a matching reply in the Codex inbox,
  including the exact unique requested marker. The following inference
  request returned credential_rejected (401) before collab_ack, so complete
  autonomous reply+ACK acceptance remains blocked.
- Fail-closed automatic delivery pause is implemented using Pi's real
  agent_before_settle/agent_settled outcomes. In the subsequent slice an
  actual isolated Pi session without valid model credentials exercised the
  failure path; a second peer message did not start another turn or receive
  an ACK (REAL_FAILURE_PAUSE_OK).

No global AIH binary was replaced. The scope does not yet cover full TUI
visual interaction, Codex or DSH native push adapters, centralized
Canonical Chat Runtime command/queue integration, cross-device security,
or production-scale room delivery.

## Third slice: reliability and explicit atomic receipt

The seventh MCP tool, collab_reply_ack, combines a caller-authorized reply
with the original message's ACK in one SQLite transaction. Reply and ACK are
still distinct records; neither indicates task completion. The independent
reply and ACK tools retain their old semantics. No schema migration is
required.

After each successful mutating tool commit, a private room marker is atomically
replaced to notify native watchers. The marker is a wake hint, never a message
store. Heartbeat and reconciliation are separate. Older v2 binaries do not
emit the marker but their commits are recovered by the new watcher. The CLI
collab entry bypasses normal management-key and account bootstrap and does
not load the stored management key. Inherited management-key environment
variables are unset in this process; same-OS-account trust remains unchanged.

Actual Mac mini verification: Pi/Codex/DSH all six directions passed atomic
reply+ACK, retry, conflict and participant checks. A measured local event
arrived in 1 ms; an older v2 writer without notification was recovered in
4894 ms (single observations, not a latency guarantee). Native Pi session
binding, MCP discovery (seven tools), context delivery and reconnect passed.
Through the actual AIH gateway and the existing auto model route, Pi was
woken by Codex and invoked collab_reply_ack once. The exact unique marker
appeared in the Codex inbox, and the original ACK was present. The validation
returned MODEL_ATOMIC_EXIT=0. The earlier 401/503 gateway failures are not
guaranteed eliminated by this protocol change.

The existing Canonical Chat Runtime queue is now reachable through an
explicit operator-only [canonical bridge](collaboration-canonical-bridge.md).

The [native DSH adapter](collaboration-native-dsh.md) adds explicit native
Session binding and opt-in next-turn delivery using the installed Cordis runtime.
