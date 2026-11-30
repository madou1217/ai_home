# AIH Remote Workspace V2 — native remote development

Date: 2026-11-29
Status: Phase 1 read RPC and Phase 2 read-only FUSE implementation live-verified on
Mac + AWS. Native AGY read, production supervisor, low-latency optimization and
write-plane acceptance remain open. Phase 3 durable journal and authority-local mutation primitives are
implemented and live-verified; no write RPC or writable mount is exposed.

## Invariants

- The native AGY process, provider account, and inference/session host remain on
  AWS. Mac is the sole authority for project bytes and Mac-native development.
- No mirror, full-tree materialization, background rsync, dual-authority merge,
  or fallback to a stale local directory. A bounded read cache is not a replica.
- RemoteFS is a Linux FUSE mount of an explicitly enrolled root. The mount
  identity is workspace ID, connector ID and mount generation. Native AGY file
  tools use the ordinary filesystem API, not replacement MCP file tools.
- Commands that need Mac's toolchain must execute on Mac. FUSE alone does not
  forward execve: Linux commands, shell builtins and arbitrary child processes
  must not be represented as executing on Mac unless routed there. Use an
  explicit remote command adapter first; investigate native AGY shell/terminal
  integration and launch wrappers against the actual binary before claiming
  transparent command parity. Unsupported commands fail visibly, never silently
  change execution target.
- Existing connector authentication, revocation, capability negotiation, job
  runner and output cursors are reused. No management key in the AGY process.
- Preserve existing V1 workspace/mirror functionality as a separate mode.

## Boundaries

| Module | Responsibility |
|---|---|
| internal/remoteconnector | Versioned wire contracts and capability negotiation |
| internal/adapters/remotefs | Authority-side confined filesystem primitives |
| internal/adapters/workspaceconnector | Existing authenticated transport and operation dispatch |
| internal/adapters/remotefsmount | Linux FUSE requests, handles, cache, errno mapping |
| RemoteWatch (planned) | Authority change stream and client invalidation |
| RemoteExec (planned) | Target-aware command invocation, persistent Job and output cursors |
| internal/adapters/remotefs/journal | Durable intent/outcome and fail-closed admission; operation-specific reconciliation planned |
| Remote Workspace supervisor (planned) | Mount readiness, lifecycle, admission, AGY launch and doctor |

## Phase 1 — implemented read plane

- workspace.remotefs.stat: lstat semantics; metadata contains Go FileMode
  representation, size, nanosecond mtime and kind; no absolute host path.
- workspace.remotefs.read: bounded offset/length (1 MiB per call), JSON byte
  encoding, EOF and descriptor metadata. No whole-file loading.
- workspace.remotefs.read.v1: independently negotiated and requires the
  ordinary read grant. Both Server and Connector enforce the new capability.
  Previously enrolled identities do not automatically gain it; a new enrollment
  with upgraded peers is required until an explicit grant-upgrade flow exists.
- os.Root confines traversal including symlinks. Unix file opens are nonblocking
  to avoid a FIFO race. Phase 1 accepts UTF-8 slash-separated relative paths
  without backslash or NUL. Arbitrary POSIX filename bytes and mount-specific
  path rules are deferred.
- Descriptor size/mode/mtime are compared before and after read. These are
  advisory change signals, not an authoritative revision, snapshot, lease,
  or protection from all concurrent local writes. Root identity is not pinned
  across separate RPCs yet; future authority instance must hold a stable root
  descriptor and validate root replacement.

## Phase 2 — read-only mount (implemented core)

- Linux go-fuse mount with independent workspace.remotefs.mount.v1 capability.
  No mount if root lookup or capability negotiation fails. Old grants require
  explicit reenrollment; no silent privilege expansion.
- Mac Authority pins an os.Root descriptor and checks the enrolled root identity
  on every call. Remote open descriptors are bounded and closed at Connector
  disconnect. Handle operations never silently reopen a pathname on reconnect.
- Lookup uses parent identity; directory pages are sorted, bounded, and carry a
  revision of names and kinds. Open checks object identity before and after
  opening. Pread and fstat use the actual authority descriptor.
- Safe relative symlinks and bounded leading parent components are supported;
  absolute targets, traversal outside the mount and parent components after
  named components are rejected. This intentionally does not expose an AWS
  host path through a Mac symlink.
- Linux inode numbers are stable for the same path + authority identity.
  Hardlink aliases, rename-stable inode numbers, exact ctime/ownership/link
  counts and native case-collision behavior remain incomplete. Authority
  performs the actual Mac path lookup, which may be case-insensitive.
- Read-only, noexec, nosuid, nodev, default_permissions, direct I/O, zero
  attribute/entry/negative TTL; no content cache or mirror. No offline reads.
- Server-owned direct Hub.MountRead avoids a management HTTP round trip and
  credential entirely. The separate aih-remotefs helper is an isolated
  loopback-only diagnostic client, not the production supervisor.
- Disable splice on this read plane to avoid kernel pipe-size warnings for
  1 MiB frames. The mount remains single logical RPC per read.
- Open handle admission is bounded at 1024 per Connector session. A crashed
  mount while the Connector remains online still needs per-mount lease/cleanup
  before production activation; reconnect closes old session handles.
- Mount file-tools integration is not the same as remote exec. Native AGY must
  be validated with an authorized account and no replacement MCP file tools.

### Cross-machine observed evidence (2026-11-30)

Real ARM64 Linux AWS with /dev/fuse and fusermount3, Mac APFS authority.
Isolated test workspace; no production processes restarted or replaced.

1. Reverse SSH loopback tunnel to a temporary Mac HTTP Hub: native FUSE
   mount, 600 entries, 6 MiB read, readonly enforcement, symlink rejection,
   preserved open descriptor across Mac rename/replacement, stale descriptor
   after reconnect and fresh read afterward. 4 KiB read p50 266.73 ms,
   p95 275.19 ms (n=20); 6 MiB read 5.887 s, 1.02 MiB/s.
2. Final-topology isolated AWS Hub + in-process FUSE, Mac Connector connected
   through an SSH forward: same functional checks passed. First direct run
   4 KiB p50 292.13 ms, p95 343.80 ms; 6 MiB 6.470 s, 0.93 MiB/s.
3. Final rerun with stable per-path inode numbers and bounded parent-link
   support: all checks passed including repeated stat inode identity and new
   inode after replacement. 4 KiB p50 271.76 ms, p95 345.03 ms; 6 MiB
   6.388 s, 0.94 MiB/s. This is a WAN/SSH test baseline, not a production
   transport benchmark or proof of low latency. Measure direct link RTT,
   batch metadata, improve frame transport and add watch-backed bounded
   caching in later phases; do not relax freshness to manufacture speed.

AGY native probe: AWS binary exists. Bare process failed authentication before
opening a Mac-only random marker. The existing aih agy invocation exited but
did not open the marker or return its contents. Do not mark AGY acceptance
passed; use a correctly selected existing account projection and native launch
path. No credentials were copied or inspected. No inference result or file
read is claimed. Test logs are under .test-artifacts/remote-workspace-v2/
(aws-live.log, direct-hub-live.log, direct-hub-managed-agy.log).

## Phase 3 — mutations and recovery

### Implemented foundation: durable operation journal

- Private SQLite WAL database with synchronous=FULL, immutable workspace +
  root authority scope, operation UUID and typed-request SHA-256 fingerprint.
- Begin durably records an intent before returning the single execution ticket.
  A completed duplicate returns the recorded result, while the same UUID with
  a different request is rejected. SQLite IMMEDIATE transactions serialize
  independent connections. An unresolved intent or ambiguous outcome blocks
  all new mutations in that workspace.
- Finish accepts only an active ticket and records committed/rejected/ambiguous.
  The caller must sync the actual operation at its specified durability boundary
  before committing the result. No filesystem mutation is performed by the
  journal itself. No raw file payload is persisted by fingerprinting.
- Crash/timeout between filesystem mutation and journal commit stays unresolved;
  no blind replay or automatic success. Operator reconciliation, operation
  pre/postcondition contracts, per-mount identity/leases and bounded retention
  are still required before enabling mutation RPCs.
- Actual Mac APFS + SQLite live exercise: committed operation replayed after
  database reopen; changed payload with same UUID rejected; independent DB
  connections admitted exactly one pending mutation; child process exited
  abruptly after a real file and parent-directory sync but before Finish.
  Reopen preserved intent, preserved the file, blocked duplicate and new
  writes, and rejected wrong-root journal reuse. JOURNAL_LIVE_OK.
  Evidence: .test-artifacts/remote-workspace-v2/journal-live.log.
- No remote write permission, write RPC, or writable FUSE mount enabled.

### Authority-local mutation primitives (implemented, 2026-11-30)

- Explicit Mutator opens a pinned root and a private, persistent journal outside
  the exported tree. Ancestor identity checks handle APFS case aliases.
  It is not registered with Connector RPC or FUSE. No remote write grant exists.
- Eight typed operations: exclusive create, mkdir, positional write, truncate,
  fsync, no-replace rename, regular-file unlink, empty-directory rmdir.
  Create/mkdir sync object and parent; write/truncate sync descriptor;
  namespace changes sync affected parent directories before terminal outcome.
  macOS rename uses RENAME_EXCL, Linux uses RENAME_NOREPLACE. No fallback to
  overwrite rename. Symlink unlink and replacement rename are unsupported.
- Parent/object identity and size/mode/mtime/ctime are checked. Write/truncate
  rejects multi-linked files and uses non-following final opens. ctime is
  also carried through the mount read metadata. A same-size local edit with
  restored mtime was detected in live APFS testing.
- Each request has a canonical UUID and typed fingerprint. Persisted terminal
  outcomes replay without issuing a filesystem call; ambiguous results and
  outstanding intent prevent all subsequent mutation admission. Separate
  SQLite evidence records path, destination, parent identities, expected
  metadata, offset, length, mode/size and optional data SHA-256, not raw bytes.
- Outcome persistence after filesystem side effects uses a bounded detached
  context; if persistence fails, the Mutator refuses further writes. Read-only
  InspectUnresolved returns actual source/destination observations, including
  a bounded range digest for writes, and leaves the journal/write gate intact.
  Matching bytes cannot establish causality; no automatic reconciliation.
- True APFS live evidence: create/mkdir/write/truncate/fsync; stale version,
  restored mtime, hardlink, symlink and traversal checks; cross-directory
  rename preserves inode; destination conflict preserves both files;
  nonempty rmdir rejects; unlink/rmdir pass; terminal replays after reopen
  do not resurrect files or overwrite newer edits. A separate child process
  persisted intent, wrote and fsynced an actual file, then exited without
  Finish. On reopen the pending inspection found the correct digest,
  blocked a fresh write and detected a subsequent local edit. This exercise
  targets the journal/inspection crash boundary, not a fault injection
  within Mutator.Execute itself. Existing read and journal regressions passed.
- Logs: .test-artifacts/remote-workspace-v2/mutation-live.log and
  recovery-inspect-live.log. macOS build and Linux ARM64 cross-build passed;
  Windows read path compiled. No production service was changed.

### Remaining mutation implementation

- The current prototype is authority-local and path-oriented. True remote
  writable handle lifecycle, FUSE callbacks, separately negotiated write grant,
  per-mount identity/leases and reconnect recovery are still required.
- Same-user local processes can change directories/files between a precheck
  and a syscall; POSIX has no general compare-and-unlink primitive. The
  current checks are not an atomic concurrency guarantee. Namespace operations
  must stay disabled remotely until a coordinated conflict policy is accepted.
- Replacement rename (editor atomic save), chmod, symlink operations, exact
  POSIX hardlink/inode behavior, explicit audited operator reconciliation,
  journal growth/retention, mount ownership and production crash/power-loss
  semantics remain incomplete. No claim of physical power-loss durability:
  current tests cover process failure after fsync, not device power failure.
- The next integration must not let a writable mount silently fall back to
  path-based stale writes or ignore an unresolved operation.

Implement create/write/truncate/rename/unlink/mkdir/rmdir, fsync, chmod and
required handle semantics. Start with write-through, no offline writeback.
Do not acknowledge an operation until authority durability guarantees specified
for that operation are met; distinguish flush from fsync. A durable SQLite
journal records workspace/generation, operation ID, payload fingerprint and
terminal outcome. Retries use the same ID, reject different payloads and do not
re-execute a known committed mutation. Crash between filesystem mutation and
journal commit requires operation-specific reconciliation (intent + pre/post
conditions); journal alone is not exactly-once. Unresolvable outcomes are
reported as ambiguous and blocked for explicit reconciliation, not blindly
replayed. Rename and atomic-save semantics, concurrent local edits, Git locks,
and fsync crash recovery must be verified on APFS. Start with no remote write
permission until these gates pass.

## Phase 4 — RemoteWatch

Use Mac native change notifications and monotonic sequence/cursor with
generation. Coalesce notifications but preserve invalidation correctness;
include old/new parent for rename, drop stale cache on overflow/gap/root
replacement. FUSE inode/entry invalidation makes Linux metadata visible again.
An inotify consumer does not automatically receive arbitrary remote edits;
verify actual AGY watcher behavior and implement an explicit bridge when
needed. Reconnect invalidates affected cache; bounded TTL is only a fallback
for read freshness, never a substitute for write correctness.

## Phase 5 — RemoteExec and native AGY integration

Preserve native AGY file tools and inference on AWS. Supervisor attaches only
after mount ready, chooses explicit local/remote execution target, translates
cwd/argv paths without unsafe shell concatenation, and reuses persistent Mac
Jobs. Support stdout/stderr cursors and eventual PTY/interactive sessions;
preserve process identity across reconnect without duplicate starts. Keep
approval and OS sandbox policy separate: existing command cwd restriction is
not a real OS execution sandbox. Verify Git, compiler/build tools, package
manager, interactive commands and Mac-only SDK tools using real commands.
Report unsupported native execution paths rather than relying on PATH shims
as universal interception.

## Phase 6 — fault and performance acceptance

Real AWS Linux to Mac APFS, native AGY and no full mirror. Verify local and
remote edits, rename/delete, executable modes, Git operations, symlink boundary,
large binaries, concurrent edits, mount/agent/connector/server restarts, WAN
disconnect during read/write/rename, journal ambiguity, watch cursor gaps and
revocation. Measure cold/warm p50/p95/p99 and throughput, reconnect time, cache
memory/disk bytes and operation outcomes; publish data before asserting a
performance advantage over VS Code Remote SSH. Compare same project, link and
workload, distinguish user-perceived latency from RTT; no synthetic target
reported as observed.

## Phase 1 observed evidence

- macOS build of protocol, RemoteFS, Connector, Hub and HTTP handler succeeded.
- Linux amd64 cross-build of authority-side RemoteFS package succeeded.
- Local live execution used real loopback HTTP + WebSocket, temporary SQLite
  enrollment, actual Mac filesystem and real Connector/Hub/HTTP handler.
- A 6 MiB real file was read at offset above 5 MiB without whole-file transfer.
- EOF, traversal, symlink escape and oversized read behaved as required.
- A local edit was immediately visible to the next RPC; this is uncached read
  freshness, not watcher/inotify acceptance.
- A close and fresh dial with the existing workspace identity restored read
  access; this is reconnect capability, not interrupted mutation recovery.
- Evidence: .test-artifacts/remote-workspace-v2/live.log (ignored by Git).
- No production process or AWS deployment changed. The working tree contains
  unrelated concurrent changes; scope all further review/commits to this task.

## Review and delivery boundary

Scoped self-review used because no independent reviewer was invoked in this
session. The read-only implementation is compiled and live-verified; production
activation is deliberately gated. No production deployment, account mutation,
force-push, or history rewrite was performed.
