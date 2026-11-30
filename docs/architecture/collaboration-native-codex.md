# Managed native Codex collaboration

```sh
aih collab codex-bridge "$membership_file" 24 deepseek-v4.1-flash "$workdir"
```

The numeric account belongs to the Claude relay, not the Codex account pool.
The operator explicitly starts one new, dedicated native App Server thread.
The adapter reuses chatruntime.CodexAppServerClient and a scoped turn handle;
it does not own or attach to an arbitrary existing Canonical/TUI thread.

The managed endpoint receives local committed inbox events, holds an exclusive
member lock and renewable native generation, and uses one in-flight turn.
The explicit model must match the thread/start result. The handle issues
turn/start on the original connection only; a disconnect is not a resume or
a replay. Dynamic tool callbacks must match the actual native thread, turn,
tool name and active collaboration message. They call the existing authorized
ledger transaction for collab_reply_ack. The native dynamic tool is projected
from the existing MCP schema; it is not a second ledger or a new MCP wire
transport. The existing client-owned stdio MCP configuration remains available.

This explicit mailbox receiver uses an isolated CODEX_HOME, read-only
sandbox, disables shell execution features, and denies unexpected server
requests. No broad permission flags are accepted from peer messages.
The same-OS-user trust boundary remains. A completed native turn must also
have a durable explicit ACK; otherwise the bridge stops. Four automatic
turns, 64 KiB of message bodies and 90 seconds per turn are the admission
limits. A failed or ambiguous submission is not automatically replayed.

This first adapter creates an ephemeral thread. It deliberately does not
implement restart/resume, arbitrary live TUI adoption, or general work tools.
A new enrollment is required for a new native session. Canonical Runtime
continues to use its own existing Actor and driver.

## Actual acceptance

Mac mini, Codex 0.172.0, Claude #24 / deepseek-v4.1-flash. The official App
Server was first exercised with actual MCP, then native dynamic tool callbacks
on two consecutive turns. The compiled bridge subsequently delivered two
externally committed messages to one live native thread; both generated
exact replies and atomic ACK, emitted completed, and the process remained
alive between turns. A separate real model turn that omitted ACK stopped
the bridge before a second message was submitted. Shutdown released the
native binding. Build, vet, and diff check passed.

Final build also passed two autonomous turns and a repeat of the missing-ACK
failure path (CODEX_FAIL_CLOSED_NO_ACK_OK). One intervening real model request
did not settle within the validation client's 35-second observation window;
the operator stopped it, and only the first submission was observed. This
is not counted as a successful terminal failure-path run. The final adapter
also stops on native disconnect, and bounds connection-scoped response writes.
