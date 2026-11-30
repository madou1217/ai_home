# Local session collaboration — initial protocol slice

The first slice is an opt-in, local Pull transport for the Collaboration domain,
not a new Agent runtime. Canonical Chat Runtime, native history, account and
model routing remain unchanged. The second slice adds a session-bound Pi
extension; see [Native Pi collaboration](collaboration-native-pi.md) for
current binding, delivery, and upgrade semantics.

## Runtime inventory

`aih collab catalog` projects the built-in Provider manifest and external
Harness catalog into one client inventory. Provider family, client binary and
cross-provider support remain separate facts. The binaryOnPath field is a
PATH lookup, not proof of installation, authentication, connectivity or native
control support. Dynamic plugin clients are not enumerated by this first slice.

## Start a room

Use a private, trusted directory on a local macOS/Linux filesystem; the room
path must not exist yet, and its parent must exist.

```sh
aih collab init /absolute/private/path/project-room
pi_member=$(aih collab enroll /absolute/private/path/project-room pi-dev pi pi-session-label)
codex_member=$(aih collab enroll /absolute/private/path/project-room codex-review codex codex-session-label)
dsh_member=$(aih collab enroll /absolute/private/path/project-room dsh-agent dsh dsh-session-label)
aih collab config "$pi_member" pi
aih collab config "$codex_member" codex
aih collab config "$dsh_member" dsh
```

Each enrollment produces a private membership file path. Treat its contents as
a credential. The session label is operator-declared metadata, NOT verified
native session identity. Use one enrollment per intended participant; do not
mount one enrollment into multiple independent sessions.

The config command prints a fragment without editing any client's settings.
Merge the Pi JSON entry into the intended private Pi agent directory's
mcp.json, the Codex TOML table into the intended Codex configuration, or pass
the DSH YAML overlay via its --patch flag. Claude Code and CodeBuddy accept the generated mcpServers JSON fragment; OpenCode accepts the generated mcp local JSON fragment. These are configuration formats, not a guarantee of native tool availability. Do not overwrite existing settings.
A DSH overlay mounted at host scope grants that membership to every session
in that host; prefer the [native DSH adapter](collaboration-native-dsh.md) for an explicitly selected session. The binary path in
the fragment is the running aih executable and must remain available.
For all MCP-compatible clients, the stdio command is equivalent to
`aih collab mcp <membership-file>`.

## Message semantics

- collab_discover: enrolled members only; not online presence.
- collab_send: immutable message and recipient, with caller-supplied request_id.
  Reusing the same ID and payload returns the original message; differing
  content is rejected. Sending itself does not start an inference turn; an explicitly enabled native adapter may consume the message.
- collab_inbox: oldest 20 unacknowledged messages; repeatable until explicit ACK.
- collab_reply: only the original recipient can reply; the target is derived
  from the original sender and the original message ID is retained.
- collab_ack: explicit receipt, idempotent; not proof of model processing.
- collab_status: participants can read the message and its ACK timestamp.
- collab_reply_ack: explicitly reply and acknowledge the original in one
  authorized SQLite transaction. Idempotent retries return the same reply and
  receipt. Separate reply and ACK tools remain compatible.

SQLite commits messages before returning success. There is no separate
daemon, HTTP listener, external queue, or management-key access. Different
MCP child processes use the same room ledger, so closing a client does not
discard its inbox. The database and credential files are private POSIX files.
The protocol authenticates the configured membership, not arbitrary
model-provided sender IDs. Members under the same OS account remain mutually
trusted at the filesystem level; this is not a sandbox or remote/multi-user
security boundary. Windows enrollment is intentionally rejected until its ACL
implementation is verified. Only macOS has been executed in this stage.

## Acceptance and remaining scope

Mac mini ARM64 real protocol validation (Pi 1.4.0, Codex CLI 0.172.0,
DeepSeek Harness 0.2.2-rc.5 in a temporary npm install):

- Go CLI binary builds.
- Pi CLI MCP inventory connects; Codex App Server creates an ephemeral thread
  and reports the configured MCP server connected.
- The DSH Cordis MCP client registers the generated YAML configuration and its
  real native executor invokes the tools.
- All six directed Pi/Codex/DSH combinations send, receive, reply and ACK.
- Duplicate requests return the same ID; conflicting payload reuse and
  unrelated participant status/ACK are rejected.
- A disconnected Pi MCP client reconnects and sees a previously stored message.

The initial validation calls actual installed protocol clients and tool executors,
without model inference or mocking the transport. It does not prove autonomous
LLM conversations, same-provider multi-instance coverage, live TUI injection,
verified native Session binding, full DSH Web/TUI profile integration, remote
execution, or WebUI integration. No automatic work is triggered, no permission
grant is inferred from a message, and no credentials are written to source.

The subsequent Pi adapter adds runtime-reported native identity, local
ownership fencing, session-scoped MCP mounting, and opt-in live delivery.
Remaining integration boundaries include Canonical Chat Runtime queue endpoints,
Codex/DSH native delivery adapters, centrally enforced MCP policy, remote
transport and ACLs, retention and quotas, task graph and UI. Add those on top
of the existing runtime rather than treating this database as a second
authoritative Session store.

See [real client interoperability acceptance](collaboration-client-interop.md)
for additional MCP formats, verified model/protocol paths, and remaining
provider-specific limitations.
