# Canonical Runtime collaboration bridge

This is a bounded operator-owned adapter to the existing Canonical Chat
Runtime management API, not a new provider runtime, native-session adoption
service, or agent-facing management tool. The existing Session Actor and
queue lifecycle retain authority over execution and permission decisions.

## Use

Create a private room and an unbound member using the
[local mailbox](collaboration-local-mailbox.md). Select an existing
Canonical Session ID for the same provider in the AIH Server. The operator
supplies the explicit numeric loopback HTTP origin and a private management
key file. Do not expose that file to agent prompts or mount this command as
an MCP tool.

```sh
aih collab canonical-bridge "$member" "$canonical_session_id" \
  http://127.0.0.1:9527 /absolute/private/path/management.key
# Explicitly keep receiving new messages:
aih collab canonical-bridge "$member" "$canonical_session_id" \
  http://127.0.0.1:9527 /absolute/private/path/management.key --watch
```

The default processes the current inbox snapshot and exits. Watch mode
receives local commit events and reconciles every five seconds. Each process
admits at most four new queue entries and remembers at most 256 processed
message IDs; it exits at the budget. Duplicate replay receipts do not use
the new-admission budget. The oldest 20 unacknowledged messages form the
inbox window, so ACK old messages to advance a full window.

The bridge is an explicit operator choice to queue peer content. The
after_turn policy may execute a queued message automatically when the
existing Runtime's state and policy allow it. The bridge never issues
turn.submit, steer, approval, or queue.dispatch. It wraps content with
the sender, stable message ID and an untrusted-content notice. It never
manufactures peer authorization. Do not start the bridge for an untrusted
room or session with inappropriate tool permissions.

## Delivery and identity

- Verify the actual canonical snapshot's session ID, provider runtime
  identity, open state and advertised queue.add capability before sending.
- Hold the private member lock, reject native-bound members, and use only
  that authenticated member's unread inbox. No new session is created.
- Send queue.add with policy after_turn to the existing command API.
- Compute a stable command ID from membership ID and message ID. A lost
  response or restart replays the same command; the Runtime's durable
  command idempotency owns the queue receipt. The command ID is independent
  of target session so reusing it for a different session on the same
  server conflicts instead of silently rerouting it.
- Require a confirmed queue ID and matching command/session identities.
  Stop on ambiguous or failed admission. Queue admission is NOT explicit
  ACK, model completion or native turn acceptance. The ledger remains
  unread until the actual recipient acknowledges it.
- Emit JSONL receipt records containing messageId, sessionId, commandId,
  queueId and duplicate. No management key or message body in receipts.

The only management credential is the operator's explicit private key file.
The HTTP adapter uses numeric loopback, no proxies, no redirects, bounded
responses and timeouts. It does not start an agent child or expose a
management tool. This remains within the local trusted OS account; there
is no claim of per-process sandbox isolation. The canonical destination
is explicitly selected per invocation, not a persisted verified native
binding. Cross-server replay is outside this local bridge's contract.
Do not use one enrollment for unrelated sessions.

## Real acceptance

On the Mac mini, an isolated actual aih-server process used a private
temporary data root, generated test-only keys and real Canonical Runtime.
A Codex work session was created via its management API; queue.add was
advertised. The actual AIH CLI, SQLite room and MCP endpoint were used.

- Message admitted to its actual Canonical Runtime queue with after_turn.
- Restart returned the same queue ID and duplicate=true.
- New session stayed idle, and no implicit receipt ACK was written.
- Provider mismatch and non-loopback origin were rejected.
- Watch mode received a new committed message and inserted it in the
  existing session queue without manual intervention.
- Final real server validation also rejected replay into a different
  canonical session on the same server, rejected a second active bridge
  for the same member, and stopped after four new admissions while leaving
  the fifth new message unread and unqueued.

This is genuine queue integration, not proof of a live Codex model turn
or arbitrary existing TUI takeover. The actual native session-scoped
MCP mounting for Codex and DSH (including DSH's host/session permission
boundary), remote transport, and Windows ACL enrollment remain separate
work. Only the Codex Canonical Runtime destination was exercised here.
