# Native DeepSeek Harness collaboration

The DSH adapter uses the installed Cordis runtime, not a second Agent loop.
It mounts a private native endpoint for one explicitly selected session ID,
then delivers through DSH's own next-turn queue. The existing SQLite room
remains the message ledger; native session history is not a second ledger.

## Installation and use

Generate an invocation-local plugin for an existing enrollment:

```sh
aih collab dsh-extension "$dsh_member" "$native_session_id" "$dsh_entry_file" > /absolute/private/path/aih-collaboration.mjs
```

The entry file is the installed DSH JavaScript entry (for example
node_modules/@deepseek-ai/dsh/lib/bin.js). Add the following private overlay
to the actual DSH profile invocation with its --patch flag:

```yaml
- insert:
    - id: aih-collaboration
      name: /absolute/private/path/aih-collaboration.mjs
```

Use the real session ID when creating/resuming the session. Generate the
plugin with --auto-turn only when the operator explicitly authorizes incoming
messages to start model turns. Without this flag, the model can use the
mailbox tools but incoming messages do not start inference. Do not mount a
second host-wide MCP configuration for the same membership. The name
aih_collab_live is reserved for this adapter.

The plugin resolves DSH packages from the installed entry file, listens for
agent/created and agent/disposed, mounts the seven MCP tools in the Agent
context, and uses the real agent status, inbox and session event APIs.
A dispatch guard denies calls to the reserved tool namespace unless the
caller is the exact live, ready, bound Agent; inherited tool definitions
are not an authorization grant. Existing tool approval is preserved.

Automatic delivery waits for idle with no pending native input. It uses
agent.send(message, 'next-turn', true) and marks the content explicitly
as untrusted external input. Delivery attempts are bounded to four turns
and 64 KiB per binding lifetime. Delivery pauses after a failed native turn.
The ledger ACK remains explicit. The adapter deduplicates against the current
inbox and derived messages plus its current-lifetime attempt set; compaction
that removes the originating message can weaken historical deduplication.
The lease and native endpoint generation follow the same mechanism as Pi.
DSH and dsh-tui share a native session ID namespace within a room. Switching
sessions requires a new enrollment.

## Actual validation

macOS ARM64, DSH 0.2.2-rc.5, sdk-minimal profile, with only the intended
reply+ACK tool approved. Model deepseek-v4.1-flash, pinned to Claude account
#24 through AIH. The real SDK created a live session, the Cordis plugin
bound it and mounted seven tools, and a second independent session in the
same process exposed zero of those tools. An incoming peer message started
a native turn without a session/prompt call; actual inference executed
collab_reply_ack and the originating member observed the exact unique marker
and ACK in SQLite. A subsequent run also observed turn/end. No fake model
or MCP transport was used.

This validates the SDK Agent runtime, not the DSH Web or dsh-tui renderer.
Descendant dispatch denial is implemented using DSH's monotonic guard API;
a separate descendant execution regression has not been performed.
The configured ID is an operator selection; this does not implement automatic
binding when a UI creates arbitrary sessions. No global client installation,
profile, permission policy or account settings are changed by the generator.
