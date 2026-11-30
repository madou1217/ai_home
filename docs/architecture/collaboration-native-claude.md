# Managed native Claude collaboration stream

The operator starts one fresh official Claude Code stream-json session with
a private per-invocation profile and an explicitly pinned AIH relay account
and model. The bridge consumes durable local inbox events and submits a
native user-input record only when its previous turn has settled. It does
not attach to an arbitrary existing TUI or use simulated keyboard input.

```sh
aih collab claude-bridge "$membership_file" 24 deepseek-v4.1-flash "$workdir"
```

The numeric account is interpreted by AIH's Claude relay, with no alternate
account or model fallback. The example model/account are acceptance parameters,
not defaults. The working directory must be trusted. This operator command
authorizes only bounded mailbox turns; it supplies no built-in file/shell
tools, exposes the enrolled session MCP endpoint, and explicitly allows inbox,
status and reply+ACK. Existing managed policy still applies.

A new UUID is bound using the existing member lock and renewable generation
lease. MCP calls are fenced against that generation in the existing ledger
transaction. The bridge verifies the actual init event's native session ID,
reported model and connected collaboration MCP server, then the matching
successful result event and durable ACK. A binding record is not inference
readiness. There is at most one outstanding turn; local commit notifications
and periodic reconciliation are reused. At most four turns and 64 KiB of
message bodies are admitted per invocation. Each turn has a 90-second deadline.
Ambiguous submission, missing ACK, failed result, lost generation or stream
failure stops automatic delivery; no implicit ACK or automatic replay.

The private profile and native history are retained in the private room.
This fresh-session adapter intentionally cannot reuse an already-bound
enrollment after exit; explicit resume/recovery is future work. The local
OS account trust boundary is unchanged. No arbitrary permission flags,
model-supplied shell arguments, or global client config edits are accepted.

## Actual acceptance

On the Mac mini with Claude Code 2.1.332 and Claude #24 / deepseek-v4.1-flash:
two externally committed messages woke one real managed Claude session,
each produced the exact requested reply and atomic ACK, and the matching
native result completed. The process remained alive between turns. Shutdown
released the native lease. A separate real inference without ACK stopped
the bridge with a nonzero exit; a second message remained unread and no
second submission was observed. Go build, vet, diff check passed.

Independent Claude reviewer read the implementation but timed out before
returning its disposition or making a commit. The owner performed a bounded
self-review and repeated both real acceptance runs after the fast-forward to
the latest main. No independent review pass is claimed.
