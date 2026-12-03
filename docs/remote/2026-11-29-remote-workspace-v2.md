# AIH Remote Workspace V2 — native remote development

Date: 2026-11-29 (rolling implementation record; latest update 2026-12-03)

Status: phases 1–2 read plane and FUSE core are live-verified. Phase 3 mutation journal and experimental writable FUSE, phase 4 native watch/invalidation, and phase 5 structured Mac execution have implementation and partial real-machine evidence.

**2026-12-03 status correction:**
- A real AWS ARM64 + Mac APFS scratch-workspace AGY run using the advertised `gemini-4-hydrogen` model completed a Mac-only marker read, exact file edit independently checked by the Mac authority, a Mac-side `uname -s` command returning `Darwin`, and native `end_turn`. This closes that exact isolated AGY read/edit/command scenario; it does not prove all AGY models, every native tool path, production deployment, or all Harness adapters.
- Managed mount retirement passed a live AWS/Mac run: three distinct leases were opened and explicitly closed; each retired lease was subsequently rejected. This verifies normal retirement, not every ambiguous-open, transport-loss, or crash boundary.
- Codex native protocol admission passed against a Mac-backed FUSE mount, but the test used an empty unauthenticated profile. It is protocol admission only, not authenticated Codex inference or Codex-directed file mutation.

Still open: production-safe concurrent namespace mutation against arbitrary local writers; full editor atomic-save/POSIX/NTFS semantics and audited ambiguous-write reconciliation; complete native event semantics (including Linux inotify consumer behavior); strict OS-level execution isolation; full Windows/WSL2 and Ubuntu Desktop Remote Workspace runtime acceptance; all-provider/all-Harness real tool loops; whole-system fault recovery; integrated regression; 24/48-hour soak; same-workload VS Code Remote SSH performance comparison; independent security review and production activation.

No Mirror, full-tree replica, or background rsync is the intended architecture. A bounded verified-read cache is not a replica. Treat every PASS as limited to its named platform, model, code baseline and fixture. This rolling engineering record is not by itself a production release sign-off.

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
| internal/remoteconnector | Versioned wire contracts, capabilities, lease and recovery contracts |
| internal/adapters/remotefs | Platform-native confined filesystem authority, descriptors and mutations |
| internal/adapters/workspaceconnector | Authenticated transport, session supervisor, lease admission and operation dispatch |
| internal/adapters/remotefsmount | Linux FUSE requests, managed leases, descriptor rebinding, watch/cache and errno mapping |
| RemoteWatch | Bounded authority event stream, generation/cursor recovery and client invalidation |
| RemoteExec | Target-aware command invocation, owned jobs, approvals and output cursors |
| internal/adapters/remotefs/journal | Durable mutation intent/outcome, replay protection and fail-closed recovery |
| Remote Workspace supervisor | Connector reconnect, authority lifetime, mount readiness, Harness launch and lifecycle |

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
  advisory change signals, not an authoritative revision or snapshot, and do
  not protect against all concurrent local writes. The original Phase-1
  implementation did not pin root identity across RPCs; the later managed
  mount lease now binds to the exact root identity and retires on replacement.
  Neither mechanism provides a filesystem-wide snapshot.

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
- Open handle admission remains bounded at 1024 per Connector session. The
  later managed per-mount lease implementation adds a separate 16-lease / 256
  descriptor scope, renewal, explicit close and expiry cleanup; it supersedes
  the earlier per-mount cleanup gap. Connector-session teardown still closes
  remaining session descriptors after request workers drain.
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

### Experimental writable FUSE integration (2026-11-30)

- Separate workspace.remotefs.write.experimental.v1 capability. Existing
  enrollments and production HTTP enrollment paths do not grant it. Only
  explicitly isolated server-side enrollment and Connector config can use it.
  Legacy write/command operations are denied for the experimental write-only
  enrollment. The experimental state directory must be private and outside
  the exported tree.
- Actual writable descriptors are bound to a Connector session, expected file
  identity/version, parent identity and path. Writes, truncation and fsync
  use the existing open descriptor, not a newly resolved path. Session close
  closes descriptors; a stale descriptor never silently reopens on reconnect.
  Renamed/unlinked writable descriptors are conservatively rejected rather
  than claiming full POSIX semantics.
- FUSE supports create/mkdir/write/read/truncate/fsync/rename/unlink/rmdir and
  direct I/O. Replacement rename uses native atomic exchange (Darwin
  RENAME_SWAP / Linux RENAME_EXCHANGE), verifies both displaced identities
  before removing the old object, and retains the scene on uncertain outcomes
  where possible. Exchange plus cleanup is a two-step protocol, not a
  single atomic POSIX rename, and is not safe against arbitrary independent
  same-user namespace races. Keep production writes disabled.
- A failed or ambiguous mutation blocks new writes on that mount. Query the
  original UUID's durable outcome after a lost response, never issue a fresh
  mutation. Pending/unknown outcome stays fail closed. A confirmed committed
  outcome cannot revive a stale descriptor. New mount preflight checks the
  persistent journal; unresolved intent prohibits mounting writable.
- Live AWS ARM64 FUSE (rw,nosuid,nodev,noexec): Linux create/mkdir/pwrite/pread,
  truncate/fsync, os.replace, cross-directory rename/unlink/rmdir; Mac
  independently verified bytes. Local edit caused EAGAIN; reconnect stale
  descriptor failed, old mount stopped writes, new mount wrote successfully.
  The first exercise also established that close may correctly return EIO
  after an uncertain write; the harness was adjusted to accept that error.
  Evidence: .test-artifacts/remote-workspace-v2/aws-write-watch-live.log.
- At the time of this 2026-11-30 evidence entry, per-mount handle
  leases/expiry were still missing. The 2026-12-01 managed lease sections below
  supersede that item. Audited operator reconciliation, bounded durable
  retention, chmod/append/symlink write semantics, process crash injection
  inside the actual mutator, complete safe concurrent namespace policy, and
  native editor/Git acceptance remain open. No production CLI enables this
  mount.

### Remaining mutation implementation

- The newer experimental mount adds writable handles, FUSE callbacks and a
  separate grant. Per-mount identity/leases are implemented in code as of
  2026-12-01; transparent descriptor recovery still requires focused review
  and acceptance, and production integration remains gated.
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

Implemented an opt-in workspace.remotefs.watch.v1 stream with native fsnotify
(kqueue on Mac), bounded directory registrations, ordered sequence/cursor,
2048-event ring, generation reset on reconnect, gap/overflow reset, bounded
long poll and re-registration on directory topology changes. Linux mount
process polls and calls NotifyEntry/NotifyContent, invalidating known nodes
on reset. Still direct I/O, zero metadata/negative TTL, no content cache.
A kernel cache invalidation is not a synthesized inotify event.

Observed joint AWS/Mac exercise: 21 change events, 3 events for Mac-only
file, 37 successful kernel notifications, 6 resets, 2 watch request failures
around reconnection; after remount 2 events, 3 invalidations, zero failures.
Both Mac changes visible in next Linux reads. Evidence:
.test-artifacts/remote-workspace-v2/aws-write-watch-live.log.
Do not claim a lossless audit stream or native AGY watcher parity.

Use Mac native change notifications and monotonic sequence/cursor with
generation. Coalesce notifications but preserve invalidation correctness;
include old/new parent for rename, drop stale cache on overflow/gap/root
replacement. FUSE inode/entry invalidation makes Linux metadata visible again.
An inotify consumer does not automatically receive arbitrary remote edits;
verify actual AGY watcher behavior and implement an explicit bridge when
needed. Reconnect invalidates affected cache; bounded TTL is only a fallback
for read freshness, never a substitute for write correctness.

## Phase 5 — RemoteExec and native AGY integration

Implemented foundation: workspace.remote_exec.experimental.v1, requiring a
separate explicit native enrollment and Connector command opt-in. Legacy
shell execution/start-job remain denied on this enrollment; every structured
launch requires approval. PrepareMac explicitly maps marked AWS mount paths
to relative Mac cwd paths, preserves literal argv, rejects unmarked absolute
args and refuses an AWS-target request rather than silently executing on Mac.
Detached job runner supports direct exec.CommandContext(argv), separate
persistent launch UUID/fingerprint journal, replay of the original Job ID,
and existing byte-offset output cursor. A launch uncertainty blocks new
launches instead of resubmitting. Commands retain local user authority;
cwd checks and approvals are not an OS sandbox.

Fixed a concrete CLI regression: runAGYCommand previously intercepted all
aih agy invocations and printed session usage. Only session/acp now belong
to that dispatcher; normal native invocations proceed to the existing
provider launcher. Linux ARM64 full CLI build succeeded. Native AGY proof
and actual RemoteExec cross-machine acceptance are recorded separately.
No claim of automatic terminal interception, PTY or agent session recovery.

Joint cross-machine verification (AWS ARM64 Hub + FUSE, actual Mac Connector
and APFS): injected loss of one committed write reply; original UUID outcome
was recovered without reissuing the syscall. Structured Python argv command
ran on Mac (Darwin proof), mapped an AWS absolute mount path to Mac cwd,
preserved literal shell metacharacters, required a one-time approval, and
continued after Connector reconnect. Replay of the same launch UUID returned
the original Job ID, changed argv was rejected, and Mac independently
confirmed an append marker existed exactly once. These were real detached
job/real filesystem operations with an isolated test enrollment. No
production account, live workspace or service was changed by the file/job
test. AGY launch verification: the corrected temporary Linux ARM64 AIH binary
launched native AGY on the AWS FUSE mount, with a synthetic Mac-only nonce
file. Authority observed one open of the marker; AGY exited successfully and
returned the exact nonce, which the Mac controller independently matched.
No replacement MCP file tool was configured. Native read passed; native
AGY write, terminal interception, interactive PTY, and long-running agent
session recovery are not verified. No production executable was replaced.
Evidence: .test-artifacts/remote-workspace-v2/aws-native-full-live.log.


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

## Phase 5/6 follow-up — 2026-11-30 observed evidence

- Recovering mount is explicit, with a stable mount/root identity and exact
  authority metadata checks on stale descriptor rebind. Supervisor reconnects
  a previously enrolled identity with bounded backoff. A real WebSocket
  disconnect recovered in 1490 ms; original Linux read/write descriptors
  continued without remount. Independent Mac edits rejected stale rebind.
  Earlier probe then hung during native AGY edit; the isolated child was
  terminated. Evidence: aws-recovery-live.log.
- RemotePTY is an independently negotiated experimental capability, scoped to
  the supervisor lifetime. Mac PTY is real, with cursor-based bounded output,
  input sequence deduplication, resize, exit status, approval and timeout.
  Actual Darwin TTY survived Connector disconnect, 80x24 to 99x31 resize,
  repeated input was not repeated. MacTerminalHost implements ACP TerminalHost
  using durable structured remote jobs with exact approval matching and path
  translation. Agent-selected arbitrary environment is rejected.
- Binary read is explicitly negotiated; legacy JSON remains compatible.
  Same-link 6 MiB A/B (three each, SHA-256 verified): JSON 4.453/1.935/1.874 s;
  binary 1.804/1.877/1.781 s; medians 1.935 and 1.804 s (6.8% lower elapsed).
  This is a small sample, not comparative VS Code or tail-latency acceptance.
  Evidence: aws-pty-binary-live.log.
- Namespace replace/delete retains displaced objects in a pinned private
  same-volume state directory outside the exported root, under operation UUID.
  The admission budget is 256 entries/1 GiB of observed logical sizes; it is
  not a filesystem quota. No automatic cleanup. Ambiguous state remains
  blocked and inspectable. This avoids unconditional deletion of a shared
  pathname but does not establish atomic CAS against arbitrary local writers.
- Directory metadata batch RPC delivered 120 exact entries in 1 call/0.530 s.
  An attempted kernel READDIRPLUS integration blocked on live ls -l, so it was
  removed and DisableReadDirPlus restored. No kernel metadata caching or
  native directory enumeration speedup is claimed.
- Corrected final isolated AWS/Mac run independently verified original
  replaced/deleted contents retained, real Mac commands via ACP TerminalHost,
  git init/add/commit, Go build and executable output. Watch stats: 10 events,
  3 resets, 5 invalidations, 0 failures. Native ACP composition API mounts
  recovering FUSE, retains agent on AWS and routes client terminal callbacks
  through MacTerminalHost, but native AGY ACP startup was not verified
  (error_bytes=213); actual agent edit/terminal interception remain unverified.
  AWS_FINAL_LIVE_OK and MAC_WRITE_VERIFY_OK refer to the harness checks,
  not AGY ACP acceptance. Evidence: aws-final-rpc-live.log.
- Final scoped builds passed on macOS, Linux ARM64 and Windows AMD64.
  Real local regression runs returned LIVE_OK, JOURNAL_LIVE_OK,
  MUTATION_LIVE_OK, RECOVERY_INSPECT_LIVE_OK. All evidence files reside in
  .test-artifacts/remote-workspace-v2/ and are excluded from Git.

## Current release gates

- All experimental grants require separate server-side enrollment functions
  and explicit Connector configuration. Normal enrollments are unchanged.
- Writable mount is not production safe for arbitrary concurrent same-user
  namespace writers. Retention needs audited reconciliation and cleanup;
  no automatic pruning. Managed mount leases are implemented in code but the
  latest identity-bound reconnect changes remain unverified. Durable
  agent/process restart, full watch/inotify synthesis, integrated regression,
  and production wiring remain open.
- Automatic routing of actual native AGY tool calls and native agent edit
  remain unverified. The ACP composition API and actual Mac terminal host
  are not proof of native agent interception. No OS-level execution sandbox
  is supplied by approval or cwd restrictions. PTY reconnect is within one
  supervisor process, not a Mac process restart.
- READDIRPLUS remains disabled. No persistent content cache or full mirror.
  Large-project native enumeration, WAN fault matrix, p95/p99 and same-workload
  VS Code comparison remain outstanding.
- Scoped self-review used as documented fallback; independent reviewer not
  invoked. No production deployment or security policy modification.

## Review and delivery boundary

Scoped self-review used because no independent reviewer was invoked in this
session. The read-only implementation is compiled and live-verified; production
activation is deliberately gated. No production deployment, account mutation,
force-push, or history rewrite was performed.


## 2026-11-30 — native AGY acceptance update

- Native AGY 1.5.20 on AWS supports ACP initialize and session/load. Default
  HOME requires authentication; an existing authorized AIH account projection
  successfully creates the session. NativeACPConfig now requires an explicit
  account home outside the mount; no credential crosses the connector.
- Separate OS process cwd from ACP session cwd. Enter the FUSE mount after
  exec via GNU env -C, avoiding a pre-exec chdir deadlock in the Hub process.
- LoadSession is explicitly negotiated and reuses the original session ID;
  same-ID process restart and recovery after prompt timeout were observed in
  agy-split-live.log. No implicit prompt replay.
- Native edit originally exposed a destructive truncate/open version conflict.
  Writable mounts now negotiate CAP_ATOMIC_O_TRUNC, so truncate happens on
  the opened descriptor. POSIX overwrite, fsync and Mac independent check
  passed. After the prior SSH interruption, the strict live harness completed
  real AGY read/edit/read, committed 25 bytes, end_turn and independent exact
  Mac bytes (agy-edit-acceptance.log: AGY_NATIVE_EDIT_BYTES_PASS,
  AWS_FINAL_LIVE_OK, MAC_WRITE_VERIFY_OK).
- Native AGY terminal calls still bypass ACP TerminalHost; separate acceptance
  remains required. Windows existing management tunnel ran a real default
  terminal and native File.Replace with retained original, but not new
  RemoteFS code. Ubuntu Desktop not discovered; NexusDock context failed.
- Scoped self-review fallback; no production deployment. Local build and
  actual synthetic AWS/Mac live test passed. Keep arbitrary concurrent
  namespace writers, production lifecycle, and platform expansion gated.

## 2026-11-30 — native command bridge and recovery acceptance

- Actual AWS AGY `run_command` is intercepted by an explicitly installed
  workspace PreToolUse hook. Its trusted AWS-side helper consumes one-use,
  expiring command tickets on a private Unix socket. Newline framing is
  consumed before detecting helper disconnect. Mac-side exact approval remains
  mandatory; no approval override. Actual denied preflight followed by approved
  `uname -s`, one Mac RPC, Darwin result and AGY end_turn verified in
  agy-hook-framed.log (AGY_NATIVE_TERMINAL_ROUTING_PASS).
- This is an experimental sync command bridge, not an OS sandbox or universal
  interception guarantee. Installer owns workspace hook lifecycle, must not
  overwrite existing hooks; persistent/async tool routing and missing-hook
  enforcement remain release gates.
- Windows AMD64 real host ran the compiled RemoteFS read probe with SHA-256
  binary verification; metadata, random read, EOF, path escape and read limit
  checks passed. Windows write authority is not enabled. Ubuntu 26.04 x86_64
  real host ran mutation and connector live binaries with matching hashes;
  both returned success. Separate Ubuntu Desktop and Win10 guests are not
  accepted by these host results.
- Root directory inode advisory exclusive lease rejects competing RemoteFS
  writers even across state directories and symlink aliases. Actual independent
  processes on Mac and Linux x86_64: second writer denied, SIGKILL of holder,
  journal reopened (AUTHORITY_LEASE_LIVE_OK). It does not lock arbitrary local
  editors or overlapping subtrees.
- Standard workspace connect now uses Supervisor; failed redial cannot resume
  a closed Connector. No-reconnect remains explicit.
- Local offline `workspace recovery inspect/ack` uses the exclusive lease and
  current observation digest. Immutable acknowledgement records preserve original
  uncertain outcome and never replay it. Actual crash after fsync, changed
  local bytes, stale observation rejection, explicit acknowledgement, duplicate
  rejection, unchanged original bytes and successful new write verified
  (RECOVERY_OPERATOR_LIVE_OK). No automatic quarantine deletion.
- Self-review fallback, scoped commits, no production deployment. Full OS
  sandbox, hook lifecycle integration, arbitrary local writer races, complete
  inotify behavior, audited retention cleanup, guest verification and same-workload
  VS Code Remote SSH comparison remain open. New evidence supersedes earlier
  negative native command/edit and host-platform status above.

### 2026-11-30 — implementation before formal acceptance

Operator stopped the prior 48-hour run after about seven minutes; logs under
`.test-artifacts/remote-workspace-v2/soak-20261130-0441Z/` are retained, and
the inspection automation is paused. This is an operator interruption, not a
completed acceptance run. No replacement soak or formal live test was started.

Implemented in this iteration:
- Explicit native enrollment gate (AIH_ENABLE_NATIVE_WORKSPACE=1), separately
  saved connector identity, native CLI, mount-only mode, and explicit hook
  recovery. Managed hook install never overwrites an existing hook; cleanup
  uses journal-proven identity and version, retaining recovery receipts on
  uncertainty. The CLI requires human one-time approvals.
- Native NTFS handle-based writable authority, volume/file identity and change
  timestamp, no reparse-point traversal, exclusive writer sharing, durable
  mutation journal, retained namespace, reconciliation and explicit opt-in.
  NTFS replacement is two-step with retention, not atomic exchange; actual
  Windows flush/power-loss and timestamp behavior still require acceptance.
- Native CLI structured execution requires a trusted system sandbox launcher
  (sandbox-exec on macOS; bubblewrap on Linux) and denies launch without it.
  Isolated commands have private scratch, reduced environment and no network
  by policy. PTY is deliberately not advertised by this CLI until its
  separate isolation path exists. Existing experimental programmatic API
  remains separate; this is not a guarantee against arbitrary same-UID local
  processes, concurrent filesystem writers, or provider bypass.
- Watch cursor stream CLI, combined event kinds and explicit reset reasons.
  FUSE cache invalidation is not Linux kernel inotify emulation; third-party
  inotify compatibility remains open. No file mutation is fabricated to
  synthesize a notification.

Compilation only; no new live acceptance. Ubuntu Desktop guest login still
requires authorized access. Same-workload VS Code Remote SSH measurements
belong to the deferred acceptance phase. The release gate stays closed:
no assertion of full POSIX parity, universal writer serialization, isolated
PTY, lossless cross-OS events, or completed 48-hour stability. Independent
review unavailable in this iteration; scoped source review and compilation
are not security/functional acceptance. No deployment or remote push.

### 2026-11-30 — isolated PTY, reconnect and watcher implementation

Continued development with the operator's soak pause in force. This iteration
adds an explicit `workspace connect --native --isolated-pty` path on macOS and
Linux; it reuses the structured sandbox launcher, discards inherited host
environment, uses private scratch and retains approval, PTY journal and
reconnect lifetime. Linux's separate bubblewrap session prevents relying on
the host controlling terminal; full shell job control is not promised.
Darwin scratch is retained because independently detached descendants may
outlive the launcher. Windows native authority still does not offer command
execution. Sandbox runtime compatibility, descendant lifetime and provider
interception remain unaccepted. No fallback to an unrestricted terminal.
The initial enrollment must include the PTY declaration; a previously
narrower durable grant needs explicit re-enrollment, not privilege widening.

Narrowed Darwin read allowlist from the entire /System hierarchy to system
library/tool paths and check directory identity along host-home/state
ancestors for aliases. This does not solve arbitrary same-user filesystem
races or constitute a complete sandbox security review.

Persist the authenticated session binding before local authority setup;
bounded dial timeout and local capability intersection prevent re-enabling
legacy command/write from an overbroad acceptance. OnReady remains the
only readiness notification. A transport failure before receiving the
first accepted token is still not an idempotent enrollment.

Watcher rebuild opens a fresh native registration set, validates ancestor
directory identity, discards old queued events, and publishes explicit
reset before and after reconstruction. Mount and CLI share a bounded
cursor/event validator. No claim of inotify injection or lossless
cross-platform event delivery. A plain userspace FUSE invalidation does not
synthesize kernel inotify events for independently changed authority files.

Windows preflights exact parent/quarantine directory flush before namespace
mutation; failure denies the mutation instead of introducing an avoidable
uncertain change. This is not proof that directory flush works on each
Windows version. Fixed rename buffer allocation for the native structure.
Offline `workspace recovery audit` lists immutable acknowledgements in
bounded UUID pages under the authority lease, without changing original
outcomes or deleting retained objects. Retention restoration/purge remains
explicitly unimplemented. UUID pagination assumes the offline journal is
not modified between pages.

Build-only validation: darwin/arm64, linux/arm64, windows/amd64 CLI and
affected packages compiled; evidence under
`.test-artifacts/remote-workspace-v2/implementation-20261130-0525Z/`.
Builds use the shared working tree and therefore are not clean-commit
release artifacts. No functional acceptance, soak restart, live VM login,
deployment or comparative benchmark. Independent reviewer unavailable;
documented scoped source review and compilation fallback. No production
service changes. No release claim.

### 2026-11-30 — retained namespace operator lifecycle

Added offline `workspace recovery retained list/inspect/restore/purge/outcome`
on macOS, Linux and Windows. Inventory is bounded; inspection binds original
mutation UUID, recorded object identity and metadata, full current content
SHA-256 (up to 1 GiB), and an explicitly absent restore destination/parent
identity. Directory inspection accepts empty directories only. Unknown or
changed provenance is refused. The full digest is a current observation,
not a historical pre-retention digest.

Restore uses an exclusive rename, never replacing a local file. Purge
requires a separate action UUID, observation digest, bounded note and
explicit confirmation. No automatic eviction or recursive deletion.
Uncertain original mutations can only be restored after reconciliation
and matching provenance, never purged. NTFS uses the pinned deletion handle;
Unix typed unlink requires offline private state without independent writers.
An intent is durable before mutation; uncertain outcomes block write
admission and appear in recovery inspect/ack. Terminal action UUIDs replay
their original result; original mutation records remain intact.
No existing retained data was restored or deleted by this development step.

Build-only validation passed darwin/arm64, linux/arm64 and windows/amd64
CLI in the shared working tree (not a clean-release build). Evidence:
`.test-artifacts/remote-workspace-v2/implementation-20261130-0548Z/retention-build.log`.
Independent reviewer unavailable; scoped source-review and compilation
fallback. No formal functional acceptance, deployment or soak.

### 2026-11-30 — supervisor-owned authority and watch

Write leases, journal state, and poison gate now belong to the supervisor,
not a WebSocket connection. A disconnected session drains its workers and
invalidates write descriptors but cannot release the root writer lease
during redial/backoff. Read and write authority identities must match;
Unix also checks the private state directory's recorded identity. A
replacement authority fails closed rather than accepting a new tree.
This is protection across transport outages, not a permanent binding across
process death and arbitrary state-directory substitution.

Native Watch survives reconnect with the same generation and bounded
event ring. The mount keeps its last cursor across transport loss, performs
a whole-cache invalidation once per outage, then consumes available events
or an explicit generation/overflow reset. For cached children whose
remote pathname is confirmed absent, issue FUSE_NOTIFY_DELETE using the
matching child node; fall back to entry/content invalidation. This is the
kernel's limited deletion notification, not complete remote inotify.
No fabricated writes or unconditional rename/create notifications.
See libfuse fuse_lowlevel_notify_delete documentation and inotify(7)
remote-filesystem limitation. No assumption of exactly-once kernel events.

Build-only darwin/arm64, linux/arm64, windows/amd64 CLI compilation passed.
Evidence in `.test-artifacts/remote-workspace-v2/implementation-20261130-0548Z/reconnect-final-build.log`.
Shared-tree compilation and scoped self-review only; no functional
acceptance, independent review, deployment, or soak restart.

### 2026-11-30 — managed persistent terminals and streaming AGY commands

Added authenticated management `workspace pty open/read/input/resize/close`
and an explicit client PTY method, separate from provider-facing Call.
Open requires a caller-provided UUID and exact one-use approval; input reads
bounded bytes from stdin and requires a monotonic sequence. CLI returns
JSON/base64 and does not replay input or render terminal escapes. Reconnect
uses the original terminal UUID and last acknowledged byte offset; the
authority supervisor must still be alive. Explicit close and absolute
lifetime remain in force. Plain terminal frames now carry absolute byte
offsets, including initial buffer replay. Gaps and unexpected subscription
termination are observable rather than silently treated as complete output;
a failed subscription terminates the session. Natural exit cancels its
lifetime timer. Retention is measured from exit, not launch.

Native AGY run_command now rewrites to the matching helper's run-stream
subcommand, still using a one-use ticket and separate exact Mac approval.
The helper receives bounded newline-framed byte output (stdout/stderr
separately), loss flag and terminal exit status. A final exit frame is
required; broken streams cannot return success. Stream lifetime <=30 min,
total output <=16 MiB, each frame <=512 KiB, source output limits still apply.
Legacy run subcommand retained. Rebuild/deploy the helper together with the
Hub. MacTerminalHost retries only the same journaled request UUID or same
job cursor/interrupt for bounded transient transport failures. Never
automatically retries human approval. This does not guarantee launch recovery
if the initial durable intent itself is unresolved, or if an entire
stream helper dies. AGY RunPersistent/RequestedTerminalID remains explicitly
denied until the provider's interactive terminal contract is integrated;
management PTY is not equivalent to AGY native persistent terminal routing.
The hook remains provider-controlled, not an OS execution boundary.

Build-only CLI passed darwin/arm64, linux/arm64 and windows/amd64;
Linux ARM64 command helper compiled. Logs/hashes:
`.test-artifacts/remote-workspace-v2/implementation-20261130-0603Z/`.
No functional acceptance, soak, deployment or independent review. Scoped
source review and shared-tree compilation fallback; other working-tree
changes are not included in the commits.

### 2026-11-30 — structured job cancellation and runner lifecycle

Native structured jobs use a single-use durable runner.claim marker. A
repeated private runner invocation cannot launch the same spool twice.
Cancellation uses a durable interrupt.request marker, polled by the actual
runner before launch and during execution. No structured interrupt sends a
signal to an unverified PID recovered from disk or fabricates a terminal
status. The runner cancels its own command context and publishes the actual
observed terminal state. If no valid terminal result arrives within the
interrupt RPC budget, the result is unresolved and the marker remains.
Old runners not supporting the marker also fail closed rather than reporting
success. Legacy nonstructured job interruption is unchanged.

Runner signals now cancel context instead of racing process.Start access.
Detached children are reaped while the connector remains alive. Output
spool short writes/reads fail rather than pad missing data; output sync
errors are surfaced; structured final status is published via synced
temporary file, rename and directory sync. MacTerminalHost validates the
interrupt reply identity and terminal state. This does not prove complete
macOS descendant containment (setsid escape is still possible), nor does it
guarantee a disconnected caller can deliver its cancellation immediately.
The independent absolute command timeout is still mandatory.

Build-only final CLI passed darwin/arm64, linux/arm64, windows/amd64 and
Linux ARM64 bridge; logs and hashes in
`.test-artifacts/remote-workspace-v2/implementation-20261130-0603Z/lifecycle-final-build.log`.
Initial build failure (unused import) preserved in lifecycle-build.log and
fixed before the successful final compilation. Scoped self-review only;
no independent review, runtime acceptance, deployment or soak.

### 2026-11-30 — persistent authority binding and overlap exclusion

A new journal instance UUID is created transactionally (including existing
version-1 journal migration). A create-only root marker binds the exact
workspace/root, private state directory, database object/instance and
retained namespace identities. Darwin and Linux use a root xattr;
NTFS uses a private protocol-inaccessible named data stream whose file ID
must match the pinned directory. The marker contains digests, not
credentials or absolute state paths. First opt-in activation establishes
the binding; existing binding requires the original database and retained
directory and rejects substitution. Admission validates the marker and
object identities. Root/state must share a volume. A binding/scope conflict
terminates redial rather than looping. No automatic unbind, new journal
fallback, or removal of existing metadata. Initial migration must use the
original state directory: a legacy unmarked authority cannot prove which
historical state was correct. Do not use an older writer after migration.

Unix locks root exclusively and its ancestors shared, top-down and
nonblocking, with live ancestry identity validation. Sibling roots can
coexist, overlapping active parent/child roots cannot. Windows currently
uses a conservative volume-wide native-writer named mutex plus the legacy
root mutex: disjoint native authorities on one NTFS volume serialize too.
These are cooperating-process leases, not exclusion of arbitrary local
editors. Binding is exact-root, not a durable registry of every offline
descendant authority. Same-UID privileged metadata removal, restored
filesystem snapshots and in-place DB tampering are outside this guarantee.
A failed partial first marker installation is fail-closed; manual audited
migration/repair has not yet been exposed.

Strict directory/DB durability remains required (including NTFS directory
flush, which needs actual runtime acceptance). References: Microsoft
File Streams and CreateFile documentation. No claim of NTFS atomic
exchange. Build-only CLI darwin/arm64, linux/arm64, windows/amd64 passed
in shared tree, evidence
`.test-artifacts/remote-workspace-v2/implementation-20261130-0711Z/binding-final-build.log`.
No actual workspace markers installed, no functional tests, no deployment
or soak restart. Independent reviewer unavailable; scoped self-review and
compilation fallback recorded.

### 2026-11-30 — NTFS replacement phase evidence

Added a bounded append-only namespace_phases table, recording four ordered
observations for NTFS replacement: retain_started, retained,
publish_started, published. Only an active rename intent can append the
next phase; acknowledged or terminal operations cannot. SQLite FULL
synchronous commit precedes the next namespace side effect. The final
publication observation additionally verifies the source identity and
metadata and the retained original object. A cancellation or conflict
after retention remains unresolved; neither a started marker nor a
completed observation automatically authorizes replay or rollback.
Nonreplacement rename still uses no-replace publication.
The original transaction intent and final outcome remain authoritative.

Offline `workspace recovery phases --root DIR --state-dir DIR
--workspace-id ID --operation-id UUID` returns both the original outcome
and phase records, including for completed operations. Pending recovery
observations now include the phase ledger in the evidence digest.
No POSIX atomic exchange or linearizable compare-and-swap is claimed:
the two NTFS namespace moves can be externally visible between phases.
The old object stays pinned/retained and a competing destination is never
overwritten by the publication call. Directory flush support remains a
strict runtime release gate; no fallback reports a failed flush as success.

Build-only CLI darwin/arm64, linux/arm64, windows/amd64 passed; hashes and
log at `.test-artifacts/remote-workspace-v2/implementation-20261130-0711Z/namespace-build.log`.
Scoped source review and compilation fallback, no independent reviewer.
No functional acceptance, marker installation, production deployment,
or soak restart.

### 2026-11-30 — NTFS hierarchical writer lease

Replace the conservative same-volume exclusive native-writer admission
with identity-based ancestor shared/root exclusive admission. Canonical
volume GUID paths are resolved from the pinned root handle, including
DOS alias normalization. A bounded, thread-affine Windows named mutex
serializes each directory's admission; named event handles act solely as
kernel reference-counted reader/writer existence markers. They are never
signalled and are not semaphore counts. A crashed process releases its
handles. Ancestor directory handles are pinned, and path identities
are revalidated. Access denied, unexpected objects or identity changes
fail closed. Disjoint roots on one volume may now coexist in code.

Keep the legacy exact-root mutex and detect an active prior-generation
volume mutex on admission and subsequent authority checks. Mixed-version
writers are NOT supported: stop all old writers before activation and
do not restart old binaries. An old binary cannot be retroactively
made aware of the new hierarchy. This is a cooperating-writer protocol,
not an exclusion mechanism for arbitrary Windows applications.
No runtime acceptance yet, including volume-root access and multi-user
object DACL behavior. Build-only CLI passed three target platforms,
with final Windows rebuild logged in
`.test-artifacts/remote-workspace-v2/implementation-20261130-0722Z/`.
Independent review unavailable; scoped self-review/compilation fallback.

### 2026-11-30 — AGY new persistent task over isolated PTY

The documented AGY PreToolUse run_command contract supports RunPersistent
and RequestedTerminalID; manage_task supports list/status/kill/send_input
(https://antigravity.google/docs/hooks). Add explicit native --agent-pty
and route a NEW RunPersistent command to the matched helper run-pty
subcommand. Keep the provider's local task-manager identity and bridge the
running helper's stdio to an authority-owned PTY. Never forward provider
terminal IDs as authority UUIDs; RequestedTerminalID reuse remains denied.
An isolated-open RPC distinct from the legacy open operation is mandatory,
so an older server/connector cannot silently ignore a new boolean and open
an unrestricted terminal. The one-use Mac approval covers exact argv, PTY
size, launch UUID and lifetime; subsequent terminal input is authorized for
that bounded lifetime, not a separate command approval. No fallback.

Bounded bidirectional framed bytes, exact input sequence and output cursor,
local terminal raw mode and SIGWINCH, 30 minute maximum lifetime and 16 MiB
maximum streamed output. Unknown or incomplete output/input fails closed;
same UUID/cursor/sequence used for bounded transient reconnect, not a new
terminal. Provider task stop/disconnect closes the helper and initiates
exact remote UUID cleanup. A helper restart or authority process restart
does not resume the terminal. No claim that provider reuses the same
persistent shell after the original program exits; no runtime acceptance
of provider task-manager behavior yet.

The plain PTY service now offers KillConfirmed, waiting for actual
direct-child Wait rather than relying on a synthetic exit broadcast.
Unconfirmed termination remains unresolved. macOS independently detached
descendants remain a containment gap. Legacy terminal service callers
retain existing Kill semantics. Build-only CLI darwin/arm64, linux/arm64,
windows/amd64 and Linux ARM64 helper passed; hashes and logs in
`.test-artifacts/remote-workspace-v2/implementation-20261130-0722Z/persistent-pty-final-build.log`.
Scoped source review and compilation fallback; no independent review,
production activation, functional tests or soak.

### 2026-11-30 — strict AWS native agent launch profile

Add explicit `workspace native --agent-isolation --agent-egress-hosts
HOST1,HOST2` (requires managed bridge and the usual explicit approval).
Separate Bubblewrap user/PID/network/IPC/UTS namespaces, disable nested
user namespaces, drop capabilities, private /tmp and /run, minimal
read-only system libraries/certificates, exact agent/helper binaries,
only the dedicated authorized account projection and the native Mac mount
writable. The managed .agents directory and bridge socket directory are
read-only in the namespace. No whole host home, /usr/bin, management
credentials or ambient provider/proxy environment. Reject nested mounts
and preexisting IPC/device objects in the account projection.
Shell/env names resolve to a static helper gate accepting only the exact
managed hook or one-use bridge invocation; no general shell evaluation.
Landlock EXECUTE allowlist is mandatory, including the agent's trusted
ELF interpreter, and no_new_privs. Failure refuses launch, no silent
fallback. Native agent binaries run in a fresh namespace, not a replica
of the Mac source tree.

Network is not shared with the host. A private loopback relay reaches a
single host-owned Unix socket; the broker accepts only exact explicitly
listed DNS CONNECT destinations on port 443. Resolve absolute names to
public IPv4, reject mixed/nonpublic results, dial the checked IP literal.
Require a bounded TLS ClientHello with exact cleartext SNI, deny ECH and
non-TLS. No TLS interception, no general host TCP port, bounded concurrency
and lifetime. This is a connection-level egress policy, not encrypted
HTTP Host/content DLP; later protocol messages are not interpreted.
References: https://github.com/containers/bubblewrap ,
https://docs.kernel.org/userspace-api/landlock.html .

Strict launch is opt-in pending real provider compatibility. No claim
that every arbitrary in-process interpreter or direct dynamic-loader
invocation can be made to obey a provider hook: AGY itself and the system
loader are trusted code, and the mounted workspace remains writable for
native edits. The ordinary provider shell tool is gated; the private
namespace confines local execution to its granted surface. A malicious
same-host administrator or local authority user is not isolated by this
profile. Runtime gates include AWS userns/AppArmor, FUSE nested bind,
provider sandbox flags, projected account layout, AGY proxy and TLS
behavior, hook shell invocation, and actual egress denial. No runtime
enablement or fallback on incompatibility.

Build-only CLI darwin/arm64, linux/arm64, windows/amd64 and Linux ARM64
bridge passed; hashes/log:
`.test-artifacts/remote-workspace-v2/implementation-20261130-0722Z/strict-agent-final-build.log`.
Scoped self-review and compilation fallback, independent reviewer not
available. No functional tests, deployment, account changes, or soak.

### Native watch source fidelity (2026-11-30)

Linux authority now reads inotify directly for mutations, retaining the original
mask (including CLOSE_WRITE and ISDIR) and rename cookie. MOVED_FROM and MOVED_TO
are also normalized for existing consumers. Access/open/read events are not
subscribed: they can produce feedback from remote reads and do not establish
mutation consistency. Cookies are correlation hints only within an uninterrupted
source interval; a move across the watched boundary can have only one half.
Directory topology changes, invalid registrations, kernel/ring overflow and
source failure emit reset and require rescan; there is no invented event replay.
macOS and Windows retain fsnotify normalization and explicitly report source
profiles; no Linux-native mask/cookie is fabricated on these platforms.
The additive protocol accepts legacy unlabelled producers. CLI consumers can
require `--require-source linux-inotify-mutation-v1`. This improves authority
event fidelity but does not inject general kernel inotify events into a remote
FUSE mount. Transparent third-party inotify parity is not claimed.

Build-only check: Darwin ARM64, Linux ARM64 and Windows AMD64 CLI compiled.
No runtime test, deployment or soak. Scoped source review (no independent
reviewer available). Build evidence: implementation-20261130-0722Z/native-watch-build.log.

### Explicit offline authority binding migration (2026-11-30)

`aih workspace recovery binding --root DIR --state-dir DIR --workspace-id ID`
acquires the exclusive hierarchical authority lease, observes the root marker,
state/DB/retained identities, existing SQLite scope, instance and operation
counts, and returns an observation SHA-256. Inspection opens SQLite read-only:
no schema upgrade, operation replay, or marker change (SQLite can maintain
WAL/SHM read sidecars). It is an identity/state summary, not a full backup hash.

`aih workspace recovery adopt-binding` takes the same arguments plus
`--observation-sha256 HASH --note NOTE --accept-legacy-binding`. Under the
lease it re-observes the summary, requires matching original scope and
an absent marker, preserves operations, records an adoption intent durably
in the journal, then installs the binding using the existing create-only
and flush barriers. A scoped journal with zero operations and no retained
directory can complete interrupted first initialization. A missing retained
directory with history cannot be recreated by adoption. A present,
mismatching or malformed marker is never overwritten by this command.
Blank new state initializes as before; existing unbound state now requires
explicit adoption. A bound writer checks the read-only journal instance and
object identities before opening the database writable. Unix private journal
objects must also be current-user-owned and regular files single-link.
Stop old writers before migration; restore original state from trusted
backup if binding is mismatched. No unsafe reset/rebind or rollback of history.

Build-only Darwin ARM64/Linux ARM64/Windows AMD64 CLI and Linux ARM64 bridge
passed, hashes in implementation-20261130-0722Z/binding-adoption-final-build.log.
No migration executed against any real workspace, no runtime tests or soak.
Scoped source review and build fallback; independent reviewer unavailable.

### Mode and append write features (2026-11-30)

Write status reports explicit optional features; older peers do not advertise
them, so new mounts reject unsupported operations rather than guessing.
FUSE O_APPEND uses a distinct handle operation. Unix opens O_APPEND and
checks the returned descriptor offset, size and exact appended bytes;
NTFS uses the exclusive write handle and verified pre-write EOF. Both keep
the original intent/outcome journal and reconnect handle/version checks.
Concurrent noncooperating edits or independently opened stale writers can
cause conflict/ambiguity rather than transparent multi-writer append.
Unix chmod changes only ordinary permission bits through a pinned descriptor,
checks inode/version/parent, rejects file hardlink aliases and special mode
bits, and syncs before committing. Path and writable-handle SETATTR are
supported for one mode or size change, not partial combined changes.
Windows does not advertise POSIX chmod; its ACLs are not emulated.
No privileged bits, uid/gid change or timestamp synthesis.
Three platform CLI builds passed (mode-append-build.log); build-only,
no functional/soak test or production activation.

### Relative symlink lifecycle (2026-11-30)

Unix authorities advertise relative-symlink-v1 only. The protocol, FUSE
and authority share one target validator: bounded relative UTF-8, no
absolute path, NUL, backslash or lexically escaping parent traversal;
parent traversal after a named component is rejected. Create, exclusive
rename and quarantine unlink preserve link identity and raw-target digest
without following the target. Retained links can be inspected, restored
to a missing destination with target revalidation, or explicitly purged
using nonrecursive unlink. Directory durability and source/destination
checks precede journal completion. Unsupported symlink overwrite,
hardlink aliases and NTFS reparse-point mutations fail closed. Independent
pathname substitution can still yield ambiguity; this is not atomic CAS.
All three CLI targets and Linux ARM64 bridge compiled; evidence in
implementation-20261130-0722Z/final-build.log. First compilation errors
were fixed; no runtime verification, migration or activation occurred.

### Development closure ledger (2026-11-30, supersedes earlier status summaries)

Completed in code, pending integrated real-machine acceptance: NTFS
hierarchical live-writer leases; explicit legacy binding adoption;
retained recovery and purge; journaled append and Unix chmod; confined
relative symlink lifecycle; Linux native mutation watch metadata;
new AGY persistent-task PTY routing; opt-in strict AWS namespace and
restricted HTTPS egress. Earlier historical descriptions of these as
unimplemented are superseded by the corresponding implementation sections.

Remaining engineering / acceptance gates:

| Gate | Required next implementation or decision | Acceptance criterion |
| --- | --- | --- |
| Per-mount handle ownership | Versioned mount session, lease renewal and explicit close; expiry reaps only that mount's handles, independent of Connector lifetime | Idle descriptors remain valid while lease renewed; crashed mount loses only its own handles; reconnect cannot revive an unproven mutation |
| WAN metadata throughput | Bounded generation/version-aware metadata batches and invalidation; investigate READDIRPLUS deadlock before enabling | No stale offline fallback or full-tree replica; measured latency and request counts on realistic projects |
| Journal growth | Explicit compaction/retention preserving UUID fingerprints, terminal outcomes and audit records; never delete unresolved evidence | Replay after compaction remains idempotent; interrupted compaction does not lose outcome |
| Existing AGY terminal reuse | Establish provider task-ID to authority UUID contract; keep RequestedTerminalID denied until proven | Existing task identity routes to the correct PTY without cross-task access; no synthetic reattachment after authority death |
| Mac local-writer concurrency | Keep conflict-aware, quarantined mode; strict exclusion needs a dedicated authority principal/broker and all local writers participating | Detect and report conflicts without claiming atomic CAS against arbitrary local applications |
| macOS process containment | Stronger supervisor/principal or isolated runtime; no claim that sandbox-exec/process groups contain detached descendants | Cancel/timeout/authority exit eliminates contained workloads; no unrelated host process is killed |
| Event compatibility | Explicit generation/cursor stream for consumers; source-specific events and reset semantics; evaluate integration with actual AGY watcher | No claim that standard FUSE can synthesize all cross-platform kernel inotify events |
| NTFS replacement/ACL/reparse | Preserve staged retention/recovery; investigate equivalent native replacement only under provable ownership; do not emulate POSIX ACLs or link semantics | Real NTFS flush/sharing/recovery evidence; no overwritten competitor or false POSIX equivalence |
| Ubuntu Desktop guest | Authorized access required; prior host tests do not cover the guest | Actual guest run with preserved logs |
| Integrated release | Freeze exact version after outstanding development, then real machine regression and 48h soak; comparable VS Code Remote SSH benchmark | Real logs, recovery outcomes, p50/p95 latency, throughput and resource measurements; no claim of superiority before evidence |

Operator requested development before tests. No formal runtime tests or
48-hour soak in this batch. Build-only checks, scoped source review and
documented fail-closed defaults are not production acceptance. Independent
review unavailable. No deployment, credential changes or forced push.

### 2026-11-30 — lossless offline journal compaction

Added `workspace recovery journal stats|compact|reclaim` with bound offline
authority lease. Compact takes an explicit RFC3339 cutoff, bounded UUID
cursor batch, operator note and format-v2 acceptance. Compress terminal
result/evidence values only when beneficial using a versioned bounded zlib
envelope with original length and SHA-256. All outcome reads transparently
restore the original JSON bytes. UUID, fingerprint, state, original
timestamps, reconciliation and namespace phase evidence are preserved.
Uncertain rows (including acknowledged uncertainty) are never compressed.
Format 2 is committed atomically with the first compressed value; older
writers refuse the changed scope. Batch audit rows record cutoff, cursor
and byte savings. Separate explicit reclaim uses SQLite checkpoint/VACUUM
and verifies root/database identity afterwards. No history deletion or
unbounded-space guarantee: permanent idempotency and audit history have a
nonzero storage cost. Legacy rows without evidence are not selected by
the compactor. Stop old writers before upgrading; ensure sufficient disk
space before VACUUM. No actual project database maintenance performed.

Build-only Darwin ARM64, Linux ARM64, Windows AMD64 passed at
54f0f6ff shared tree; logs/hashes in
`.test-artifacts/remote-workspace-v2/implementation-20261130-0821Z/compact-build.log`.
Scoped self-review and compilation fallback; independent reviewer not
available. No runtime acceptance or soak.

### 2026-11-30 — independent managed mount leases

The native AGY launcher and native mount-only entry now require explicit
versioned mount lease negotiation. Each mount owns a random lease token,
an idempotent allocation request UUID, exact authority identity and
read/write scope. A 45-second authority-side monotonic expiry is renewed
every 10 seconds; at most 16 active leases and 256 descriptors per lease,
in addition to existing global authority limits. The authority reaps
only the retiring lease's read/write descriptors, after its active
requests finish. Cleanup uses tracked handles rather than reopening
paths. Explicit close retires admission immediately and drains operations;
a lost close is covered by expiry. Bare legacy callers cannot access
managed descriptors; existing experimental probe entry points remain
available for legacy compatibility. This is isolation between mounts,
not between clients sharing the same privileged management credential.

On a connector replacement/restart the old lease is invalid. The client
may allocate a new lease only for the exact original root identity.
The explicit lease-expired rejection is emitted before operation dispatch
and is the only lease-related automatic RPC retry. Unknown transport
outcomes still use the durable operation ID lookup and fail-closed
write gate. Old descriptors remain stale until the existing exact
version/identity rebinding logic succeeds. An unreachable authority
does not become an offline replica. A connector generation still owns
the underlying descriptor set; recovery does not imply that a renamed
or unlinked descriptor can be reconstructed after process death.
Managed lease expiry does not cancel already-admitted mutations, and
lost/failed cleanup remains subject to authority descriptor close on
transport teardown. No cross-process lease persistence required.

Build-only Darwin ARM64, Linux ARM64, Windows AMD64 and Linux ARM64
command helper passed at 7270cf3e shared tree. Logs/hashes:
`.test-artifacts/remote-workspace-v2/implementation-20261130-0905Z/mount-lease-final-build.log`.
Scoped self-review and build fallback; no independent reviewer available.
No runtime deployment, real-machine regression or soak.

### 2026-11-30 — Hub readiness and authenticated reconnect

New connectors advertise a versioned readiness handshake. The Hub first
authenticates/claims enrollment, returns the durable identity, and waits
for explicit workspace/session-matched readiness after local authority,
journal, watch, command and PTY initialization. It does not publish the
connection or supersede another session until initialization succeeds.
The Hub rechecks the durable reconnect credential under an admission
mutex shared with the management revocation path. ACK precedes publication
to ensure no RPC can overtake it; a failed publication closes the socket.
The native connector requires a readiness-aware Hub; legacy nonnative
clients retain their previous compatibility path. Session IDs have 128
bits of randomness and no fixed fallback.

Supervisor remembers a successfully persisted authentication result even
if later Dial initialization or ACK fails. Transient retries therefore use
the saved reconnect credential, not the consumed enrollment code.
Persistence failure stops rather than losing the durable identity; binding
and permanent protocol failures remain terminal. This does not recover a
one-time enrollment whose initial acceptance/credential never reached the
client, nor resurrect an old process or in-flight RPC. Existing mount lease,
descriptor version, journal and job-cursor checks remain the recovery
authority after Hub restart. No runtime recovery claim until acceptance.

Build-only Darwin ARM64, Linux ARM64, Windows AMD64 and Linux ARM64 helper
passed at ca2d2261 shared tree. Logs/hashes:
`.test-artifacts/remote-workspace-v2/implementation-20261130-0905Z/hub-readiness-build.log`.
Scoped self-review and compilation fallback; independent review unavailable.
No deployment or runtime/soak tests.

### 2026-11-30 — distinguish unavailable before dispatch from uncertain writes

Hub emits mount_not_dispatched exclusively for pre-send unavailability
(no active connection, pending quota, cancellation before encoding).
After entering Send, connection loss/timeouts never get that code.
Managed mounts retry only explicit predispatch and lease-expired errors,
with bounded ten-second recovery waiting/backoff and the same original
payload. A definitive unsent mutation does not poison the mount; an
uncertain response uses the original UUID outcome query with up to
15 seconds recovery budget. Unknown or unresolved results still close
the write gate; no guessed replay. Existing handle stale recovery retains
its independent identity/version checks. Generic network errors or
proxy failures without the explicit proof are not assumed unsent.

Build-only Darwin ARM64, Linux ARM64, Windows AMD64 and Linux ARM64 helper
passed at c196b64f shared tree. Logs/hashes:
`.test-artifacts/remote-workspace-v2/implementation-20261130-0905Z/hub-predispatch-build.log`.
Scoped self-review and compilation fallback; independent review unavailable.
No runtime, restart, deployment or soak acceptance.

### 2026-11-30 — Windows native ConPTY process-family foundation

Added a distinct native workspace PTY starter; the existing general-purpose
PTY backend remains unchanged. Windows creates a private unnamed Job Object
with KILL_ON_JOB_CLOSE and a 64-process cap, no breakaway flags. CreateProcess
uses STARTUPINFOEX pseudoconsole and creation-time JOB_LIST attributes
together, initially suspended. No process starts without job assignment;
failure refuses launch. On root exit or cancellation, terminate remaining
job members and query ActiveProcesses before reporting family exit.
No PID from disk is signalled. A dedicated output drain avoids the documented
pre-24H2 ClosePseudoConsole pipe deadlock, with bounded buffering and explicit
incomplete transcript on overflow. A family-proof failure is carried through
terminalsession exit/replay and KillConfirmed as termination_unconfirmed,
not normal exit. Output loss is separately output_incomplete.

Job objects are lifetime/resource containment, not file, credential, token
or network isolation. Windows native remote command and PTY capability
remain disabled by Connector/CLI admission pending a separate enforceable
Windows authority sandbox. The new backend is selected by native PTY plane
when admitted; this commit does not enable an unrestricted execution path.
Windows 10 1809+ ConPTY and compatible nested jobs required. The real Win10
guest and Windows host still need actual CreateProcess, console drain,
descendant cleanup, cancellation and crash verification. No arbitrary
same-user/administrator security claim or universal cross-process sandbox.

Microsoft references:
https://learn.microsoft.com/en-us/windows/win32/api/processthreadsapi/nf-processthreadsapi-updateprocthreadattribute
https://learn.microsoft.com/en-us/windows/console/closepseudoconsole
https://learn.microsoft.com/en-us/windows/win32/procthread/job-objects

Build-only Windows AMD64, Darwin ARM64, Linux ARM64 and Linux ARM64 helper
passed at shared tree 5849426d; evidence:
`.test-artifacts/remote-workspace-v2/implementation-20261130-0919Z/native-windows-pty-final-build.log`.
Scoped self-review and compilation fallback; independent review unavailable.
No runtime tests, production activation or soak.

### 2026-11-30 — managed WAN lookup coalescing

Managed mount lease advertises lookupBatch; new read-only batch operation
accepts at most 64 path/identity requests and 128 KiB encoded payload.
Each item executes the existing authority lookup and gets its own typed
metadata or error. No filesystem snapshot or atomic multi-item view is
claimed. The client collects concurrent lookup requests for up to 2 ms,
deduplicates identical overlapping requests in each flush, and uses two
bounded workers (256 admission slots, two queued batches). Queue saturation
falls back to fresh single lookups; old peer explicit refusal disables the
batch feature for the lease. Canceled callers cannot receive a late result.
No completed result cache or negative cache, no offline data fallback,
no kernel TTL change and no READDIRPLUS enablement. Mutation and descriptor
recovery paths still check exact authority identity/version.

Native CLI emits a final JSON diagnostic counter sample on stderr for
lookup RPC attempts, logical batches/items, duplicate coalescing, batch
failures and watch events/reset/invalidation/deletion/failure counts.
Counters are not a throughput benchmark. Future acceptance must compare
actual WAN RPC counts and latency and investigate single-threaded directory
walks separately. No new measured performance claim.

Build-only Windows AMD64, Darwin ARM64, Linux ARM64 and Linux ARM64 helper
passed at shared tree fdaf93cd; evidence:
`.test-artifacts/remote-workspace-v2/implementation-20261130-0919Z/lookup-batch-final-build.log`.
Scoped self-review and compilation fallback; independent review unavailable.
No runtime tests, deployment or soak.

### 2026-11-30 — authority-verified conditional read cache

Managed leases negotiate conditionalRead. An in-memory LRU holds at most
16 MiB of returned data and 256 exact read ranges (minimum cached payload
4 KiB), keyed by lease, descriptor, offset and requested length. Entries
are immutable, never written to disk or used as a replica. Every candidate
hit still requires a live authority RPC and the normal pinned descriptor
read with its existing before/after metadata checks. The authority hashes
the actual returned bytes and returns unchanged only on equality of
SHA-256, returned length, ordinary metadata and EOF. The client verifies
the exact proof and lease before copying bytes. Changed results include
full data and digest; malformed responses or transport failure do not
return cached bytes. Explicit unsupported-operation responses fall back
to fresh ordinary reads. Descriptor release, lease retirement and mount
close clear matching data. Watch notifications are not a consistency
prerequisite: no TTL-based stale content, no offline fallback, no mirror.
This reduces repeated network payload, not round trips or authority disk
reads; hashing, buffer copying and miss costs require real benchmarking.
New counters report verified hits/misses, raw payload bytes avoided
(not total wire bytes), and failures. Current read consistency is still
bounded by the underlying authority's version checks, not atomic snapshots.

Build-only Windows AMD64, Darwin ARM64, Linux ARM64 and Linux ARM64 helper
passed at shared tree 94b01378. Evidence:
`.test-artifacts/remote-workspace-v2/implementation-20261130-0937Z/conditional-read-build.log`.
Scoped self-review and compile only; independent reviewer unavailable.
No runtime test, deployment, soak or measured performance claim.

### 2026-11-30 — recover first native enrollment acceptance

New native CLI enrollments persist a create-only, private receipt in the
authority state directory BEFORE any network claim. It binds profile,
endpoint, canonical root, authority root identity, state path, hash of
the original code and a new random 256-bit reconnect secret. The code
itself is not persisted. Unix uses same-directory exclusive link
publication, removes the temporary link and fsyncs file and directory.
Windows uses a no-replace MoveFileEx WRITE_THROUGH publication and file
flush; this is not a proof of equivalent NTFS directory durability.
Existing invalid or conflicting receipts fail closed; do not replace them.
An interrupted publish leaving a multiply linked receipt requires offline
inspection. Existing bound state without its original identity does not
silently re-enroll. Existing saved legacy sessions retain normal reconnect.

A distinct hello.enroll.v2 envelope causes old Hubs to reject before
consuming the enrollment code. The native grant is mandatory. Hub stores
only the client secret hash and original code hash in the workspace record.
The same code plus exact proposed secret can replay the original claim;
the consumed code alone cannot claim again. A token-only recovery hello
finds only a previously claimed recoverable workspace, including after
the old enrollment row is pruned. Root label, platform, original grant
and revocation are checked. No new workspace is created by recovery.
If the initial claim never reached Hub, recovery requires the original
code. Scope mismatch or revocation fails closed. Supervisor retries the
same proposal on transient loss until authenticated identity is saved,
then switches to ordinary ready-handshake reconnect. No grant expansion,
token logging or remote deployment. The receipt remains private as a
fallback if the shared session index is lost; it is not a second grant.
Existing sessions created without this protocol are not retroactively
recoverable by this mechanism.

### AGY terminal reuse contract investigation

Read-only inspection of the installed AWS AGY binary (ARM64, BuildID
c54f06c27aa7c01970abc82774a46123) confirmed that RequestedTerminalID
means reusing the same persistent shell and sharing variables, not
opening a replacement PTY. Its embedded PostToolUse contract correlates
toolCall.id with PreToolUse but does not provide a documented TerminalID
in the result. Current run-pty helper runs sh -c and cannot retain shell
state after that command exits. Do not map provider IDs to guessed PTY
UUIDs or enable arbitrary command injection into a running program.
Remaining design: verified provider terminal identity, persistent
authority shell with serialized exact command approval and completion
boundaries, task lifecycle and exit ownership. Until this contract is
proven, RequestedTerminalID remains explicitly denied. No new AGY run,
hook or terminal launch was performed in this investigation.

Build-only Windows AMD64, Darwin ARM64, Linux ARM64 and Linux ARM64 helper
passed at shared tree e7c6d077. Evidence:
`.test-artifacts/remote-workspace-v2/implementation-20261130-0937Z/enrollment-recovery-build.log`.
Scoped self-review and compile only; independent review unavailable.
No actual enrollment, credential change, deployment, runtime or soak test.

### 2026-11-30 — provider/harness-neutral workspace composition

Product scope clarification: AGY is one adapter, not the architecture
or definition of completion. The workspace authority and native mount
are independent of provider, model, account, inference protocol and
agent process. Extract a leaf terminal contract
`internal/contracts/workspaceexec` (spec/output/exit/host); existing ACP
names are aliases. `AuthorityTerminalHost` owns structured execution,
approval and scoped job state, with explicit `TargetAuthority` and
marked path indices for new harness consumers. Preserve legacy
`MacTerminalHost` and `PrepareMac` compatibility entry points. An
explicit local target must never be silently routed to an authority.
No new operating-system capability is granted by renaming.

`OpenNativeWorkspace` owns the recovering FUSE mount, authority command
host, watch counters and mount liveness context without selecting or
starting any provider. A trusted harness supervisor must stop its
agent, then close this workspace; unmount signals its context.
`StartNativeACP` is now a consumer of this composition, retaining AGY
account and hook logic at its adapter boundary. New harnesses can use
the shared host directly without importing AGY types. The AGY hook
adapter itself remains AGY-specific; no claim of automatic compatibility
with all agent binaries. Existing platform safety gates still apply.

Build-only Windows AMD64, Darwin ARM64, Linux ARM64 and Linux ARM64
command helper passed at shared tree 0a516169. Evidence:
`.test-artifacts/remote-workspace-v2/implementation-20261130-0949Z/provider-neutral-build.log`.
Scoped self-review and compilation fallback; independent review unavailable.
No runtime test, production activation or soak.

### 2026-11-30 — provider-neutral interactive terminal host

The common workspaceexec contract now includes InteractiveTerminal,
PTYSize and PTYFrame. AuthorityPTYHost opens explicitly isolated
authority terminals, with exact structured argv approval shared with
the normal command host. NativeWorkspace optionally owns the host;
the existing AGY persistent-task adapter consumes the same interface.
New harnesses need neither AGY hook tickets nor provider terminal IDs
to open and operate an owned authority terminal.

Each returned session owns its remote launch UUID, output cursor,
serialized input sequence, resize ordering and close state. The host
limits ownership to four sessions, including unresolved launches.
Read validates cursor and reports incomplete output; dropped output
or uncertain input prevents subsequent interaction. An uncertain
open retains the exact original identity for bounded close and later
cleanup. Explicit prelaunch rejection frees the allocation. No raw
management transport or arbitrary remote ID is exposed through the
session contract. Context cancellation fences further interaction,
and Close reports unconfirmed termination instead of asserting success.
Failed close remains tracked for a subsequent cleanup attempt while
the host lives. Approval callbacks must honor cancellation. Existing
authority time limits still apply; authority death is not reattachment
and no generic persistent-shell or provider TerminalID claim is made.

Initial build passed; scoped source review caught a false-negative
maybe-launched branch, fixed before final build and commit. Final
Windows AMD64, Darwin ARM64, Linux ARM64 CLI and Linux ARM64 command
helper compiled at shared tree d88e8048. Evidence:
`.test-artifacts/remote-workspace-v2/implementation-20261130-0949Z/authority-pty-final-build.log`.
Independent reviewer unavailable; documented self-review/build fallback.
No runtime tests, deployment or soak. Windows execution sandbox and
platform-specific process containment remain separate gates.

### 2026-11-30 — native multi-harness admission and lifecycle

Added a trusted, explicit HarnessRegistry with immutable copied manifests,
unique harness IDs, protocol names and required feature sets. Native mount
and watch are mandatory for this recovering writable mode. Structured exec
and isolated PTY are optional; PTY depends on exec and approval. Unknown
features, duplicate registrations and unregistered harnesses fail closed.
InspectAuthority projects the current admitted Connector capabilities
from authenticated management inventory, not an offline enrollment grant.
Admission checks every operation required by the manifest before mounting,
then invokes the adapter's read-only preflight. This is a live capability
snapshot, not proof of sandbox functionality or a durable permission grant;
the Hub and authority continue to authorize each RPC. No automatic
fallback to local execution, mirror or wider capability. Files-only
adapters receive no terminal or PTY host.

ManagedHarness owns one adapter handle plus NativeWorkspace, signals
cancellation on unmount, closes the adapter before the workspace, joins
startup/cleanup errors, and retains explicit Close. The existing AGY ACP
launch now uses the actual registry, preserving its compatibility session
and bridge counters. AGY account-home and mount must not overlap in either
direction; check before mounting and again during adapter startup.
No claim that Codex, Claude or external harnesses have been integrated:
register each actual adapter and negotiate its concrete feature set.
No platform capability or provider credential scope was widened.

First Linux build detected the legacy CommandBridgeStats field reference;
fixed before final build. Windows AMD64, Darwin ARM64, Linux ARM64 and
Linux ARM64 helper final build passed at shared tree 4eb8b2b7.
Evidence: `.test-artifacts/remote-workspace-v2/implementation-20261130-1016Z/harness-registry-final-build.log`.
Scoped self-review/build fallback, independent reviewer unavailable.
No actual launch, credential change, deployment, functional tests or soak.

### 2026-11-30 — acknowledged multi-harness watch subscriptions

NativeWorkspace.SubscribeWatch exposes an independent consumer cursor
on the same managed, root-bound mount lease as FUSE. A narrow watch
endpoint, not the management client, is exposed. Limit eight subscriptions
per workspace instance and one unacknowledged bounded result per subscriber.
The caller may save a non-secret checkpoint containing workspace ID,
exact authority root identity, source, generation and acknowledged
sequence. Reject checkpoints scoped to a different root or required
source. Each Next validates the protocol cursor and source; a source
change without reset is rejected. Repeated Next before acknowledgement
redelivers an immutable copy of the same result. Acknowledge checks the
opaque receipt against the exact pending delivery and requires explicit
reset handling before advancing a reset cursor. No prefetch queue,
implicit cursor advancement, stale data fallback or synthetic inotify.
On transport failure the cursor stays unchanged; a later Next resumes
the acknowledged cursor, subject to the authority's bounded ring/reset
semantics and the managed lease's normal recovery. Cancellation closes
polling and releases the subscription slot. This is an at-least-once
consumer API, not a lossless audit log; a caller must persist its
checkpoint after applying changes and handle duplicate deliveries.
The FUSE invalidation loop and existing workspace watch CLI retain their
behavior; individual harness integrations must explicitly consume this
new API. No claim of complete native kernel event synthesis.

Windows AMD64, Darwin ARM64, Linux ARM64 and Linux ARM64 helper
compiled at shared tree 0cbd0557. Evidence:
`.test-artifacts/remote-workspace-v2/implementation-20261130-1016Z/watch-subscription-build.log`.
Scoped source review/build fallback; independent reviewer unavailable.
No deployment, runtime tests or soak.

### 2026-11-30 — structured launch ownership and cancellation fencing

Structured jobs now use the complete canonical launch UUID in the spool
identity (legacy 18-hex IDs still load). The private metadata carries
LaunchID. The common AuthorityTerminalHost reserves ownership before
dispatch, includes unresolved starts in the quota and attempts bounded
cleanup by the original fingerprint rather than reissuing Start.
CancelLaunch serializes with Start and checks the exact durable journal
fingerprint, ignoring the one-use approval field. If absent, it creates
a rejected journal record before acknowledging cancellation; delayed
Start of that UUID is then refused. If admitted, it checks the full
launch ID against journal evidence and spool metadata, and uses the
existing structured runner cancellation marker and confirmed terminal
status. No stale PID or historical prefix is used to cancel an uncertain
launch. If the journal is unavailable, another unresolved intent
blocks admission, the spool is absent, or termination is not proven,
return unresolved. Host Close retries the retained pending requests.
Existing acknowledged legacy jobs remain compatible; an older authority
may refuse the new cancellation operation and cannot prove uncertain
launch cancellation. A lost job observation is not a termination proof.
A host process crash still loses its in-memory pending map; durable
harness-side ownership/recovery remains a separate work item.
No actual jobs launched or interrupted.

Build-only Windows AMD64, Darwin ARM64, Linux ARM64 and Linux ARM64 helper
passed at shared tree c616027e. Evidence:
`.test-artifacts/remote-workspace-v2/implementation-20261130-1026Z/exec-launch-cancel-build.log`.
Scoped source review and build fallback; independent review unavailable.
No runtime tests, deployment or soak.

### 2026-11-30 — Pi native harness adapter (second real protocol)

Register a Pi adapter using the common HarnessRegistry, managed mount and
authority terminal host. The Linux CLI accepts `workspace native --harness
pi --pi PATH --provider ID --model ID --account-home DIR --server PROFILE
--workspace-id ID --mount DIR --ack-experimental`. The operator supplies
an installed Pi executable and dedicated, already authorized Pi profile.
The model provider is independently selected; this is not the AGY provider
and does not automatically project an AIH Gateway credential. Existing AGY
CLI remains the default; Pi rejects incompatible AGY-only flags.

Pi runs in documented JSONL RPC mode with no persistent session. The host
does not send a prompt until an explicit extension-ready receipt and an
idle get_state response with the requested provider/model are verified.
The extension is embedded and materialized outside the mount into a private
temporary bridge directory, never added to the project or account hooks.
Disables extension discovery, MCP, skills, prompt templates, themes; initial
built-in tool selection excludes Bash. The managed extension registers
Pi's actual createBashToolDefinition with BashOperations.exec, disables
session environment forwarding and verifies the override/active tools.
Native read/edit/write use the authority FUSE mount; tool path preflight
rejects lexical/resolved escapes and dangling symlinks. This is an
application-level policy, not an atomic path lock or OS sandbox.
The user_bash hook uses the same authority backend. Unknown tools are
denied. The adapter is RPC-only, not a complete Pi TUI integration.

The separate direct shell bridge mode accepts only bounded Bash stream
requests through the existing private same-UID Unix socket, without
management credentials, AGY hooks or tickets. It maps the explicit cwd
to authority, rejects embedded agent-host mount paths, invokes structured
bash -c argv under exact human approval, streams bounded output and
requires a final frame. Cancellation closes the socket and invokes
owned-job cleanup; no local shell fallback. No full process-family
containment claim; current same-UID bridge is not a sandbox.

Pi RPC correlates request IDs, accepts only a started prompt, and waits
for agent_settled plus successful assistant stop, not merely agent_end.
Malformed, uncertain, interrupted or unsupported UI interactions stop
the session without automatic replay. Session/process persistence, TUI,
external harness integration, Pi strict sandbox and production tests
remain open. No actual Pi session or account mutation was performed.

API evidence: installed Mac @earendil-works/pi-coding-agent 1.4.0
declarations and https://docs.pi.dev/latest/extensions ,
https://docs.pi.dev/latest/cli , https://docs.pi.dev/latest/rpc .
The AWS PATH checks did not find Pi; an installed compatible executable
and authorized profile are needed there for eventual real acceptance.
Node 26.13.1 syntax check and TypeScript 5.4.5 strict noEmit against the
actual installed Pi declarations passed. Go final Windows AMD64, Darwin
ARM64, Linux ARM64 and Linux ARM64 helper built at shared tree 7ec93191.
Evidence: `.test-artifacts/remote-workspace-v2/implementation-20261130-1026Z/
pi-extension-typecheck.log` and `pi-adapter-typed-final-build.log`.
Scoped source review/build fallback; independent reviewer unavailable.
No runtime testing, deployment, account changes or soak.

### 2026-11-30 — durable harness-side structured-job ownership

The native Linux harness CLI now uses a private existing --state-dir
for both AGY and Pi structured command ownership. Pi additionally
requires this flag. A separate exclusive flock protects native-exec
state; the directory must be outside both the mount and account
projection. Scope binds workspace ID, connector ID, authority root
identity and the durable execution journal instance. A non-mutating
inspection RPC verifies the authority journal against the actual
mount before any command is launched. Owned starts and cancellation
use distinct versioned RPCs, not a fallback to the historical launch
operation. This prevents older authorities from accepting a launch
without the journal-identity contract. A replacement journal cannot
confirm or cancel a launch recorded against another journal instance.

Before dispatch, record the exact structured request with its UUID
and journal identity in an exclusive 0600 file, fsync file and
directory. Do not persist the one-use approval ID or management
credentials. The exact argv is necessary for the cancellation
fingerprint and may contain sensitive user-supplied text; this state
must be treated as private sensitive data, not diagnostic logs.
Retain ambiguous or failed-to-publish receipts, and stop further
admission on ownership storage failure. At most 16 tracked launches.
Normal release of an owned job requires confirmed termination via
the exact journal-bound cancellation request, then removal and
directory fsync. Do not treat a lost observation as proof.

Default startup refuses unresolved ownership records. An operator
who has stopped the prior harness may explicitly add --recover-jobs
to the native launch command; cancellation is performed against the
exact stored requests before starting the new harness. An incomplete
or invalid record, unavailable journal, mismatched scope or
unconfirmed termination blocks startup and preserves remaining records.
No command replay or automatic replacement execution. Recovery is
cancellation, not reattachment to a running job, and covers structured
commands only; durable PTY ownership and detached process-family
containment remain separate tasks. Legacy direct embedding APIs
without ExecStateDir retain their in-memory mode. Same-UID private
state is not an adversarial OS sandbox. No live recovery was executed.

Final Windows AMD64, Darwin ARM64, Linux ARM64 and Linux ARM64 helper
build passed at shared tree ef03cea8. Evidence:
`.test-artifacts/remote-workspace-v2/implementation-20261130-1042Z/exec-ownership-final-build.log`.
Scoped source review and compilation fallback; independent review and
runtime validation remain open. No production deployment or soak.

### 2026-11-30 — journal-bound durable interactive terminal ownership

NativeWorkspace now shares its exclusive private execution-state lock
between structured jobs and isolated PTY ownership. Separate per-launch
receipts bind the workspace, Connector, root identity, PTY Journal
instance, original argv, cwd, duration and terminal dimensions. They
are published and fsynced before any launch RPC, with no approval ID
or terminal input/output persisted. At most four PTY receipts are
admitted. Storage failure blocks new PTY admission; unresolved
receipts survive a failed cleanup. Treat original argv as sensitive.
Legacy embedding without the private state retains its in-memory mode.

The versioned inspect_owned, open_owned and cancel_owned PTY RPCs
require an isolated authority and exact journal binding. The authority
serializes cancellation against launch. If absent, the journal inserts
a rejected launch tombstone and closure seal atomically, even when a
different operation is unresolved. If admitted, only a confirmed direct
process exit for the exact live owned handle permits a termination
seal. Preserve the original launch outcome; an exact closure seal
exempts only the matching owned PTY intent from the unresolved gate.
The seal is written on natural exit, explicit cancellation, confirmed
shutdown and before retention pruning. A failed seal is not proof.
Repeated cancellation returns the durable original closure state.
A closed UUID cannot be relaunched. Subscribe failure retains the
exact handle until termination can be confirmed. Close and input
ordering reject further input after closing; resize is serialized
with input. Cancellation can operate after root path loss.

Default launch refuses previous unresolved PTY receipts even when
the new adapter does not request PTY capability. Explicit --recover-jobs
with isolated PTY capability cleans up exact recorded requests before
starting a new harness; for the current AGY CLI enable --agent-pty.
Unknown or replaced journal, missing live handle without durable seal,
or failed termination proof blocks recovery and retains the record.
This is cleanup, not shell reattachment or replay of terminal input.
Authority death between actual exit and seal commit can still leave
an unresolved receipt. macOS direct-process reaping is not proof of
all detached descendant termination. Existing Windows sandbox gate
remains closed. State is cooperative same-UID protection, not an
adversarial OS boundary. No runtime, process launch, deployment or
soak test was performed.

Final Windows AMD64, Darwin ARM64, Linux ARM64 CLI and Linux ARM64
helper compiled at shared tree b995371b. Evidence:
`.test-artifacts/remote-workspace-v2/implementation-20261130-1102Z/pty-ownership-final-build.log`.
Scoped self-review and compile fallback; independent review unavailable.

### 2026-11-30 — journaled native file timestamp changes

Added typed timestamps-v1 capability and a journaled times mutation
for regular files/directories by path and existing writable file
descriptors. The request distinguishes omitted, explicit nonnegative
Unix nanoseconds and authority-clock NOW. NOW is resolved once for
the pair. Validate the existing identity/version and link count,
pin the descriptor, apply native timestamps, flush, verify the
result and current namespace, then persist the terminal result.
An attempted but unverified update remains ambiguous. No path-based
fallback, no privileged bits or ownership changes, no symlink
timestamp mutation, no exported-root metadata mutation. Combined
size/mode/time requests are still rejected before partial application.
Explicit times before 1970 or beyond signed nanosecond range are
not accepted by this wire format.

Linux uses fd utimensat AT_EMPTY_PATH (requires supporting kernel,
Linux 5.8+) and UTIME_OMIT; NTFS uses SetFileTime with nil for omitted
fields, 100 ns API precision. Both advertise timestamps-partial-v1.
Darwin uses supported futimes with microsecond precision, both
fields explicitly supplied; partial updates are refused rather than
read-modify-writing an omitted timestamp. Requested values are rounded
down to API resolution; actual filesystem precision and sync failures
must be detected, not assumed. Windows directory updates require
a successful native flush preflight. Exact behavior across local
filesystems, NTFS last-access policy and concurrent noncooperative
writers requires runtime validation.

Live mount attributes expose access time plus a known flag; the
content version deliberately excludes both, so reads updating atime
do not create false conflicts or break managed hook ownership.
Unknown atime does not make an otherwise readable NTFS file
unreadable and cannot prove an explicit atime update. The original
mutation fingerprint remains exact; recovery evidence excludes
volatile expected atime and records requested times separately.
Offline inspection of unresolved timestamp changes includes observed
atime when available; this is not a causal proof or automatic replay.
Existing old-peer capability negotiation remains fail-closed.

Windows AMD64, Darwin ARM64, Linux ARM64 and Linux ARM64 command
helper final build passed at shared tree 28c32322. Evidence:
`.test-artifacts/remote-workspace-v2/implementation-20261130-1119Z/timestamps-compat-final-build.log`.
Scoped self-review and compilation fallback; independent reviewer
unavailable. No functional tests, production activation or soak.
NTFS atomic replacement remains a separate open item; its staged
retain/publish transaction is not an atomic exchange.

### 2026-11-30 — Windows native command process-family lifetime

Synchronous connector commands and detached runner commands on Windows
now use a native CreateProcess path rather than exec.Cmd.Start/Wait.
Require an absolute resolved .exe and absolute cwd; the explicit
inheritable handle list contains only stdin NUL and two output pipes.
Create the primary process suspended and assign an unnamed Job Object
at creation with PROC_THREAD_ATTRIBUTE_JOB_LIST, KILL_ON_JOB_CLOSE,
and an active process limit of 64. No breakaway flags. Verify the exact
process handle's job membership before resuming its primary thread.
The runner owns the non-inheritable job handle. No fallback to
uncontained execution on unsupported hosts or assignment failure.

Poll both bounded output streams and the exact process handle. After
normal root exit, timeout, cancellation, or output error, terminate
remaining job members and query ActiveProcesses==0, then confirm the
root handle is signalled. Drain buffered output with bounded EOF
verification; leaked writer handles cannot block indefinitely. Failure
to confirm termination returns unresolved and does not publish a
terminal status. Closing the last job handle requests containment on
runner death but is not by itself durable proof that every process
has exited. The new abstraction preserves the historical Unix direct
child wait boundary; macOS detached descendants remain open.

New Windows background shell jobs use ControlVersion 1, require
private NTFS state/spool directories and a successful native directory
flush preflight, and reuse the single-use runner claim, durable
cancellation marker and runner-only terminal publication. Native
MoveFileEx WRITE_THROUGH without replacement publishes the Windows
terminal status. The terminal reader completes the directory barrier
before treating owned status as durable. Windows terminal proof must
include FamilyConfirmed. Older Windows runner statuses without that
field are not proof; the old runner might ignore a marker, in which
case cancellation remains unresolved. Windows no longer signals a
PID read from disk. No automatic recovery of an unknown old process.
Legacy ACP remains direct-process-only and is outside this change.

Serialize legacy and structured job admission within one manager;
count unresolved structured/versioned spools even when the heartbeat
expires; unreadable or missing metadata is not proof of termination.
Do not prune structured job evidence through the legacy retention
path. Windows unresolved legacy spools are not auto-pruned. This is
conservative and can block new admissions after unresolved launches;
bounded audited offline recovery/retention is still required. Scanning
retained spools is not a scalable long-term indexing solution.

This is process-family lifetime control, NOT restricted-token, file,
credential or network isolation. Legacy commands still run with the
authorized account's token and environment. Broker-mediated processes
outside the Job Object and malicious same-UID code are not contained
by this guarantee. Existing native RemoteExec/RemotePTY Windows
capability gate and sandboxLauncher refusal remain unchanged.
The private directory flush preflight may reject Windows background
jobs on unsupported filesystems/filter drivers; no silent downgrade.
Windows 10/Server 2016+ creation-time job-list API and the actual
ConPTY/job/ACL/durability behavior still require real-host validation.

API references:
https://learn.microsoft.com/en-us/windows/win32/procthread/job-objects
https://learn.microsoft.com/zh-cn/windows/win32/api/processthreadsapi/nf-processthreadsapi-updateprocthreadattribute

Final Windows AMD64, Darwin ARM64, Linux ARM64 and Linux ARM64 helper
build passed at shared tree dc12e7df. Evidence:
`.test-artifacts/remote-workspace-v2/implementation-20261130-1132Z/windows-job-final-build.log`.
Scoped source review and compile fallback; independent reviewer
unavailable. No runtime execution, deployment, functional test or soak.

### 2026-11-30 — durable structured execution closure and pre-admission

Add a separate exec_termination journal table with immutable launch
fingerprint, closure state and recording time. CancelLaunch checks
both the exact original operation and its seal. An absent launch can
be fenced by an atomic rejected tombstone and closure seal even if
another UUID is unresolved; refuse when an orphan spool exists or
absence cannot be established. Preserve the historical rejected
result format for older readers. For admitted launches require the
exact full UUID, matching spool executable/argv/timeout and the
existing runner terminal-status proof before writing a termination
seal. Persist the proof with a bounded detached context if the caller
disconnects after confirmed termination. No command replay or PID
guessing. Repeated cancellation uses the durable seal; Start refuses
closed UUIDs. A seal exempts only its matching structured execution
intent from the unresolved admission gate. A stale Finish ticket
cannot rewrite that sealed outcome. The original launch result,
fingerprint, evidence and state remain unchanged. Binding inspection
and pending reporting account for both PTY and exec seals. Old
databases without seal tables remain inspectable. Older writers
may still block on sealed ambiguous records; do not downgrade.

Move ordinary job quota, private state validation, durability preflight
and conflicting-spool checks before one-use approval consumption
and durable launch intent. Hold the common job admission lock through
journal admission and spawn. Actual post-intent failures remain
ambiguous; the runner must prove termination or operator recovery
is needed. Structured spool publication now uses the platform
directory durability boundary and writable metadata flush.

This proves the same runner termination boundary as prior code,
not complete macOS descendant containment. An authority crash
before sealing, missing/corrupt evidence or a runner that cannot
publish termination still requires offline reconciliation. This
change does not implement audited spool reclamation, persistent
shell reattachment, or a bounded active-job index. No existing
spools were deleted; no Windows sandbox or native capability gate
was relaxed. No command, migration, functional test or soak was run.

Final Windows AMD64, Darwin ARM64, Linux ARM64 and Linux ARM64
helper builds passed on shared tree d139f578. Evidence:
`.test-artifacts/remote-workspace-v2/implementation-20261130-1156Z/exec-seal-orphan-final-build.log`.
Scoped source review/build fallback; independent reviewer unavailable.

### 2026-11-30 — Claude restricted CLI adapter

Register Claude as the third concrete native harness adapter. The
Linux agent-host CLI accepts workspace native --harness claude
--claude PATH --bridge-helper PATH --model ID --account-home DIR
--state-dir DIR --mount DIR --workspace-id ID --server PROFILE
--ack-experimental. Require an existing dedicated authorized private
home and .claude configuration directory; no account credential
copy, ambient token projection, or account mutation was performed.
The account, workspace and private ownership directory must not overlap.
Each prompt is one independent non-persistent stream-json invocation
of the actual Claude CLI, with an explicit UUID, restricted mode,
native Read/Edit/Write/Glob/Grep selection, Bash denied, strict
explicit MCP configuration and no slash commands. No local shell
fallback, no new tool protocol on the authority. The provider model
selector is explicit; the provider's resolved model is observed in
the init event (aliases may differ).

A private per-turn stdio MCP helper exposes one authority shell tool,
mcp__aih_authority__shell. It accepts bounded Bash text, relative
cwd and timeout; invokes the existing same-UID Unix command bridge
and common structured job host, which still requires exact human
approval for every launch. No management credentials in the helper.
The socket remains gated until the host observes a matching Claude
session, cwd, allowed tool inventory and connected MCP server.
MCP supports initialization, list, call, ping and cancellation;
one in-flight call, bounded JSON frames and 256 KiB retained textual
output. Continue draining to final frame, report truncation, invalid
UTF-8 or dropped output explicitly rather than claiming completeness.
Per-turn context cancellation closes the pipe/bridge; invalid or
unconfirmed result stops the adapter without automatic prompt replay.
A final successful result plus process exit is required for success.
Shared streamJob now emits its final completion frame only after
confirmed owned-job release; on failure the receipt remains recoverable.
This strengthens AGY and Pi as well.

This is a restricted CLI plus MCP shell adapter, NOT transparent
replacement of Claude's built-in Bash, a full interactive TUI,
conversation resume, or OS-level security containment. Built-in file
tools use the actual FUSE workspace; Claude restricted mode may
permit access to its own files, and managed policy still applies.
Init stream observation is not a pre-prompt sandbox proof. Unexpected
tools/servers stop the adapter; only the authority shell bridge is
gated before init observation. Same-UID processes are trusted.
No claim that other Claude modes or versions work. The actual Mac
installation reports Claude Code 2.1.332 and its --help advertises
restricted, strict-mcp-config, no-session-persistence and tools flags.
AWS PATH check did not find Claude or Codex. Real compatible
installation and authorized account are prerequisites for acceptance.
Reference: https://code.claude.com/docs/en/cli-reference .
Final Windows AMD64, Darwin ARM64, Linux ARM64 CLI and Linux ARM64
helper compiled at shared tree 219de8d3. Evidence:
`.test-artifacts/remote-workspace-v2/implementation-20261130-1206Z/claude-final-build.log`.
Scoped source review and compile fallback; independent review unavailable.
No inference, deployment, functional test or soak performed.

### 2026-11-30 — Codex native App Server adapter

Register Codex as a fourth concrete native harness. Linux agent-host
entry: workspace native --harness codex --codex PATH --model ID
--account-home DIR --state-dir DIR --mount DIR --workspace-id ID
--server PROFILE --ack-experimental. Requires an existing dedicated
private .codex profile with empty/absent config.toml; selects standard
OpenAI model provider explicitly, no provider/model fallback, ambient
auth token projection, credential copy or account changes. Custom
providers and nonempty provider profiles are not admitted by this
first adapter. A single real App Server stdio process owns one
ephemeral in-memory thread and sequential turns. Not the existing
WebUI shadow-directory remote tool adapter.

Generate the experimental JSON schemas using the installed Mac
Codex CLI 0.172.0 (483 JSON files in the artifact directory).
ThreadStartParams, ThreadStartResponse, TurnStartParams,
DynamicToolSpec, DynamicToolCallParams/Response and notification
fields were inspected from those real generated schemas. Initialize
verifies Linux and exact CODEX_HOME; thread/start requires exact cwd,
provider, model, ephemeral thread, never-approval native policy,
readOnly sandbox, no network permission, explicit empty environments.
Disable built-in shell/unified exec and project document loading;
the native approval policy is never escalation, NOT a bypass of
the separate AuthorityTerminalHost human approval broker.
Unknown server requests or unadmitted item types stop the adapter;
this is protocol policy and observation, not OS containment proof.
No local shell fallback. A turn is admitted by correlated turn/start
and turn identity; bounded event/frame queues, exact request and call
identities, no duplicate calls within a turn. Completion requires
matching successful turn/completed and start response. Unknown or
interrupted submissions cancel the process without replay.

Dynamic tools directly operate on a pinned os.Root of the actual
managed FUSE mount: read_file (UTF-8, 256 KiB, content hash),
list_directory (up to 256 entries with explicit truncation),
create_file (exclusive create), replace_file (exact prior SHA-256
on the pinned writable descriptor, then write/truncate/fsync and
readback verification). File mutations reuse RemoteFS transactions;
they are NOT atomic whole-file replacement, and cannot exclude every
noncooperative concurrent writer. Partial/uncertain mutation or
unknown exclusive-create failure stops the session, never rolls back
or replays blindly. Verify namespace after descriptor close. No
binary-file or large-file editing via these tools; approved authority
commands are available for larger operations. run_command maps relative
cwd to common authority, explicitly uses bash -c, human approval and
durable job ownership. Bound transcript, detect dropped output, require
successful release before returning the terminal result. No MCP helper
or duplicate command transport is needed for Codex dynamic tools.

This is a native App Server protocol adapter, NOT transparent
replacement of all Codex built-ins, TUI or durable conversation
resume. Real provider behavior, empty-environment admission and
native file mutation require eventual real-host validation. Linux
Codex installation and authorized dedicated account remain prerequisites.
No inference, credential inspection, deployment or soak performed.
Windows AMD64, Darwin ARM64, Linux ARM64 CLI and Linux ARM64 helper
builds passed on shared tree e670020c.
Evidence: `.test-artifacts/remote-workspace-v2/implementation-20261130-1359Z/
codex-final-build.log` and generated `schema/`.
Scoped self-review and compilation fallback; independent reviewer
unavailable.

### 2026-11-30 — DSH ACP and shared guarded authority tool plugin

Register DSH as a fifth concrete native harness adapter. Entry:
workspace native --harness dsh --dsh-node PATH --dsh-entry PATH
--model ID --account-home DIR --state-dir DIR --mount DIR
--workspace-id ID --server PROFILE --ack-experimental.
Require the explicit installed @deepseek-ai/dsh lib/bin.js package
entry and version 0.2.1-rc.5, a trusted Node executable and an
existing dedicated private .dsh profile. No automatic installation,
credential linking, account mutation or arbitrary host plugin injection.
The local installed package at /opt/homebrew/lib/node_modules/
@deepseek-ai/dsh was inspected: actual ToolsRuntime.guard/register,
ToolDefinition, ToolRunContext.agent.session.id, ACP session/new
identity and --patch CLI contract. Do not assume later versions work.
The provider selection remains the preconfigured profile's responsibility;
the model option must be advertised through ACP selection.

A launch-owned private Cordis overlay loads the embedded Node plugin,
disables HMR, selects native tools mode, clears configured startup
agents. Register five aih_ authority tools and a global monotonic
execution guard against other tool names. Existing native tools may
still be visible to the model; the guard denies their execution.
Trusted custom profiles and same-UID plugin code are not an OS sandbox.
An ACP handshake alone is not proof of native filesystem/terminal
routing. ACP client-side filesystem and terminal capabilities are
not offered, native ACP approval requests are declined. The authority
tool plugin is the explicit execution path.

Codex and DSH now share authorityToolHost for the actual mounted
filesystem, bounded UTF-8 reads and directory listing, exclusive create,
hash-checked non-atomic replacement, and approved authority shell.
Private Unix socket uses same-UID peer check, per-launch nonce,
bounded JSON frames, one active request, exact session/call identity
and a 4096-call admission cap. Require plugin readiness after guard
and tool registration, then ACP session admission. No dispatch outside
an active prompt or to another session ID; duplicate IDs refused.
Tool results are published before the turn is reported complete.
Disconnect, unconfirmed mutation/termination, invalid completion or
active work at turn end stop the adapter, retain recovery evidence,
and do not replay. The ACP process exit signal cancels the adapter.
Plugin and overlay live outside the real workspace and are removed
only from their launch-owned private temp directory after bridge drain.

The installed DSH ACP profile is the intended experimental first
integration. DSH-TUI is a separate external bundle; this shared
Cordis plugin is the reusable integration seam, not a completed TUI
launcher or verified Web profile integration. The actual profile
composition, model negotiation, inference, guard behavior and remote
tools still require real-host acceptance. Existing native filesystem
and shell service replacement (ctx.fs / ctx.subprocess) and full
OS containment remain distinct future work. No local command fallback.
No automatic resume, deployment, functional test or soak performed.

Public architecture references:
https://github.com/deepseek-ai/deepseek-harness/tree/master/packages/acp/acp
https://github.com/deepseek-ai/deepseek-harness/blob/master/docs/capability-seams.md
https://github.com/deepseek-ai/deepseek-harness/blob/master/packages/core/tools/README.md
The public master branch is not assumed identical to the installed rc.5.

Final Windows AMD64, Darwin ARM64, Linux ARM64 CLI, Linux ARM64 helper
builds and Node syntax check passed on shared tree 2f3e54e3.
Evidence: `.test-artifacts/remote-workspace-v2/implementation-20261130-1411Z/dsh-final-build.log`.
Scoped source review and compilation fallback; independent reviewer
unavailable.

### 2026-11-30 — standalone persistent authority PTY attachment

Add versioned workspace.remote_pty.status.v1, subject to the existing
PTY/RemoteExec/approval/mount capability gates and authority root
validation. The live observation includes exact terminal UUID, authority
journal and root identity, owned/isolated flags, ring floor/end, last
acknowledged input sequence and SHA-256, input uncertainty, closing,
exit and incomplete-output flags. Serialize observation against input,
release per-terminal locks before rechecking the plane's live object.
No terminal launch, new input or termination proof is inferred from
status. A missing terminal is stale; an unknown operation on an old
peer is not silently downgraded. Prevent input sequence wraparound.

Add portable PTYAttachment and PTYCheckpoint abstractions for trusted
controllers. Attach only to the original live owned isolated PTY,
with matching journal/root, acknowledged byte cursor and input digest.
Persist a pending input hash before dispatch; commit the acknowledgement
only on successful RPC or matching later authority observation. If
an input remains pending, explicit RetryPending requires the exact
same bytes and sequence; no automatic replay, no new input while
unresolved. Never persist raw input bytes. The digest remains sensitive
metadata (low-entropy input may be guessable); keep it private.
Output read is separate from AckOutput, which advances the durable
byte cursor only after successful local consumption. Crash between
consumption and cursor commit can redeliver output (at-least-once).
Reject dropped/incomplete output, stale identity or mismatched input
state, rather than guessing a new cursor. Detach is local only.

Expose inspect, status, open-owned and cancel-owned through existing
cross-platform workspace pty management CLI. Owned open/cancel require
the exact original launch arguments, UUID and journal; human approval
remains separate and exact. New Linux CLI controller actions:
attach-init, attach-status, attach-read, attach-input, attach-retry,
attach-resize. Initial attach requires a pristine live owned terminal
and explicit prior journal/root. Each action opens one existing private
local checkpoint directory, verifies the pinned directory identity,
takes an exclusive flock, loads the validated checkpoint and operates
on the existing PTY. The checkpoint is replaced by synced exclusive
temporary file + rename + directory sync; failures preserve evidence.
Common FUSE/NFS/CIFS/SMB filesystem types rejected; use a local durable
filesystem. The standalone directory must not share native execution
ownership state. Linux-only persistent store; other hosts retain
explicit cursor CLI and portable attachment contract. A successful
JSON stdout write is the CLI consumption boundary, not proof that a
downstream pipe consumer committed its own state.

This enables sequential controller processes to reconnect to the
same still-running authority PTY without replaying prompts or commands.
It does not yet integrate this standalone attachment into individual
Harness UIs, transfer existing native-harness launch ownership, or
implement an authority-enforced exclusive attachment lease. Cooperating
controllers must use the same locked directory; do not mix raw manual
input or different controllers. The original isolated terminal timeout
(maximum 30 min), four-terminal quota, 256 KiB retained output and
one-minute post-exit retention remain unchanged. Connector process
restart destroys live PTYs; this is not checkpoint/restore of a
process. Explicit close or exact owned cancellation remains required;
no automatic lifetime extension. Existing native harness recovery
continues to cancel owned terminals rather than automatically adopt.
No production deployment, functional test or soak was performed.

Final Windows AMD64, Darwin ARM64, Linux ARM64 CLI and Linux ARM64
helper builds passed at shared tree 823d26ab. Evidence:
`.test-artifacts/remote-workspace-v2/implementation-20261130-1434Z/pty-attachment-final-build.log`.
Scoped source review and compilation fallback; independent reviewer
unavailable.

### 2026-11-30 — authority-enforced PTY attachment fencing

Add six versioned PTY lease RPCs: acquire, release, status, read, input,
resize. They reuse the existing PTY capability, root and management
authorization gates. Distinct operation names avoid a downgrade to an
old peer that ignores lease fields. Plain status remains a read-only
management observation exposing generation and active flag, not token.
Acquisition requires a live owned isolated terminal, exact journal and
root, random UUIDv4 token, expected current generation and checkpoint.
Compare the byte cursor and last acknowledged input hash (or the exact
pending next hash) while holding the authority admission locks. A
mismatched checkpoint cannot fence the old controller.

One active lease per terminal, fixed 30-second monotonic-clock TTL,
renewed by admitted leased I/O or status. Monotonically increment the
generation on every new grant. An identical acquire retry can recover
its current grant only while active; a stale generation cannot revive
a retired grant. Release is idempotent for the last exact token and
generation, cannot release a newer holder. No force takeover and no
automatic reacquisition. The first successful acquisition permanently
fences legacy read/input/resize/close operations for that live PTY,
including after release or expiry. Legacy sessions never attached
continue their existing behavior. Serialize input/resize and lease
transfer through inputMu; an admitted write may finish beyond the TTL,
but a replacement grant cannot interleave with that write. Revalidate
lease under the output-ring lock at every poll and timeout; already
returned output cannot be revoked. Recheck live plane identity after
acquisition. Explicit exact cancel-owned remains a management
termination path, not a lease-holder operation.

Portable PTYAttachment now requires a confirmed lease before
reconciliation, and uses leased operations exclusively. Linux
attach-* commands acquire under the private local checkpoint lock,
persist pending input before dispatch as before, then release with
a bounded detached context before releasing the local lock. A lost
acquire/release response can leave a grant until TTL expiry; no input
is automatically replayed. Status renews a long-lived attachment;
there is no automatic background heartbeat or reacquire. Detach
alone is local; Release explicitly relinquishes the lease.
No new token or input bytes are persisted to the checkpoint.

This is exclusive I/O fencing among cooperating management controllers,
not a separate security principal or isolation from other holders of
the same privileged management credential. Initial lease acquisition
is an explicit management operation and can fence an unleased
terminal with a matching checkpoint. Do not attach to a terminal
still managed by a native harness; its existing cancellation ownership
is not transferred. Harness lifecycle integration, authorized handoff
and provider terminal-ID mapping remain open. Authority restart
does not preserve the live terminal or its leases. Prior absolute
lifetime, output retention and buffer limits remain unchanged.

Final Windows AMD64, Darwin ARM64, Linux ARM64 CLI and Linux ARM64
helper builds passed on shared tree 149209d6. Evidence:
`.test-artifacts/remote-workspace-v2/implementation-20261130-1444Z/pty-lease-final-build.log`.
Scoped self-review and compilation fallback; independent reviewer
unavailable. No real-host functional validation, deployment or soak.

### 2026-11-30 — managed Harness PTY lease integration

Integrate authority leases into AuthorityPTYHost's actual durable
owned-terminal launch path. Bind the mounted root and PTY journal
from existing ownership admission. Before returning a new owned
terminal, inspect its live identity, require generation zero and
pristine input/output cursor, acquire a fresh random lease and
validate generation one and TTL. No downgrade to unleased operations
on a peer without lease support. Non-owned legacy terminal hosts
retain their historical behavior. All owned Read/Write/Resize use
the versioned leased operations through the existing bounded
transport retries. The common host is independent of provider; the
existing AGY task PTY bridge is a concrete consumer.

A lifetime-bound 8-second heartbeat renews the same lease while
the terminal is idle, with the existing 15-second RPC budget.
Never automatically reacquire a different generation. Invalid
identity, failed renewal, incomplete output or uncertain input
stops that handle; exact original launch ownership remains retained.
Natural exit may be observed while output is still buffered, so
continue allowing output drain when the transcript is complete.
Close cancels heartbeat and waits for its completion within the
caller budget before performing exact owned cancellation and
durable receipt retirement. This is intentionally NOT a transfer
of ownership to the standalone attachment controller. No automatic
adoption of surviving terminals after Harness restart.

Preserve uncertain launch attempts across transport retries: a
later explicit rejection cannot establish that an earlier dispatch
never launched. Do not request another approval when a prior
attempt is unresolved. The original launch receipt is retained
until exact cancellation or reconciliation proves closure.
The interactive command bridge now sends buffered output first,
then confirms terminal closure and ownership release before
sending the final successful completion frame. A failure retains
the receipt and returns explicit incomplete completion.

The current automatic heartbeat is for managed owned terminals
only; standalone attachment still renews on explicit operations.
A lease is not an independent administrative ownership principal:
exact cancellation remains a management path, so an external
controller must not adopt a terminal still owned by a harness.
Durable handoff, provider terminal-ID mapping, persistent
output-consumption checkpoints inside Harness, and restoration
after process restart remain open. No lifetime extension,
security-gate relaxation, deployment, functional test or soak.

Final Windows AMD64, Darwin ARM64, Linux ARM64 CLI and Linux ARM64
helper builds passed at c1575df7 shared tree. Evidence:
`.test-artifacts/remote-workspace-v2/implementation-20261130-1532Z/harness-pty-lease-final-build.log`.
Scoped self-review and compilation fallback; independent reviewer
unavailable.

### 2026-11-30 — explicit committed Pi session persistence

Optional --pi-session-id UUID enables native Pi JSONL; --pi-resume
requires exact prior committed UUID. Default remains ephemeral.
Mac Pi 1.4.0 CLI, RPC declarations and SessionManager source checked.
Use --session-dir/--session-id for new history and exact --session
file on resume. Native first-message lazy file creation is expected.
Private local native-pi-session-UUID directory under existing execution
owner lock, bound to workspace, connector, root, exec journal, mount,
account path, executable path, provider and model. Publish dirty
intent before startup and prompt. Require successful settled turn,
idle exact session/model/file, no pending or active authority jobs,
complete bounded native JSONL, validated header and SHA-256, file
sync and atomic manifest replacement plus directory sync.
Resume checks digest, size and message count, refuses history changes,
dirty or empty history. No prompt replay, imported history or
automatic repair. A close without direct-child exit proof marks dirty.
History may contain sensitive data; directory private and file 0600.
64 MiB total and 8 MiB line limits; O(history size) hash on commit.
Same-UID processes and detached descendants not isolated. Runtime
compaction, durability, abrupt restart and actual Linux Pi behavior
not verified. No inference, deployment, functional test or soak.
Final four builds passed at 7968d709, log:
`.test-artifacts/remote-workspace-v2/implementation-20261130-1549Z/pi-session-final-build.log`.
Previous commit request timed out without execution; recovered by
inspecting unchanged scoped worktree before committing. Scoped
self-review/build fallback; independent review unavailable.

### 2026-11-30 — native committed Codex thread persistence

Optional --codex-session-id UUID creates a native persistent thread;
--codex-resume requires the same controller UUID and previously
committed turn. Default remains ephemeral. Use generated installed
Codex 0.172.0 App Server schemas: thread/start with ephemeral=false
and legacy history, thread/resume with exact native threadId and
excludeTurns, thread/read and thread/turns/list for latest turn.
Resume does not accept dynamicTools or environments overrides;
do not send unsupported fields or infer that they were applied.
Only original adapter-created threads may be resumed. Require
matching model/provider/cwd/sandbox/approval/environment response,
no parent/fork/attached thread, legacy history, and idle state.
No silent fallback to fresh thread, history injection, imported
transcript or automatic prompt replay.

Store private controller manifest under common execution owner
flock, plus profile-local exclusive persistent-controller flock.
Bind workspace, connector, root, exec journal, mount, account,
executable, model, tool definition hash, native thread UUID, native
CLI version and initialize user agent. Verify profile identity and
reject common non-local filesystem types for profile/state.
Publish dirty intent before startup and every turn. Before commit,
require correlated successful completion, no pending or active
authority jobs, exact idle thread/read, latest completed turn from
thread/turns/list, and corresponding successful native task_complete
record in the actual rollout. Check session_meta identity and saved
dynamic tool schemas against current definitions, reject catalog
change records. Validate JSONL boundaries and regular private
single-link file under canonical CODEX_HOME/sessions, sync file
and containing directories, then atomically publish manifest with
exact turn, size and SHA-256. Verify before subsequent turn and
resume. Unknown server request or active turn event at the
persistence boundary stops adapter. No unconfirmed close treated
as safe when direct-child exit was not observed.

Limits: resume is conservative; empty/dirty history, version/tool
changes, unexpected startup history append, unsupported metadata,
different loaded environment or missing durable completion proof
are refused. No migration or dirty-turn reconciliation UI.
64 MiB total / 8 MiB line limit; O(history size) per verification.
Actual persisted metadata shapes, asynchronous rollout flush,
legacy turn listing and loaded environment/tool behavior on
Linux 0.172.0 still require real-host acceptance. Validating saved
tool catalog is not proof of effective model-facing catalog.
Profile lock coordinates cooperating persistent controllers only,
not arbitrary CLI users or same-UID processes; no OS containment
or cross-host profile transfer. No credential copying, inference,
deployment, independent review, functional test or soak.

Protocol references: locally generated 0.172.0 schemas retained at
implementation-20261130-1359Z/schema; public architecture references
https://github.com/openai/codex/blob/main/codex-rs/core/src/session/rollout_reconstruction.rs
and https://github.com/openai/codex/issues/25990 .
Public main is not asserted identical to installed version.

Four builds passed on shared tree b1b521b8. Evidence:
`.test-artifacts/remote-workspace-v2/implementation-20261130-1612Z/codex-session-final-build.log`.
Scoped self-review and compilation fallback.

### 2026-11-30 — native committed Claude session persistence

Optional --claude-session-id UUID creates a native persistent session;
--claude-resume requires the same UUID and a previously committed turn.
Default retains independent ephemeral invocations. The installed Mac
Claude Code 2.1.332 --help confirms --session-id, --resume, restricted
mode, strict MCP config and no-session-persistence. Use --session-id
only on creation; subsequent turns use --resume UUID with the same
restricted tool policy and fresh private per-turn MCP bridge. No
--continue, title search, automatic replay, imported history or account
migration. The remote command gate stays closed until session identity,
tool inventory, MCP server and persistent runtime/model checks pass.

Private controller manifest under existing execution owner lock;
additional cooperating profile-local exclusive flock. Bind workspace,
connector, root, exec journal, mount, account, executable and helper
paths, configured model, resolved model, runtime version and adapter
policy identifier. Require private local profile/state; reject common
network/FUSE types and changed profile directory identity. Search
only for the exact UUID filename in bounded dedicated profile project
directories; reject existing UUID for creation, symlink/ambiguous
paths, nonregular or multiply linked transcript. No other account
history was read. Publish dirty intent before every prompt. Successful
result, direct child exit, drained per-turn MCP bridge and no pending
or active authority jobs must precede commit. Require exact current
prompt in new native user records, last assistant message ID matching
the stream, no pending final tool use, session/cwd/version identity,
complete JSONL and exact prior byte prefix. Fsync file and containing
directories before atomic manifest publication. History SHA-256,
size and completed turn count are verified on subsequent use.
Unknown completion leaves dirty record and transcript for review;
no repair, retry or history replay.

Conservative compatibility boundary: native Claude transcript layout,
user message serialization, assistant IDs, runtime metadata and
append-only behavior still require actual Linux CLI acceptance. The
implementation refuses rewritten/compacted history, sidechains,
version/model changes, unsupported record forms, empty or dirty
sessions. 64 MiB file and 8 MiB line limit; O(history size) verification.
A clean empty session cannot be resumed. Profile lock coordinates
cooperating persistent controllers only, not arbitrary Claude CLI
processes. Restricted mode and init observation are not an OS sandbox
or proof that all native file actions are gated before prompt
processing. No credential copy, inference, functional test, deployment
or soak performed. Scoped self-review and compilation fallback;
independent reviewer unavailable.

Final Windows AMD64, Darwin ARM64, Linux ARM64 CLI and Linux ARM64
helper builds passed at shared tree 89da76b1. Evidence:
`.test-artifacts/remote-workspace-v2/implementation-20261130-1618Z/claude-session-final-build.log`.

### 2026-12-01 — native DSH ACP persistent sessions

Extend the shared ACP client beyond loadSession: support standard
session/resume when sessionCapabilities.resume is advertised,
session/list with bounded pagination and exact session/cwd/additional
root verification, and explicit session/close. CanResume now
reflects either load or resume capability. Configurable model/effort
option IDs preserve existing AGY model/thought_level behavior and
allow DSH model/reasoning_effort. Persistent resume verifies the
current model and effort values without mutating them; no silent route
migration.

The installed DSH 0.2.1-rc.5 ACP profile was inspected read-only on the
authorized Mac. Actual initialize returned protocol v1,
loadSession=false, sessionCapabilities.list=true,
sessionCapabilities.resume=true, and sessionCapabilities.close=true.
Actual session/list with the project cwd returned two existing rows,
both matching the requested workspace. This probe created no session,
sent no prompt, and performed no model inference. The package contract
documents session/resume as restoring the persisted inactive session
without replaying prior updates; session/close drains, flushes and
disposes that session.

Optional --dsh-session-id UUID enables persistent native DSH ACP;
--dsh-resume resumes the exact previously committed ACP session.
--dsh-effort selects the advertised reasoning_effort option.
Default ephemeral mode remains unchanged. New/resumed sessions require
the DSH list, resume and close capabilities. Resume first verifies the
exact session ID under the exact workspace cwd with no additional roots,
then calls native session/resume; no session/load, transcript replay,
prompt replay, fallback new session, or MCP reconstruction. The launch
re-registers the private Cordis authority plugin and fresh per-launch
bridge, then admits the exact resumed ACP session ID. Model and effort
must already match the checkpoint and are not changed on resume.

Durable controller manifest uses the shared execution-owner scope and
binds workspace, connector, root, journal, account, .dsh profile,
Node/entry paths, configured model/effort, DSH version, digest of the
installed ACP app/server/base/client-runner entry components, and the
authority plugin/tool definition digest. A private profile flock
serializes cooperating persistent DSH controllers. Require private
local profile and checkpoint storage. Dirty intent is published before
each prompt; only end_turn, successful ACP prompt settlement, bridge
drain, and no pending/active authority jobs permit a committed turn
count. A successful DSH ACP prompt is documented to reject failed
turn/start or turn/end appends. Shutdown explicitly calls
session/close before terminating the ACP process. Interrupted or
unconfirmed turns remain dirty and are never replayed automatically.

Evidence boundary: real Mac DSH initialization and session/list were
read-only protocol probes only. No session/new, session/resume,
session/close, model inference, or Linux DSH execution was performed.
ACP client unit tests passed on Mac; Linux ARM64 test binaries compiled
but were not executed. DSH native session store and adapter remain
unverified against a live Linux private account/profile. No full
functional test, independent review, deployment or soak performed.
A dirty DSH turn has no automatic repair path. The profile lock only
coordinates cooperating persistent AIH controllers; other DSH/CLI
processes and same-UID code are not OS-contained.

Windows AMD64, Darwin ARM64, Linux ARM64 CLI and Linux ARM64 helper
builds, plus Linux ARM64 ACP client and remote-workspace test-binary
compilation, passed on shared tree 0bd603cd before the final explicit
session/close and runtime-fingerprint additions. Final rebuild is
required. Prior evidence:
.test-artifacts/remote-workspace-v2/implementation-20261201-0053Z/dsh-acp-build.log.

### 2026-12-01 — DSH ACP native session persistence

The shared DSH adapter now accepts optional --dsh-session-id UUID and
--dsh-resume. Ephemeral ACP session behavior remains default. Persistent
mode requires advertised ACP session/list, session/load or session/resume,
and session/close capabilities. Before resume, paginate session/list
with a strict bound and require exactly one matching session ID, exact
workspace cwd, and no additional directories. Refuse to create a new
session as fallback. Restore only exact ACP session ID; validate model
and reasoning-effort config options without silently migrating them.
New sessions are listed and identity-checked before committing their ID.

Controller manifest binds workspace/connector/root/exec journal, account,
profile, Node executable, DSH entry, model, effort, exact package version,
audited runtime component digest, tool catalog/embedded plugin policy
digest and native ACP session ID. A profile-local exclusive flock
coordinates cooperating persistent controllers. Profile/state must be
private local storage. Runtime digest covers DSH CLI entry, package,
ACP app, ACP adapter, base tool runtime and Cordis client runner; missing,
symlinked, untrusted-owner or writable components are refused.
Publish dirty intent before every prompt. Commit a turn only after ACP
reports end_turn, bridge turn drain succeeds and authority job/terminal
queues are empty. Unresolved prompts remain dirty; no automatic replay.
On clean close, request advertised session/close before stopping the
agent. Existing ACP model/effort negotiation now resolves advertised
select options and rejects a resumed session whose persisted selection
differs.

Tests added for exact session listing/resume, cwd mismatch refusal,
model/effort non-migration, checkpoint transitions, session ID validation,
runtime digest stability/change and missing/symlinked runtime component
refusal. Linux ARM64 test binaries compile; this Mac host cannot execute
Linux test binaries, and no Linux desktop is currently online. Windows
AMD64, Darwin ARM64 and Linux ARM64 CLI builds passed. Evidence:
`.test-artifacts/remote-workspace-v2/implementation-20261201-dsh/`.

Important evidence boundary: ACP session/list proves the session ID and
workspace association, not the provider's exact durable turn transcript.
The DSH checkpoint counts only successful end_turn responses after bridge
drain; it does not claim access to a provider-native turn-history digest.
Crash durability inside DSH's provider storage and the actual rc.5
runtime compatibility still require Linux real-host acceptance. Session
close semantics and subsequent resume must be verified against the
installed DSH build. DSH-TUI remains a separate external bundle and is
not covered by this ACP profile adapter. No inference, real-host test,
deployment, OS sandbox or soak performed.


### 2026-12-01 — OpenCode native ACP adapter

Add OpenCode as an independent native Workspace harness, not as an AGY
sub-adapter. Entry point is `aih workspace native --harness opencode`
with an explicit OpenCode executable, account projection, model and
execution-state directory. Optional `--opencode-effort` selects the
advertised ACP effort option; a `provider/model/variant` model string
is normalized to separate model and effort selections. Persistent mode
uses `--opencode-session-id UUID` as the AIH controller ID (the actual
OpenCode ACP session ID is checkpointed internally); `--opencode-resume`
resumes only that committed controller/session pair.

The adapter launches `opencode --print-logs acp` over stdio and requires
OpenCode 2.4.3 or newer. The version probe is bounded and read-only; the
persistent controller also binds the executable SHA-256 and reported
version. ACP model and effort option IDs are `model` and `effort`.
The shared ACP client now has an explicit PreferResume policy so this
adapter chooses `session/resume` over `session/load` when both exist;
existing DSH behavior remains unchanged. Resume requires exact
session/list identity, exact workspace cwd, no additional directories,
explicit model/effort/mode selections (when supplied) match, and advertised `session/close`. There is no
transcript replay, prompt replay, route migration or fallback new
session.

File operations are served by the ACP filesystem capability through
the mounted workspace root; the mount remains the authoritative remote
filesystem, not a mirror. Terminal operations are served by the
authority PTY host, and the adapter requires FeaturePTY rather than
falling back to a local AWS shell. A turn is checkpointed only after
`end_turn`, successful ACP settlement and an empty authority terminal
queue. Interrupted or unresolved turns remain dirty and cannot resume.

The adapter uses the explicitly authorized OpenCode account projection.
It validates the private `auth.json` metadata without reading or copying
credential contents. Project-level OpenCode config is disabled for the
ACP process. Active global plugin, MCP, integration, tool, server or
permission overrides are rejected; the profile config digest is bound
into the persistent session identity. The account profile lock only
coordinates cooperating AIH persistent controllers.

This is a native-workspace integration only. It is intentionally not
added to the external app-launcher catalog yet: that separate surface
requires its own Node projection adapter and must not advertise an
OpenCode launch path before that adapter exists.

Evidence boundary: the authorized Mac has OpenCode 2.4.3 and its
`opencode acp` CLI help was inspected read-only. No ACP session/new,
session/resume, prompt, model inference, provider call, functional test,
Linux real-host acceptance, deployment or soak was performed. The
native adapter is compile-checked only. It remains experimental and is
not an OS sandbox: the OpenCode process runs on the agent host with the
authorized account's OS privileges. The existing `--ack-experimental`
warning remains mandatory.

References: https://opencode.ai/docs/cli/acp/ and
https://opencode.ai/docs/config/.


### 2026-12-01 — Mount Lease root-identity renewal hardening

The connector-side Mount Lease renewal path now revalidates the pinned
root identity before extending the TTL. A lease is bound to the enrolled
directory identity, not just its pathname; if the directory at that path
is replaced, renewal retires the lease and releases its owned read/write
descriptors instead of allowing heartbeats to retain stale authority.
Writable leases also revalidate the independent write authority before
renewal. Transient/context errors do not silently retire a live lease.

A dedicated `mount_lease_test.go` specification suite has been added
for idempotent open and scope binding, read/write descriptor ownership,
close while dispatches are draining, expiry cleanup, root replacement,
and connector shutdown. Per the current development gate, these tests
have been authored and formatted but have not yet been executed.
No functional test, cross-build, deployment, or soak is claimed for
this increment.


### 2026-12-01 — reconnect renewal admission isolation

Lease renewal no longer holds the connector-wide lease mutex while validating
native read-root and independent write-authority identities. It snapshots the
immutable lease scope, performs filesystem/writer validation without the global
admission lock, then rechecks that the same lease is still present, open and
unexpired before extending its TTL. Concurrent close, expiry, connector shutdown
or another renewal cannot resurrect a retired lease. This prevents one slow
volume validation from serializing unrelated mounts' reads, writes and closes.
This is a source-level change only; no tests/builds have been run.


### 2026-12-01 — connector-identity-bound managed mount generation

Managed lease negotiation is now a v2 contract. The Linux managed mount first
obtains the live non-secret AuthorityView, pins its stable ConnectorID, then
opens a lease with both that ConnectorID and the exact authority RootIdentity.
The connector constructs its lease plane with its authenticated ConnectorID and
rejects an open request from any other connector. The lease response echoes the
ConnectorID and the mount client verifies it before admitting the mount.

The binding deliberately uses ConnectorID, not SessionID: ordinary reconnects
of the same enrolled connector may change SessionID and recover through a new
lease, while a different connector replacing the authority cannot be silently
adopted even if its root path or filesystem identity happens to collide. Old
v1 lease peers fail closed; there is no downgrade path. Existing file handles
still require exact object/version revalidation before rebinding. No tests,
builds or runtime reconnects have been run for this change.


### 2026-12-01 — reconnect failure propagation and native capability minimization

The managed lease client now performs lease-open recovery with the same bounded
backoff used for proven-not-dispatched/expired admission responses. The lease
request UUID remains stable across a retry, and concurrent lease-open responses
are reconciled without allowing an older in-flight response to overwrite a
newer lease generation. Unused lease responses are explicitly closed.

A terminal connector/root identity mismatch now clears verified-read state,
retires the current lease when possible, cancels the managed mount lifetime and
propagates cancellation to NativeWorkspace. This prevents a stale FUSE mount
from remaining apparently alive while every subsequent request is guaranteed
to fail. Ordinary transport loss and explicit not-dispatched responses remain
recoverable; ambiguous writes are still never replayed.

Native HarnessRegistry preflight and adapter APIs now use only journal-owned
command start/inspect/cancel and the required job/approval operations.
FeaturePTY adapters use owned admission/cancel, initial status, and
generation-bound leased I/O. Managed harnesses receive terminal/PTY host
interfaces, not the raw RPC client, so legacy unowned launch and unleased PTY
routes are not exposed through NativeWorkspace. The versioned capability
contract now also carries an optional explicit operation allowlist. New
experimental write/native enrollment records persist exact mount, owned-exec,
approval, job and leased-PTY operations; both Hub and Connector enforce the
intersection. Legacy enrollments with a nil allowlist retain their historical
coarse-grained behavior, while new experimental grants no longer expose legacy
direct-file RPCs, unowned execution routes or unleased PTY routes.

Persistent execution and PTY receipts now validate connector/root identity on
new writes. Older receipts with no request-level identity remain recoverable
only under their already-persisted enclosing workspace/connector/root/journal
scope. No tests or builds have been run.

The connector/root-bound owned execution and PTY wire operations are explicitly
versioned as v2 so an older peer cannot silently ignore the new identity fields.
Mount lease open/renew/close are also v2. The PTY journal's persisted operation
key deliberately remains its original v1 value; wire-version changes must not
invalidate existing durable termination receipts or pending-record filtering.

The server-owned `MountLeaseRequired` policy is carried from the enrollment
grant into both Hub and Connector session state, but is activated only after the
connector positively declares `MountLeaseProtocol` v2. Claim and WebSocket
connect both reject a client that omits this declaration; the server never
silently downgrades a new native grant to legacy unleased dispatch. For accepted
grants, the Hub rejects unleased mount RPCs before dispatch, and the authority-
side lease plane repeats the check. The sole unleased exception is the
metadata-only `MountLookup(".")` bootstrap used to obtain the root identity for
lease admission. This also prevents an older connector that merely ignores the
`mountLease` JSON field from being attached to a lease-required workspace.
Existing grants without this policy remain in compatibility mode and must be
re-enrolled before they can start a managed native mount.

### 2026-12-01 — lease retirement and reconnect lifecycle hardening

Lease retirement now has an explicit closing/retiring phase. The global lease
mutex protects admission and ownership bookkeeping only; native descriptor
release runs outside it, so a slow volume cannot serialize unrelated workspace
operations. A failed release remains in the lease's ownership map and is retried
by the one-second reaper. A lease is removed only after all owned descriptors
are released or independently confirmed stale. Explicit close waits for an
already-running retirement and reports unresolved cleanup instead of claiming
success.

Connector shutdown drains request workers and the reaper before closing the
lease plane, then resets the writer and read authority. Cleanup errors are
returned through Serve so reconnect supervision can observe them. Direct
Connector.Close also retires the lease plane before resetting its backing
authorities. Expired leases cannot be resurrected by a slow renewal or by a
duplicate idempotent open that crosses the expiry deadline.

Leases remain intentionally session-scoped and ephemeral. A replacement
Connector never rebinds old descriptor IDs: the old session retires its lease,
and the managed mount reacquires a fresh root-bound lease on the new session.
For ordinary mounted operations, only explicit pre-dispatch rejection and
lease-expired rejection permit retry; ambiguous transport failures and request
timeouts are not replayed. Lease open is the deliberate exception: it is
idempotent by a stable request UUID and may retry after transport loss or
timeout without replaying a filesystem operation.
The experimental native operation grant now includes the complete PTY lease
release lifecycle as well as owned open/inspect/cancel and leased I/O.

Regression specifications were added for failed-release retention/retry,
slow-close isolation from unrelated lease admission, and the complete PTY
lease allowlist. They have not been executed; builds and runtime acceptance
remain deliberately deferred until development is complete.

The final connector lifetime audit also closed a shutdown race: calling
Connector.Close while Serve is active now closes the transport, lets Serve stop
admission, cancels and drains its workers, stops the lease reaper, and only then
runs the shared idempotent cleanup barrier. A pre-Serve close performs the same
cleanup directly; repeated and concurrent closes cannot reset the write plane
under active requests. An open handler that returns an allocated descriptor
alongside an error now records that descriptor under the lease and retires the
lease, rather than losing an untracked handle.

### 2026-12-01 — reconnect backoff stability threshold

The supervisor no longer resets exponential reconnect backoff immediately after
a successful handshake. Repeated short-lived sessions now continue increasing
the bounded backoff; it resets to the minimum only after the authenticated
Serve session remains stable for at least 30 seconds. This avoids a flapping
Connector repeatedly hammering the Hub at the minimum interval.

### 2026-12-01 — lease replay window, shutdown cancellation, native close errors

A retired admission request UUID is retained for two lease TTLs (90 seconds)
within the current connector session. The combined active-lease and receipt
budget is 4096; admission fails rather than evict an unexpired receipt.
The mount client rotates its request UUID only on explicit lease-expired
rejection, preserving the UUID across ambiguous network failures. This
is bounded replay protection, not a durable cross-session receipt log.

Ordinary admission marks expired leases for retirement without waiting for
their descriptor close. The periodic reaper joins all its scheduled workers
before connector cleanup resets backing authorities. Close now cancels the
Serve context explicitly, including when the request semaphore is full;
heartbeat and response-write failures cancel that same context. Native calls
that ignore cancellation can still delay draining; no runtime deadline
guarantee is claimed.

Unix and Windows write descriptor close failures poison the write gate for
the lifetime of the current authority. Windows includes errors from closing
pinned parent handles, and both native mutators aggregate writer-close errors
during final close. The Go file descriptor is consumed even on Close error;
the implementation does not retry the underlying OS handle. This in-memory
fence does not add durable recovery evidence across authority process restart.

Added regression source for late duplicate admission, expiry cleanup
isolation, and receipt pruning. Formatting and diff whitespace inspection
only; compilation, tests, deployment and live recovery remain deferred.

### 2026-12-01 — durable writable-descriptor recovery

Mac/Linux and Windows Mutators now persist a private WriterGuard record before
returning each writable descriptor ID. It records the exact descriptor UUID,
relative file path, parent identity, file identity and opening time, never
file contents. A successful native close permits deleting its guard; a native
close error or uncertain journal commit fences further mutation admission.
Session reset and authority teardown close their native descriptors first,
then retire the successfully closed subset in one bounded SQLite transaction.
Failed descriptors retain their evidence. No consumed native handle is retried.

On authority restart, unacknowledged guards from the previous process block
new writable descriptors, file mutations, retained restore/purge and journal
maintenance. Ordinary read access and recovery inspection remain separate.
The existing operation-intent gate is independent: resolving a writer guard
does not acknowledge an uncertain mutation or establish write durability.

The first guard insertion upgrades the journal scope to format v3 in the same
FULL-synchronous transaction. Earlier v1/v2 journals remain readable; older
binaries refuse a v3 scope. Do not downgrade after the first guard is created.
A missing guard table in a v3 journal is rejected rather than recreated.
Binding inspection reports the count of unacknowledged writer records.

The offline CLI now supports recovery writers, writer-ack and writer-audit.
Stop the connector before taking the exclusive authority lease for recovery.
The acknowledgement requires the exact descriptor UUID, a fresh metadata
observation SHA-256, an explicit accept-uncertain flag and an operator note.
It preserves the original record and review, and never replays a write.
The observation identifies current path/parent/file metadata; it does not
hash the entire file or establish that data reached stable storage.

Per-descriptor durable admission adds SQLite commit overhead; session reset
uses one bounded batch completion to reduce that cost. Performance, Windows
NTFS execution and actual crash/restart fault injection remain unverified.
Three Unix regression specifications cover clean close/reset, interrupted
completion/restart with offline acknowledgement, and injected close failure.
No tests, builds, deployments or production database migrations were run.

### 2026-12-01 — cross-platform namespace semantics and explicit replacement

The write-status feature set now distinguishes atomic destination exchange
(Mac/Linux) from NTFS retained staged replacement. The latter can expose
an absent destination between the retain and publish stages. The protocol
requires explicit replaceMode=retained-staged on Windows; an unspecified
legacy or atomic-destination replacement is rejected before side effects.
Unix rejects requests for the staged mode rather than silently changing
the requested contract. This is atomic destination publication, not a
general compare-and-swap guarantee against independent local processes.

The shared Linux FUSE mount selects an advertised replacement mode and
defaults to atomic destination semantics. Older peers that advertise neither
feature cannot replace existing destinations through the new mount.
The native mount owner may explicitly opt into staged semantics with
--allow-staged-replace; the policy is carried through the native workspace
context for every harness, not an AGY-specific switch. Explicit atomic
capability always takes precedence. Existing Windows clients that relied
on implicit staged replacement need upgrading and explicit opt-in.

Windows native opens no longer request case-insensitive object lookup;
each opened component is also verified against its kernel-normalized
handle name (including expansion of short names). A Linux pathname alias
must not be accepted as a separate directory entry for the same native
object. A case-only rename may proceed only through exact-name/no-replace
handling, and native success is subject to final spelling and identity
checks. Do not report an unverified same-identity rename as success.
Actual NTFS case-only rename support and per-directory case-sensitive
behavior are still subject to Windows validation.

Windows namespace retention now requires checked native close and fresh
retained-object observation before acknowledgement/publication. Directory
flush handle close errors are propagated. Windows offline recovery checks
the pinned parent and root again, and file/range observations verify link
count, fresh metadata and close outcome. Unix namespace ambiguity uses the
canonical protocol error code.

Regression source covers replacement policy selection and inheritance,
request validation and NTFS exact-name lookup. No tests, builds or
deployments were performed. NTFS true atomic overwrite, POSIX-mode/ACL
mapping, supported symlink semantics and Windows durability primitives
remain separate gaps. The stricter replacement defaults can affect apps
that require atomic save on Windows; do not advertise complete compatibility.

### 2026-12-01 — NTFS readonly attribute and explicit creation permission contract

The native Windows writer advertises chmod-ntfs-readonly-v1 separately
from chmod-posix-v1. Only regular single-link files and exact projected
0444/0666 modes are admitted. The implementation modifies the readonly
flag on the pinned handle using FileBasicInfo; it does not rewrite any
DACL or claim POSIX UID/GID equivalence. Ordinary hidden, system, archive
and indexing flags are preserved; other special NTFS attributes are
rejected before mutation. Directory readonly flags do not determine
directory write permissions. Existing open writable handles are also
prevented from writing/truncating while their current mode is readonly.

The pathname clear operation uses native attribute rights when a readonly
file cannot be opened with data-write access. After clearing it must
reopen the same identity with an exclusive writable handle and flush
it, flush the pinned parent, and verify the final identity, link count,
size, mtime, creation time and attribute flags. An unsuccessful post-change
durability or verification step is ambiguous and retains the journal gate;
it is never retried or treated as success. A driver that refuses these
flush primitives remains unsupported.

Windows creation previously inherited parent ACLs for requests that could
specify private POSIX modes, which cannot guarantee privacy. Now creation
requires an explicit createPermissionMode=inherit-native-acl contract.
The managed FUSE mount permits broad native projections (0666/0777)
by default and common shared project modes (0644/0664/0755/0775) only
when its trusted owner supplies --allow-native-acl-inherit. The latter
explicitly accepts inherited ACLs rather than exact POSIX mode enforcement.
Private or group-only creation such as 0600/0640/0700/0750 remains rejected
even when the inheritance option is enabled. Unix continues its ordinary
POSIX create path and rejects the NTFS inheritance contract. Unknown
legacy permission models fail closed rather than silently inherit ACLs.
Both replacement and creation semantics are now retained in the journal
recovery evidence.

This is a deliberate compatibility restriction pending a separate native
private-creation ACL contract and verified permission projection. Some
Windows tools and editors requiring private temporary files remain
unsupported. Actual ACL inheritance and readonly round-trip behavior
require NTFS acceptance; no full POSIX ACL parity is claimed.

Microsoft API references:
- https://learn.microsoft.com/en-us/windows/win32/api/winbase/ns-winbase-file_basic_info
- https://learn.microsoft.com/en-us/windows/win32/api/fileapi/nf-fileapi-flushfilebuffers
- https://learn.microsoft.com/en-us/windows/win32/fileio/file-attribute-constants
- https://learn.microsoft.com/en-us/windows/win32/fileio/file-security-and-access-rights
- https://learn.microsoft.com/en-us/windows-hardware/drivers/ddi/ntifs/ns-ntifs-_file_rename_information

Atomic Windows replacement still requires a design that preserves the
displaced object's identity and excludes unsafe competing publication.
FileRenameInformationEx replacement alone is not a compare-and-swap or
retention primitive; ReplaceFile is path based. Do not claim either is
an equivalent of the existing retained Unix exchange. Staged NTFS
replacement remains explicitly opt-in.

Regression source covers readonly flag preservation, rejection of special
attributes, an actual NTFS handle/DACL round-trip specification, and
native ACL creation policy/default/context inheritance. No test, build,
deployment or database migration was performed.

### 2026-12-01 — native NTFS private creation and WSL authority boundary

The explicit private-native-acl create contract supersedes the preceding
restriction on 0600 files and 0700 directories. Windows creates the object
with a protected DACL and current authority SID in the NtCreateFile
OBJECT_ATTRIBUTES, using FILE_CREATE only. There is no post-creation
permission repair or permissive intermediate object. The file has one
current-user full-access ACE; a private directory's ACE has OI/CI
inheritance. No arbitrary SID or caller-supplied security descriptor
is accepted through the remote protocol. Native owner, protected DACL,
ACE count/type/rights/flags and SID are checked through the handle; the
fresh pathname observation after flush/close must still project the
requested mode. Other ACLs retain the existing synthetic mode projection
and native access checks; no general POSIX ACL equivalence is claimed.
The privacy contract is for nonprivileged access to the object, not
administrative bypass or independent parent-directory deletion rights.
Readonly toggles 0400/0600 preserve the verified private DACL; requests
that cross between private and shared permission shapes are rejected.
Explicit private creation is negotiated independently of shared-mode
inheritance; 0640/0750 and arbitrary ACL/chown mapping remain unsupported.
Existing NTFS metadata handles now request READ_CONTROL; denied security
descriptor inspection fails closed.

WSL is a distinct deployment topology, not a Windows path conversion
trick. For a WSL2 project on Linux-native storage, run the Linux Connector
inside the owning distro, with its private state on the same native
mount outside the project. Existing Linux command/PTY sandbox admission
is still required and is not certified by a filesystem preflight. For
a Windows-hosted project (including one accessed by WSL through /mnt/c
or another automount), run the Windows NTFS Connector over the native
Windows path. Do not independently enroll the DrvFS/9P view as a POSIX
writer, or use a Windows UNC WSL share as a native NTFS authority.
WSL1 is not certified as a native Linux writer. WSL2 kernel identification
is based on kernel release hints; custom kernels without these hints
are classified by the native Linux filesystem checks, not by environment
variables that a launcher can spoof.

Linux writable admission now requires statx mount identity, a matching
local ext4/xfs/btrfs filesystem type and magic, and a common mount ID for
the root and private journal. Other filesystems (including 9P, DrvFS,
FUSE, overlayfs, SMB and tmpfs) are not admitted under this strict
initial profile. The mount table is checked for nested/stacked mounts
and overlapping same-device backing roots in the current mount namespace.
The guard is rechecked during authority validity checks, not only at
startup. It does not claim to exclude arbitrary privileged mount races
or inspect other mount namespaces; postcondition failures remain
uncertain rather than successful. Local mount table inspection adds
overhead that must be measured later. Older kernels without STATX_MNT_ID,
unsupported filesystems and separate Btrfs subvolume mounts for root
and journal are deliberately rejected pending a separately verified
profile.

New read-only local diagnostic, independent of Server profile or token:
  aih workspace storage --root DIR --state-dir PRIVATE_DIR
The directories must already exist; private state remains outside the
exported root. It reports runtime, backend, filesystem and Linux mount
ID. Native connect runs the same diagnostic before saving an enrollment
receipt or sending an enrollment request; the Mutator independently
checks again before journal/lease initialization. The new feature
wsl2-native-linux-filesystem-v1 is advertised through writable status
only when the runtime/storage checks identify WSL2.

Separate remaining deliverables: WSL distro discovery and lifecycle
supervision from Windows; native Windows structured execution, sandbox
and PTY (currently not enabled by native connect); WSL2-as-agent-host
FUSE/namespace prerequisites and end-to-end launch; Windows retained
atomic overwrite, general effective ACL mapping and reparse/symlink
semantics. A successful storage preflight does not certify any of them.

References:
- https://learn.microsoft.com/en-us/windows/wsl/file-permissions
- https://learn.microsoft.com/en-us/windows/wsl/interop
- https://learn.microsoft.com/en-us/windows/wsl/compare-versions
- https://learn.microsoft.com/en-us/windows/win32/secauthz/security-descriptors-for-new-objects
- https://learn.microsoft.com/en-us/windows/win32/api/ntdef/ns-ntdef-_object_attributes

Regression source covers private descriptor shape and exclusive native
creation, mount type/magic allowlist, malformed mountinfo, nested and
external bind aliases, private vs inherited creation policy. No tests,
builds, deployments, actual Windows ACL mutations or WSL installations
were performed in this development round.

### 2026-12-01 — WSL host inventory and sandbox preflight

A Windows-only WSL host discovery package now provides:
- `aih workspace wsl list`: bounded, read-only `wsl.exe --list --verbose`
  inventory; UTF-16LE output is decoded and distro names are parsed without
  assuming English header labels.
- `aih workspace wsl inspect --distribution NAME [--json]`: explicit
  read-only guest inspection. It may start a stopped distro, and reports
  WSL1/WSL2 kernel identity, architecture, unprivileged user namespace
  availability, trusted root-owned process-group tools, merged-/usr system
  layout, Bubblewrap path ownership/mode checks, and a real
  `bwrap --unshare-all` probe.
- Execution readiness is a strict conjunction: WSL distro version 2,
  Microsoft WSL2 kernel, user namespaces, root-owned non-group/world-writable
  `/`, `/usr`, `/usr/bin`, `/usr/bin/bwrap`, and a successful isolation probe.
  This is only an execution preflight, not an enabled remote-exec capability.

The WSL inventory path uses the Windows system-directory `wsl.exe`, a
bounded output buffer, command deadlines, hidden-window process creation,
exact installed-distro matching and no arbitrary shell input. Inspection
uses a fixed read-only guest script and does not install packages, change
distro configuration, or terminate a user's distro. If inspection starts
a stopped distro, the CLI explicitly reports that side effect and leaves
its lifetime under the user's control.

CLI:
  aih workspace wsl list
  aih workspace wsl inspect --distribution Ubuntu --json

The Windows Connector still does not advertise RemoteExec or RemotePTY.
The next integration is a separate, explicit WSL execution backend that
uses the Windows Connector as the sole NTFS authority and WSL2+bwrap only
as a command sandbox. It must map and verify NTFS paths into DrvFS, keep
the workspace read/write and host home/credentials/network outside the
sandbox, and persist/confirm Linux process-group termination even if the
Windows `wsl.exe` bridge disconnects. A WSL process must never be mistaken
for a Windows Job Object descendant merely because `wsl.exe` itself is in
a Windows Job Object. No capability is enabled until those lifetime and
path-boundary guarantees exist.

WSL path preflight can now additionally verify the exact Windows workspace
and private state directory:
  aih workspace wsl inspect --distribution Ubuntu --root D:\\Projects\\app --state-dir D:\\aih-state\\app --json

The helper converts each canonical Windows path with the selected distro's
wslpath, requires the result to be an existing canonical Linux directory,
requires both paths to be on the same 9p/DrvFS device, and rejects overlap
between exported root and private state. This is specifically an execution
view of the Windows NTFS authority. It does not open a Linux write authority
on DrvFS, and it does not grant command execution yet.

The WSL2 preflight has been tightened for the planned process supervisor:
the guest must provide trusted root-owned `setsid`, `awk`, `realpath`,
`stat`, `unshare`, and `readlink` tools. It also accepts only the
merged-/usr `/bin`, `/sbin`, `/lib`, and optional `/lib64` aliases
that can be reconstructed safely inside Bubblewrap. `SystemLayoutArgs`
returns only those verified aliases for the future WSL sandbox command.

### 2026-12-01: WSL guest execution supervisor V3 (development, not enabled)

The initial shell supervisor draft has been replaced by a versioned, private
ext4 guest controller, embedded in the Windows Go binary as
internal/runtime/wslhost/supervisor_guest.py. It requires a trusted Python 3
interpreter with pidfd support and Bubblewrap's JSON status FD and user
namespace restriction options. The bridge submits bounded JSON via stdin
rather than shell-concatenating argv. WSL bridge errors no longer include
command arguments or guest stderr.

The guest creates a durable, single-use admission record under an exclusive
admission lock, using the full launch UUID and canonical execution
fingerprint. A detached worker owns the sandbox, drains stdout/stderr
independently (8 MiB retained per stream, excess drained), and observes
Bubblewrap's private structured control pipe. Cancellation only writes a
durable marker; the live worker validates the namespace init's parent,
PID-namespace identity and process start identity before acquiring a pidfd.
It signals only the verified live pidfd, not a disk PID or a guessed process
group. Terminal publication requires the original launcher to be reaped,
control/output pipes to drain and either the trusted exit receipt or the
verified namespace cancellation evidence. Missing guest state or a lost
worker cannot create terminal evidence. The worker does not infer success
from heartbeat age or Windows bridge lifetime.

The host uses versioned, fingerprint-bound immutable NTFS terminal receipts.
Runner, watch and cancel reconcile only identical receipts; pre-dispatch
cancellation is publishable only by the single-use runner before its first
bridge invocation. Cancellation intent is persisted on NTFS before contacting
the guest. Output cursors resume from the durable host spool and the caller
receives terminal state only after both streams reach the sealed byte counts.
Admission counts unresolved jobs without contacting every historical guest.
Preflight mapping and executable resolution now precede journal admission.
Existing non-WSL job-lost semantics are unchanged.

Native command and PTY launch dispatch additionally checks the write plane's
recovery readiness. This blocks new launches when writer/mutation recovery is
already required; it does not terminate existing processes or provide a global
transaction lock across file writes and processes. Cancellation and inspection
remain available.

**Capability gate:** WSL runtime preflight is intentionally distinct from
ExecutionBoundaryReady. The latter is false in this revision. A DrvFS bind
does not establish a safe Windows authority boundary for reparse points,
hard links or WSL Windows interoperability. The CLI, connector and guest
launch bridge all reject new WSL remote execution while this boundary is
unimplemented. The next implementation must provide an authority-mediated
execution view (reuse the native RemoteFS mount/lease protocol, not a mirror)
and exclude direct DrvFS/Windows interop access from the command sandbox.
The WSL PTY implementation is now wired to the same lifetime/authority
contract (see the 2026-12-01 section below). The WSL guest runtime has not been
installed, built, or exercised; production readiness remains unproven.

Public interface references:
- https://manpages.debian.org/unstable/bubblewrap/bwrap.1.en.html
- https://man7.org/linux/man-pages/man7/pid_namespaces.7.html

Only source edits, gofmt and git diff --check were performed in this
development pass; no unit/integration tests, cross-compilation or deployment.


### 2026-12-01: WSL authority-backed FUSE view (V3, development)

The Windows Connector now starts a per-session WSL mount broker on the WSL
virtual gateway address. The broker is bound only to that host-side address,
uses an ephemeral TLS 1.3 certificate pinned by the guest helper, and requires
a 256-bit bearer delivered over the helper's stdin pipe (never command-line
arguments). Its RPC allowlist is limited to existing RemoteFS mount operations;
all calls dispatch through the same Windows mount-lease plane and native NTFS
authority used by the regular remote mount.

The packaged Linux FUSE helper is built alongside the Windows CLI for the
matching WSL architecture. Windows verifies its SHA-256, installs it into the
private ext4 supervisor root using an atomic write, then starts it with the
per-session broker endpoint. The helper acquires the ordinary writable
Mount Lease and mounts the existing RemoteFS view. Its mountpoint is unique
per Connector session and lives on ext4; it is not a DrvFS project mirror.

Bubblewrap now binds this FUSE mountpoint as `/workspace`. DrvFS is retained
only for validating Windows paths and converting the requested working
directory to a relative path; it is never bound into the command sandbox.
The guest verifies the mountinfo filesystem, source workspace ID, read-write
state, and executable mount flags before starting a command. The FUSE mount
is executable only for this managed WSL execution path; ordinary mounts remain
`noexec`.

The Windows authority now rejects regular files with more than one NTFS hard
link on lookup/open/read as well as on mutation. This deliberately rejects
even links that may be wholly inside the workspace because Windows cannot
prove that every alias remains inside the authority root. Reparse points
remain rejected by the native handle path. The sandbox has no `/mnt`, no `/run/WSL`,
no Windows interop environment, no network namespace access, and no inherited
environment; the selected WSL distribution must explicitly set
`[interop] enabled=false` and be restarted before the capability gate opens.

The WSL supervisor state directory, guest receipt protocol and NTFS receipt
version are bumped to V3. V2 receipts and state are not reinterpreted. The
helper waits for the managed FUSE lease-close completion before exiting, so
the Windows broker is not retired ahead of its lease close request.

**Still outstanding:** packaging/release verification on Windows, validation
of the actual WSL kernel/FUSE and Bubblewrap combination, and the full
integration/chaos acceptance. The current pass intentionally did not run tests,
cross-builds, or deployment. WSL RemoteExec remains gated by the static
FUSE/interoperability preflight and by successful per-session broker + FUSE
mount readiness.

### 2026-12-01: WSL interactive PTY (implementation wired, not validated)

The Windows Connector's isolated RemotePTY path is now wired to a dedicated
WSL2 guest PTY supervisor instead of rejecting the capability or falling back
to a Windows shell. The Windows host starts `wsl.exe` through the native
ConPTY/Job Object adapter. A private Python supervisor in the selected WSL2
distro creates a Linux PTY, attaches the requested command inside Bubblewrap,
and bridges input, output and window-size changes through the ConPTY stream.

The launch fingerprint binds the terminal UUID, distro, private ext4 state,
per-session authority FUSE mount, workspace ID, NTFS/DrvFS mapping, authority
identity, cwd, executable, argv, timeout and initial dimensions. The guest
revalidates the FUSE mount source and live health receipt before launch and
while the terminal is active. The sandbox sees the authority FUSE workspace at
`/workspace`; DrvFS is used only to map the Windows cwd. No local execution
fallback is permitted.

Termination is deliberately dual-plane: the guest records a fingerprint-bound
receipt only after the Bubblewrap launcher and PID-namespace init are reaped;
the Windows side separately waits for the ConPTY `wsl.exe` process family.
Closing or killing `wsl.exe` alone is never accepted as proof that Linux
processes exited. Output overflow, loss of the authority mount lease, timeout
and explicit cancellation stop the guest process family; incomplete output
remains marked incomplete rather than being reported as a clean exit.

Before a WSL Connector session retires its FUSE helper, the PTY plane cancels
all WSL terminals, waits for their guest receipts, seals owned-terminal journal
records and only then closes the mount and broker. If termination cannot be
confirmed, cleanup refuses to unmount the authority view. The durable PTY
journal survives connector reconnects and process restarts. Recovery runs before
any new WSL mount helper is created, even when RemotePTY is disabled for the
new connection. Every unsealed owned-PTY entry is reconciled by immutable guest
UUID: the guest PID namespace and any retained Windows ConPTY Job Object must
both be reaped before the journal is sealed. A pre-dispatch Intent with no guest
UUID record is atomically reconciled to Rejected; ambiguous/committed records
with missing or unconfirmed guest state fail closed. The old WSL PTYs are
intentionally retired with their per-session FUSE lease; a reconnect creates a
new mount-bound starter. This avoids claiming continuity for a process whose
authority lease has been retired.

The WSL PTY preflight separately checks Python PTY/termios support, `/dev/ptmx`,
window-size ioctls and pidfd signalling. RemotePTY is withheld when that probe
fails, while UUID cancellation/recovery remains available without opening a
new PTY.

**Validation status:** implementation and host/guest wiring only. No Go tests,
Windows cross-build, WSL runtime launch, real ConPTY interaction, FUSE/Bubblewrap
validation, packaging or deployment has been run in this pass. These remain
explicit acceptance gates; RemotePTY must not be advertised as production-ready
until the Windows + WSL2 runtime path passes them.

### 2026-12-01 — WSL launch and recovery closure

PTY preparation now sends the sandbox-relative cwd under `/workspace`,
not the host-side FUSE mount path, and serializes empty argv as an array.
The fingerprint continues to bind the resolved host-side mount generation.
Both fingerprint-based cancellation and UUID recovery check the retained
Windows bridge termination before accepting a guest terminal receipt.
The host validates the receipt version, explicit proof flags, state, exit
code and timestamp consistency before accepting termination.

Structured WSL job snapshot/cancellation retain the original mount generation
from the fingerprint-bound job metadata after connector reconnect. They do
not replace that generation with the new session mount. All stable authority
identities remain required and the recorded mount path is validated. New
launches still use the current session mount. This enables reconciliation,
not resumption of a process whose original mount was retired.

Source changes formatted; no build, runtime test, deployment or commit in
this increment. The remaining Windows/WSL acceptance gates remain open.

### WSL authority retirement and receipt hardening (2026-12-01)

- Connector cleanup is serialized and retryable until guest PTY retirement and FUSE helper exit/mountpoint removal are confirmed. The broker and authority stay live through this gate.
- A dispatched helper retains an owned cleanup handle even if startup/readiness fails. The helper completion notification is reusable across cleanup attempts.
- Dial propagates cleanup failures; Supervise refuses to reconnect on unresolved retirement, and retries cleanup once after Serve. WSL journal recovery is initialized even when PTY admission is disabled.
- PTY and structured execution receipts require explicit timestamps and exit codes; structured output receipts also require explicit stream sizes and cursors. Missing numeric values are not silently interpreted as zero.
- Source development only; cross-platform build, runtime fault injection, and end-to-end acceptance remain outstanding.

### WSL structured-job retirement (2026-12-01)

- Reconcile durable WSL jobs under the execution journal ownership and job admission lock before a new mount is created and before an existing mount is retired. Valid terminal receipts are reused; unresolved spools block admission.
- Guest cancellation and start share the admission lock. Cancellation before dispatch writes a persistent fingerprint-bound no-launch fence before materializing its terminal spool, with idempotent reconstruction after interruption. Delayed starts cannot bypass the fence.
- The detached Windows runner reconciles ambiguous Start errors by cancellation, never redispatch. Guest workers publish confirmed failure for pre-launch mount/health rejection; missing worker proof after possible dispatch remains unresolved.
- Output remains in the guest spool until normal watch/drain; no output is synthesized. Existing malformed spools and guest-worker loss after dispatch remain fail-closed and require further recovery work. No runtime tests executed.

### Recovery checkpoint and durable integration (2026-12-01)

- Reconstructed the lost worktree from baseline `552a91a80` and original source-edit logs. Recovery commit `5a157bb83` is retained independently. Integrated on the current main baseline in a persistent worktree, not a temporary directory.
- Guest recovery now uses pidfd-confirmed absence or exit rather than assuming missing procfs entries are proof. A witness-write failure retains the live pidfd for the worker's final cleanup.
- Each coherent development change should be committed before further work, with frequent integration against main and no deletion of unmerged or dirty worktrees. The reconstructed baseline is not a runtime acceptance result.

### NTFS staged replacement: durable publication finalization (2026-12-01)

- Offline recovery inspection classifies staged replacements as pre-retain observed, retained destination missing, publication observed but unconfirmed, published finalizable, or conflicting/unavailable evidence. Classification alone never reopens the write gate.
- Windows-only `aih workspace recovery finalize-published --root DIR --state-dir DIR --workspace-id ID --operation-id UUID --observation-sha256 HASH --accept-published-receipt` repairs a lost final journal acknowledgement only for an active intent with all four durable receipts, matching source/destination/retained identities, fresh inspection digest, exclusive offline authority, no active descriptors and no writer-guard recovery pending. The journal transaction compares the exact evidence and phase rows and derives the committed result from the final published receipt. No rename, rollback, replay or purge is performed. Ambiguous terminal states still require explicit reconciliation.
- Windows recovery lookup rejects multiply linked regular files and rechecks missing-path observations against the pinned parent and root.
- This closes the final-receipt crash window for staged replacement, not the visibility gap between retain and publish. Genuine NTFS atomic retained overwrite remains unimplemented; no weaker behavior is advertised as atomic. Windows/Linux AMD64 source builds passed; functional and real NTFS acceptance tests were not run.

### NTFS native ACL version evidence (2026-12-01)

- Windows mount metadata now carries an opaque `nativeAclVersion` and `nativeAclModel`; `ntfs-acl-version-v1` advertises the version contract. The SHA-256 version covers the native owner, primary group, selected DACL control flags, and ordered ACE bytes. Absent, NULL and empty DACLs are distinct. The descriptor is not sent over the wire; SACLs, integrity policy and effective access evaluation are outside this version contract.
- NTFS optimistic write admission and retained writer validation include the ACL version. Byte changes, readonly projection, timestamp changes, create publication, retained rename/restore and staged-replacement recovery compare the expected native ACL evidence rather than accepting equal synthetic mode alone. Metadata observation rechecks basic timestamps and attributes after reading the descriptor. This detects observed changes but is not an atomic ACL lock against privileged concurrent local actors.
- Older Windows clients that discard the ACL fields cannot satisfy new optimistic metadata expectations. Legacy retained/journal observations without ACL versions are intentionally not auto-finalized or restored on the strength of mode alone; manual review is required. Unix metadata keeps the new fields empty.
- `private-protected` identifies the exact supported protected private DACL, and `native-opaque` indicates other native DACLs, not a claim of equivalent POSIX rights. Native ACL edits, arbitrary POSIX mode projection and SACL/effective rights introspection remain separate development tasks. Regression source was added; Windows/Linux compile validation does not replace actual NTFS runtime acceptance.

### Windows existing-object private ACL tightening (2026-12-01)

- Added a narrow `private-acl` mutation, advertised as `chmod-ntfs-private-acl-v1`. It accepts only file `0600` or directory `0700`, requires the negotiated `ntfs-acl-version-v1` metadata, and requires the current Windows user to own the object. It installs the exact protected current-user full-control DACL; it does not change owner, group, SACL, bytes, last-access or last-write timestamps intentionally. NTFS ChangeTime is expected to advance. File READONLY is cleared as part of the `0600` transition.
- Direct path and open-writer paths use handle-based `SetSecurityInfo`, verify the resulting native DACL fingerprint and file identity, and flush before committing. Writer handles request `WRITE_DAC` opportunistically; ordinary data writes retain their previous access fallback if that right is unavailable.
- The FUSE Setattr path emits this operation only when private ACL, ACL-version, and change capabilities are all negotiated. Unix authorities explicitly reject this Windows-only operation. Recovery inspection reports `privateAclMatches` when the current object matches the requested private result; it does not automatically acknowledge or replay an interrupted ACL change.
- This is a one-way privacy-tightening primitive, not arbitrary ACL editing, ACL restoration, POSIX chmod equivalence, or effective-access evaluation. Existing child objects are not recursively rewritten; directory inheritance applies to future descendants according to NTFS inheritance rules. Windows runtime acceptance remains pending.


### 2026-12-01 — NTFS atomic destination replacement (implementation increment)

The Windows native writer now has a distinct `atomic-destination` path. On
Windows 10 RS1 (build 14393) and later, it uses handle-relative
`FileRenameInfoEx` with `FILE_RENAME_REPLACE_IF_EXISTS` and
`FILE_RENAME_POSIX_SEMANTICS`. NTFS performs the public destination switch as
one namespace operation; existing read handles to the displaced destination
remain valid, while subsequent opens of the destination resolve to the new
file. The source and destination parent handles remain pinned, and the
operation rejects unsupported Windows builds, non-regular files, multiply
linked inputs, metadata/version conflicts, read-only destinations and sharing
conflicts. The private state/quarantine directory must be on the same NTFS
volume as the workspace.

Before publication, the old destination is given one private hard-link name
under its operation UUID. The public destination remains present during this
preparation. The native authority permits a regular file with exactly two
links only when the private quarantine contains exactly one matching UUID
entry for that identity; unrelated or multiply-linked files remain outside
the authority boundary. The backup link is reduced to one link after the
atomic rename. Existing readers are preserved by POSIX rename semantics; new
readers see the replacement. The old object remains available in quarantine
for the existing retained-object recovery workflow.

The journal records the four immutable phases: `retain_started`, `retained`,
`publish_started`, and `published`. Offline recovery now distinguishes a
pre-backup observation, a linked backup with the original destination still
present, an atomic publication observed without a final receipt, a fully
published finalizable receipt, a deliberately discarded backup with the
original destination unchanged, and conflicting/unavailable evidence. A
matching live layout alone never proves that publication happened. The
existing `finalize-published` command may repair only a complete four-phase
receipt with matching live identities and a fresh observation digest. The new
Windows-only `discard-atomic-backup` command removes only a verified duplicate
private link when the original destination is still present and the source is
untouched; it requires explicit acceptance, a fresh digest and an operator
note, then verifies and acknowledges the post-cleanup state. Neither recovery
path replays or rolls back the rename.

`replace-atomic-destination-v1` is advertised only when the running Windows
kernel meets the FileRenameInfoEx version gate. The Linux FUSE replacement
policy prefers the atomic mode when the capability is present and retains the
existing explicit staged fallback for older Windows peers. The Unix authority
keeps its native exchange implementation and does not change semantics.

Source formatting, Windows/Linux AMD64 package builds and Windows/Linux test
binary compilation passed on the Mac development host. The Windows-specific
NTFS tests cover version gating, existing-reader continuity, old/new pathname
visibility, retained backup identity, journal phases and explicit backup
discard, but they have only been cross-compiled. No Windows runtime, real NTFS,
crash-injection, WSL FUSE/Bubblewrap or end-to-end acceptance has run yet.
This is an implementation milestone, not a production certification; those
runtime gates remain open. The implementation does not claim a compare-and-swap
guarantee against privileged local actors or complete POSIX ACL/mode parity.

### 2026-12-01 — WSL2 supervisor crash-fenced launch protocol v4

The WSL guest supervisor now uses protocol/state version 4. The previous v3
launch sequence wrote `launch-intent.json` and then called `Popen`; a worker
could die after the kernel created bubblewrap but before the worker persisted
a PID/namespace witness. Recovery correctly refused to infer termination,
but that crash window could leave a job permanently unresolved.

Version 4 closes the dispatch gap with a gated fork/exec sequence:

1. The worker forks the bubblewrap launcher while it is blocked on a private
   pipe gate. No command can be dispatched while the gate is closed.
2. The parent verifies the child's PPID, PID namespace and start-time identity,
   opens a pidfd for that exact child, and durably publishes the launcher PID,
   start time, boot ID and PID-namespace identity.
3. Only after the launch-intent file and its containing directory are synced
   does the worker release the one-byte gate. The child sets
   `PR_SET_NO_NEW_PRIVS` and `PR_SET_PDEATHSIG(SIGKILL)` before the gate and
   verifies its parent is still the expected worker. The no-new-privileges
   setting keeps the death signal across exec even if bubblewrap has file
   privilege metadata; the execution still requires the already-probed
   unprivileged user-namespace path.
4. If the worker dies before the intent, the gate closes and exec never occurs.
   If it dies after release, the kernel kills the exact bubblewrap launcher;
   bubblewrap's `--die-with-parent` contract retires the sandbox process tree.
   The live worker itself retains a pidfd and uses that pinned handle for
   exceptional cleanup; recovery never sends a signal to a numeric PID read
   from disk.

Recovery now requires a kernel-confirmed launcher exit in the same boot and
PID namespace. If a namespace witness was already recorded, it additionally
requires the namespace-init process to be gone. A live or inaccessible PID,
PID-namespace mismatch, malformed witness or uncertain identity remains
unresolved. A kernel reboot remains a separate retirement proof. The new
protocol therefore converts the old missing-witness crash window into a
verifiable launcher-lifetime record without weakening the fail-closed rule.

The Windows host now advertises supervisor v4 only after probing pidfd,
`pidfd_send_signal`, `PR_SET_NO_NEW_PRIVS`, `PR_SET_PDEATHSIG` and the required
bubblewrap options. The shared WSL state root deliberately remains at its v3
path because the independent PTY v1 supervisor still stores its state there.
Only non-interactive execution state moves into a private `execution-v4`
subdirectory. New job metadata carries an explicit protocol version 4, and the
protocol version is included in v4 execution fingerprints while omitted for
legacy v3 fingerprints. Old v3 jobs are never routed into the new subdirectory:
the host retains a read/cancel-only v3 compatibility path against the original
state root. That path keeps the original stricter witness-only crash recovery;
a missing v3 namespace witness remains unresolved, and no new v3 jobs can be
started. Existing v3 terminal receipts can also be read locally when their
NTFS stdout/stderr spools exactly match the receipt and the persisted execution
fingerprint still matches the current authority identity. The PTY v1 state
path and independent mount-health receipt schema remain unchanged.

Added Linux-only Python tests for pre-dispatch crash recovery, live-launcher
non-interference, v3/v4 recovery predicates, namespace-witness retirement and
parent-death signal survival across exec. Added Go tests for v3/v4 fingerprint
separation, metadata-bound receipts, legacy read/cancel routing and local-only
terminal draining. Python syntax and unittest discovery passed on the Mac host
(the Linux-only repository tests were skipped there). Separate Linux 6.18
kernel harnesses exercised the v4 launcher recovery predicates, the v3
witness-only compatibility predicate, and parent-death signal survival across
exec. This is not a WSL2 acceptance run: no connected Windows/WSL machine is
currently available, and real WSL bubblewrap, FUSE, cancellation, crash
injection and end-to-end tests remain required before production certification.

### WSL v4 creation and mount retirement fences (2026-12-01)

- Before creating a v4 guest job directory, persist a fingerprint-bound creation reservation under the guest admission lock. Remove and sync that reservation only after the private spool, worker lock and epoch are durable, before fork. If interrupted at any earlier point, Start/Cancel/Snapshot complete a deterministic no-launch terminal receipt, retain the reservation as a replay fence, and refuse contradictory launch evidence. The old v3 protocol is unchanged. A partial cancellation tombstone can also be completed by Snapshot.
- Connector cleanup quiesces RemoteExec admission before retiring PTY and structured jobs, while retaining journal ownership and the live mount for cancellation. Retirement retries cannot reopen command admission.
- WSL mount retirement now uses one exact-generation cleanup operation: validate the private supervisor root and mountpoint, remove only an unmounted empty directory, remove a validated health file, sync the parent, and require a retirement receipt. Absent files are accepted on replay. A successful installer response followed by a native helper-start failure retains a cleanup handle. A helper exit observed at readiness is rejected.
- Regression cases were added for partial guest creation, contradictory launch evidence, and RemoteExec quiescence. This increment is source implementation only; live Windows/WSL fault injection and acceptance remain pending. A failed or lost installer response before helper dispatch may still leave an unused mountpoint directory; no helper is started in that case.

### Host spool admission publication (2026-12-02)

Structured RemoteExec and owned Windows shell jobs now initialize metadata and
heartbeat in a private `.creating-job-<id>` directory. Only after the files,
ACLs and directory barriers have been verified is the directory published to
its final job ID, before any runner dispatch. Windows publication uses the
existing no-replacement WRITE_THROUGH native rename. Stages are not runnable
(the owned runner requires its final job directory name), do not consume live
job slots, and are retained for review rather than automatically removed.

New structured launch journal evidence names `private-stage-v1`. CancelLaunch
may close an interrupted intent or ambiguous launch using positive evidence of
its exact still-private stage, absence of the final directory, expected stage
entries and durable directory barriers. It never relies on a missing spool
alone or on an old-format journal record. The existing immutable termination
seal prevents replay. Existing published malformed spools remain fail-closed.
A crash before the pre-intent reservation is created leaves no journal intent.
For Windows runner protocol v1, a stale startup heartbeat plus a released
runner lease can now fence a delayed runner after final publication; legacy
spools and native Unix runners remain fail-closed. No Windows or WSL acceptance
tests have been run for this increment.

### Host runner admission arbitration (2026-12-02)

The owned runner uses the existing exclusive regular-file `runner.claim` as
its execution right. Cancellation may instead create an empty private
**directory at that exact pathname**, then sync the directory and its parent.
The two namespace operations are mutually exclusive; even an older delayed
runner using the original O_EXCL file claim cannot enter a cancelled job.
For native owned jobs, a valid directory claim without contradictory runner
or output evidence is sufficient to materialize a stable interrupted terminal
receipt. Cancellation, Watch and capacity accounting can recover this receipt
if the canceller crashes before status publication. Existing regular-file
claims are never stolen. Legacy unowned shell jobs are not covered. The v2
pre-intent reservation below separately closes the journal-before-stage gap.

WSL cancellation also attempts this host claim before calling the guest, but
continues to require the canonical guest terminal receipt rather than inventing
a competing host terminal timestamp. Claimed runner loss and a guest that
cannot be reached still fail closed. This does not yet close the journal-intent
before-stage creation gap. The implementation and regression sources compile
on macOS, Windows AMD64 and Linux AMD64; Windows test binary compilation passed.
No runtime fault injection or acceptance tests were run in this increment.

### Pre-intent host spool reservation (2026-12-02)

Structured RemoteExec now durably creates an empty private `.reserved-job-ID`
namespace before committing the launch intent, with journal evidence
`private-stage-before-intent-v2`. Only an admitted ticket may initialize and
publish that reservation. A crash before intent leaves an empty reservation:
a fresh approved request may reuse it only after journal lookup proves no
admitted launch, or cancellation may seal it as never admitted. A crash after
intent always retains positive staging evidence until atomic publication;
CancelLaunch can seal it without assuming missing files mean termination.
Version 1 stages retain their separate recovery contract. Conflicting v1/v2
stages, unexpected entries, and nonempty orphan reservations are rejected.
Old v1 intents with no positive staging evidence remain unresolved. No
unowned legacy shell execution or claimed-runner crash behavior changes.

### Windows detached runner crash recovery (2026-12-02)

New spools use `RunnerProtocolVersion=1` and contain a private, persistent
`runner.lock` file. The detached runner acquires an exclusive OS byte-range
lock before it can claim the runner slot. The Windows `runner.claim` itself
atomically contains the runner PID and process creation FILETIME, so there is
no separate PID-to-identity publication gap before command dispatch. Recovery
must acquire the same lock and wait until that exact process identity is
signaled; a stale heartbeat or a reused PID is never sufficient.

Before creating the native command process, the runner creates a uniquely
named Global Job Object with `JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE` and a bounded
active-process limit. It durably records the object name and policy before
`CreateProcess` can dispatch user code. The child is atomically assigned to
that Job Object while suspended, and only the three stdio handles are
inherited. If the runner crashes, Windows closes its last Job Object handle
and kills the entire non-breakaway process family. Recovery waits for the
runner process to exit before opening the named Job Object (so recovery does
not keep the last handle alive), verifies `ActiveProcesses == 0` or that the
named object has been destroyed, flushes output spools, and only then writes a
terminal `failed` or requested `interrupted` receipt. Missing family metadata
is accepted only because the runner protocol persists it before process
creation. Conflicting evidence remains unresolved.

WSL jobs do not use the Windows native Job Object recovery path: their Linux
guest supervisor retains its own worker lock, PID-namespace witness and
parent-death cleanup protocol. Legacy spools without runner protocol v1 remain
readable but are not retroactively declared recoverable. Native Unix detached
process-family crash recovery is still fail-closed and remains outstanding.
No runtime acceptance tests were run for this increment.

On an explicit Windows interrupt, the connector first gives the runner the
normal cancellation-marker grace period. If it remains unresponsive, the
connector may terminate only the runner process whose PID and creation FILETIME
match the durable identity record. That closes the runner's last Job Object
handle; recovery still waits for the process handle to signal and for the Job
Object family to become empty before publishing the forced-interrupt receipt.
It never terminates a PID based on the PID file alone.

### 2026-12-02 — WSL PTY supervisor crash recovery (implementation wired, not validated)

PTY preparation now starts with a fingerprint-bound creation reservation
outside the job directory and publishes a `prepared` receipt only after the
identity, request, and initial status are durable. Recovery can finish a
fully-prepared transaction or fence an interrupted partial spool as
`interrupted/no_launch`; it never replays an ambiguous partial creation.
Cancellation by UUID also durably fences a missing UUID under the same admission
lock before returning absent, so a delayed prepare cannot revive a sealed intent.

The WSL PTY guest now holds a per-terminal `worker.lock` for the complete
lifetime of its supervisor and persists a fingerprint-bound `worker-epoch`
containing the WSL boot ID, PID-namespace identity and its observer init start
ticks, worker PID/start ticks,
and the worker-lock device/inode before dispatch. Snapshot, cancellation, and
idempotent preparation run recovery under the same admission lock. Recovery
must acquire that exact worker lock non-blockingly and prove the recorded worker
process retired; a replaced lock file or a different live PID namespace in the
same kernel remains unresolved rather than being guessed dead.

The bwrap launcher is now started behind a private pipe gate. A short-lived
Python shim installs `PR_SET_NO_NEW_PRIVS` and `PR_SET_PDEATHSIG(SIGKILL)`,
checks its expected supervisor parent, and waits for the gate. The supervisor
persists the exact launcher PID, `/proc` start ticks, boot ID, and PID namespace
before releasing the gate. Thus a missing launch intent proves bwrap was never
executed; after release, supervisor death kills bwrap, and bwrap's
`--die-with-parent` contract retires its isolated PID namespace. Cancellation
and launch-gate release are serialized by the admission lock, so a cancellation
that wins admission cannot race into command execution.

When bwrap reports the namespace init, the guest opens a pidfd and persists a
fingerprint-bound namespace witness. Normal completion requires the launcher receipt and stream drain, and the
observed namespace init pidfd must report exit. Crash recovery requires the
worker lock to be released, then either a changed WSL boot ID, proof of no
launch intent, or retirement of both the exact launcher and witnessed namespace
init. A missing namespace witness after dispatch remains unresolved within the
same boot: parent death alone is not a teardown receipt. Global procfs scans
are not used as proof because visibility and permissions vary. PID reuse is checked with pidfds and start ticks;
no recovered numeric PID is ever signalled. Recovery publishes an auditable
`recovery-proof.json` and a terminal receipt. A recovered launched PTY is
reported as failed with incomplete output, never as a clean exit. Legacy PTY
records without the new worker epoch and lock remain unresolved rather than
being guessed dead.

**Validation status:** source and protocol changes only. Python syntax
compilation, Go builds, Windows cross-builds, WSL runtime execution, real
ConPTY interaction, FUSE/Bubblewrap crash injection, and deployment are still
acceptance gates. Full tests remain intentionally deferred until implementation
work is complete.

Both embedded WSL supervisors now use a cached zlib/base64 source argument
with an explicit size budget, and the Windows bridge checks the full quoted
UTF-16 command line before starting wsl.exe. This avoids the CreateProcessW
32767-unit limit without a guest-side installation or altering PTY stdin.

### WSL command admission after namespace witness (2026-12-02)

Both structured execution v4 and PTY v1 now use two launch gates. The existing
launcher pipe controls bwrap dispatch. A second trusted Python entry point
inside the sandbox waits for a fingerprint-bound release record in a dedicated
read-only mounted directory; it refuses missing or invalid records and times
out without invoking the user's executable. The supervisor writes the release
only after validating and durably publishing the namespace-init witness, under
the same admission lock as cancellation. No shell evaluation is introduced.

The bwrap invocation carries a separate exclusive open-file-description flock
through `--sync-fd`, retained by bwrap's namespace setup/reaper rather than the
user command. New launch records bind the lock and command-gate directory to
their original device/inode identities. For a missing witness in the same boot,
recovery must establish the exact launcher has retired, the original sandbox
lock can be acquired, and no release record exists. Only then may it publish
`sandbox-not-admitted` (failed, conservative incomplete-output receipt). This
proves no user command was admitted, not a clean exit of the trusted setup.
If a release exists, recovery still requires the actual namespace witness and
init retirement. Older launch records lacking both witness and gate evidence
remain unresolved; they are not retroactively assigned the new proof.

The structured worker epoch also now binds the original worker-lock inode and
the observer PID namespace init start ticks for newly admitted jobs. Both
supervisors reject invalid pidfd poll results. Regression sources cover lock
inheritance, replacement, a release without witness, old v4 fail-closed and new
gated recovery. The runtime contract relies on bwrap's `--sync-fd` behavior
(e.g. Debian bubblewrap 0.8.0 source, PID 1 keeps the fd and command closes it).
Real WSL2 crash injection and ConPTY/FUSE acceptance remain mandatory before
production certification. No forced WSL distribution restart is introduced.

If a setup process survives the original worker and launcher, the new recovery
path may reconstruct a missing namespace witness using positive kernel evidence:
original bwrap binary device/inode, exact per-job gate argv, sandbox-lock fd
identity, nested namespace PID 1, and identity revalidation around pidfd_open.
Only a unique matching process may be signalled through its pinned pidfd;
existing witnesses are also checked against the original bwrap contract before
active retirement. Launcher retirement uses its persisted start time, namespace,
binary and exact gate argv. No process is signalled by numeric PID. A missing
or unreadable proc entry is never absence proof. Kernel access restrictions,
permanently stuck tasks, or contradictory/missing legacy evidence remain
fail-closed; no unrelated distribution is stopped. Before command release the
supervisor verifies the namespace pidfd is live and the inherited sandbox lock
is still held, and new witnessed recovery also requires that lock to retire.

### NTFS atomic replacement recovery admission closure (2026-12-02)

Windows atomic replacement already uses native handle-relative FileRenameInfoEx
with a retained private hard-link backup; this increment does not reimplement
that mechanism. It closes recovery admission gaps. Generic `recovery ack`
for an atomic destination replacement now rejects a surviving duplicate link
or conflicting/unavailable observations, and directs the operator to
`discard-atomic-backup` where the reviewed pre-publication layout permits it.
Acknowledgement of coherent single-link layouts retains the original intent or
ambiguous outcome, rather than manufacturing causality or replaying a rename.
The Windows recovery path pins every present file with share-read-only handles,
validates the exact metadata and link count, flushes the pinned parent and
quarantine directories, and rechecks the reviewed observation digest before
committing the reconciliation. Atomic four-phase `finalize-published` uses the
same live-layout guards and requires the exact published metadata version,
including ChangeTime, rather than a same-size/mtime approximation.

Duplicate backup discard now pins the untouched source, preflights directory
flushes, and applies FileDispositionInfoEx DELETE|POSIX_SEMANTICS to the exact
private link handle. Compatible reader handles remain readable. No legacy
delete-pending fallback, READONLY override, rename replay, or deletion of the
public destination is introduced. After closing the deletion handle, both the
destination parent and quarantine are flushed, the original source and
single-link destination are re-observed, and the same guarded acknowledgement
commits. A crash after deletion but before acknowledgement (even before the
phase-2 retained receipt was recorded) is recognized as a coherent observed
layout, and can be acknowledged after a fresh inspection. Phase-4 publication
followed by the old layout is contradictory, never an inferred rollback.

Regression sources cover phase-1 cleanup, multiply linked source rejection,
contradictory published receipt, modified ChangeTime, generic-ack rejection of
an active duplicate backup, and reader continuity during native link discard.
macOS/Windows source builds and Windows/Linux test binary compilation passed;
no runtime tests, deployment, or production NTFS acceptance were performed.
This contract is cooperative-authority scoped: it does not establish an
exclusive kernel lock on absent pathnames or arbitrary privileged local actors.
Arbitrary NTFS ACL editing and full POSIX mode parity remain separate work.

### Native host runner lifecycle protocol v2 (2026-12-02)

Native Linux and macOS structured jobs now select runner protocol v2. Windows
continues to use its existing protocol-v1 Job Object implementation. WSL jobs
remain a separate guest-owned lifecycle and must be confirmed by the guest
supervisor receipt; a Windows Job Object around `wsl.exe` is never accepted as
proof that the Linux guest family exited.

- **Linux:** native jobs require a delegated cgroup-v2 subtree with writable
  `cgroup.kill` and `cgroup.procs`. The runner first checks the current process
  cgroup for a usable delegated subtree; `AIH_RUNNER_CGROUP_ROOT` can select an
  explicit delegated path. Admission fails closed when neither is available.
  A per-job cgroup is created before user code is released from its launch
  gate. The durable family receipt binds the cgroup name, root, boot ID, device
  and inode. Cancellation and crash recovery use `cgroup.kill` and wait for
  `cgroup.events populated=0`. A `reserved` receipt without a durable inode is
  never used to remove a cgroup path; ambiguous paths remain unresolved.
- **macOS:** native jobs use a dedicated process group, a gate that withholds
  user-code dispatch until the process identity receipt is durable, the
  `kern.bootsessionuuid` boot identity, and the process leader start time from
  `KERN_PROC_PID`. Recovery verifies the exact group leader when present and
  waits until the group has no live members. Zombie entries are treated as
  non-executing. The process-group receipt survives runner termination and is
  reconciled before a terminal status is published.
- **Windows:** native jobs retain the suspended `CreateProcess` + Job Object
  assignment path with `KILL_ON_JOB_CLOSE`, exact runner creation-time
  identity, and active-process accounting. No fallback to an uncontained
  `exec.Start` is permitted.
- **WSL:** guest process-family authority remains in the Linux supervisor
  protocol. Host bridge loss, guest recovery, and guest terminal receipts are
  not inferred from the Windows host runner's lifetime.

The macOS process-group implementation is a lifecycle boundary, **not** a
kernel-enforced sandbox. A command that deliberately creates a new session or
otherwise escapes its process group can outlive that group. If an escaped
process retains inherited output pipes, the runner returns unresolved after
`WaitDelay`; a daemon that deliberately redirects its streams may not be
observable from the process-group boundary. Do not use this mechanism as a
security boundary for hostile code. Linux cgroup-v2 and Windows Job Objects
provide the stronger kernel-owned family containment available on those
platforms.

The local macOS runtime harness exercises normal completion with a background
child, timeout cancellation, runner-crash recovery, PID-reuse rejection, a
reserved/no-dispatch receipt, and a crash before the family receipt exists.
The local Linux harness covers `/proc` runner identity, cgroup event parsing,
delegated-cgroup crash recovery, and the reserved-cgroup inode gap, but has not
been executed on a Linux host in this session. These harness files are kept
local and are not added as versioned test cases under the repository policy.
Cross-compilation is not runtime acceptance: Linux delegated-cgroup runtime,
Windows Job Object execution, and real Windows/WSL2 guest fault injection
remain required on their respective hosts.

#### 2026-12-02 local validation and review record

- macOS: `go test -count=1` and `go test -race -count=1`
  for `internal/adapters/workspaceconnector`; `go vet` for that package;
  `go test -count=1` and `go vet` for `internal/host/aihserver` — all passed.
- Full `cmd/aih-server` builds passed for macOS ARM64, Linux AMD64, Linux
  ARM64, and Windows AMD64.
- The lifecycle package test binaries cross-compiled for Linux AMD64, Linux
  ARM64, and Windows AMD64. These binaries were not executed on those targets.
- Review corrections: Windows spool pruning now requires the platform-aware
  terminal proof; Windows `ControlVersion=1` retains Job Object proof even
  with legacy protocol metadata; macOS protocol-v0 jobs do not claim the v2
  process-family proof.
- Runtime gates still open: Linux cgroup-v2 delegated-subtree execution and
  crash recovery; Windows Job Object cancellation/recovery on a real host;
  WSL2 guest supervisor disconnect/restart/fault-injection acceptance.

Evidence logs and build hashes are retained locally under
`.test-artifacts/remote-runner-lifecycle-20261202/final-review/`. No production
service was deployed and no Windows/Linux/WSL2 runtime acceptance is claimed.

### 2026-12-02 — current managed Mac authority / AWS FUSE acceptance

Source baseline 4d354dcd2edaddb229778ee684629734a05e0f79. The native runner
and SSH proxy closure was integrated into main and pushed. The separate
Mac authority and AWS ARM64 Hub acceptance binaries were rebuilt from
that baseline. The test used the existing authenticated SSH connection
with strict host-key checking and an isolated temporary workspace,
enrollment, Hub database and execution state. No production service or
provider account was changed.

The first run reached live authority admission and mandatory mount lease
negotiation, but AppArmor denied a mount under /var/tmp. Kernel audit
identified failed mntpnt match for the fusermount3 profile. The same
isolated acceptance was rerun using /tmp, an existing explicitly allowed
mount location. AppArmor, mount flags, permissions and authority checks
were unchanged; no elevated execution or policy exception was used.

Second run: 10 PASS, both completion markers, exit 0, 97.32 seconds.
AWS mounted the Mac root with the managed native workspace API and
read Mac-only bytes. Exclusive create, write, sync and close were
independently verified against Mac APFS. A Mac-side edit generated a
Darwin native watch delivery acknowledged on AWS; AWS read the new
bytes. A structured terminal launched uname -s on the Mac and returned
Darwin with exit 0. The Hub disconnected the connector; a new
authenticated session retained the same connector identity. The
existing FUSE mount recovered reads and admitted a new write that the
Mac independently verified. No mirror or fallback filesystem was used.

Evidence (local, ignored): .test-artifacts/native-runner-closure-20261202/
cross-machine/live.log and live-apparmor-denied.log, hub.go and mac.go.
Standalone real-machine acceptance programs are not committed test cases.
Scoped self_review: matched the ten PASS lines and both completion
markers, confirmed exit 0 and checked the code baseline. Independent
reviewer unavailable. No claim of a native AGY/Claude/Codex provider
inference run, full Linux inotify fidelity, hostile-code sandboxing,
WSL guest supervisor fault-injection, desktop VM validation, soak or
comparative performance acceptance. Those remain separate runtime gates.

### 2026-12-02 — AGY managed hook and failed-start retirement

The native AGY controller formerly issued hook lookup/mutation/outcome RPCs
without a mount lease, although new native grants require lease-v2 admission.
Managed hook installation and recovery now open a short-lived independent
lease through the same root- and connector-bound lease implementation as the
FUSE mount, with renewal and explicit close. Install receives the exact
identity of the already-admitted mount. New hook receipts also persist
ConnectorID; legacy receipts retain the existing workspace/root/parent
journal checks. No permission expansion or blind mutation replay.

A real AWS ARM64 / Mac APFS exercise exposed a separate registry bug:
returning a typed nil HarnessHandle from a failed adapter startup caused
Close to panic and obscure the original failure. The registry rejects both
ordinary and typed nil adapters/handles, while still closing nonnil partial
handles and the workspace on error.

Actual rerun using enabled AGY account #1 and gemini-3-flash: authenticated
Mac authority and mandatory lease admitted; the managed hook installed;
AGY ACP startup failed; recovery completed; Mac independently confirmed
the hook was removed. The original failure was returned without the
registry panic. A separate AWS-local ACP diagnostic using the same
existing projection and binary completed initialize and session/new,
without model inference. The mounted ACP startup failure is still open;
do not count AGY file edit, terminal routing, or session resume as passed.
The first upload attempt was interrupted by SSH reset; failure logs kept.

Evidence (ignored local artifacts):
.test-artifacts/native-runner-closure-20261202/harness/agy-live.log,
agy-typed-nil-failure.log and agy-transfer-failed.log. Final Linux ARM64
and AMD64 CLI builds, Linux arm64 vet for native modules and CLI, and
existing Hub/Connector/Server regression passed. No new versioned test
cases. Scoped self_review (lease scope, cleanup ordering, typed nil,
account and mount separation), independent reviewer unavailable. No
credentials copied, production deployment or provider configuration change.


### 2026-12-03 — live AWS AGY on Mac native workspace

The isolated native ACP startup fix is c94e9b73. It separates the
non-isolated OS process cwd from the ACP workspace cwd and defaults only
native ACP handshake budgets to 120 seconds (explicit budgets unchanged).
No mount metadata TTL, lease, filesystem trust, permission broker or
strict isolation policy was relaxed. Existing local ACP defaults are unchanged.

Real AWS ARM64 / Mac APFS acceptance used the authorized existing AGY
account projection and a scratch Mac-only workspace, mandatory mount
lease, real FUSE and managed command bridge. The first bounded run
reached model selection but rejected the unavailable gemini-3-flash;
AGY advertised gemini-4-hydrogen. The second run used that advertised
model for the fixture only. Native startup completed in 23.290 seconds.
AGY read a freshly generated Mac-only marker, edited the target file
with exact matching bytes independently checked by the Mac authority,
and ran uname -s through one owned remote execution call, returning
Darwin. The prompt ended with end_turn. Hook recovery cleared the
receipt and the Mac independently confirmed hook removal. Both
AGY_NATIVE_E2E_PASS and MAC_AUTHORITY_LIVE_PASS were emitted; the outer
runner exited 0 (139.39 seconds including transfer and teardown).
The SSH forwarding channel reported connection refused during teardown
after the Hub closed; this is not a claim of fault-free shutdown.

Existing ACP, workspace connector and Hub regression suites passed;
Linux ARM64 vet passed. No new committed tests or production deployment.
Evidence: .test-artifacts/native-session-cwd-20261202/harness/agy-native-hydrogen.log,
hydrogen-rpc-summary.txt and native-start-review.txt in the isolated worktree.
Metadata RPC median was approximately 0.3s over the existing SSH relay;
this is not low-latency or VS Code Remote SSH comparative acceptance.
Strict isolation, independent provider harnesses, native Windows/WSL2
and Ubuntu Desktop runtime, longer soak and comparative performance
remain distinct gates. Scoped self_review, independent reviewer unavailable.

### 2026-12-03 — acknowledged managed mount retirement

Native workspace shutdown previously canceled and unmounted FUSE without
joining its asynchronous lease retirement. The owner could close the
transport before the final cleanup RPC. Managed data RPCs now inherit
mount cancellation; lease-close keeps an independent bounded context.
An authority response with closed=false means draining, not retirement.
The client polls the idempotent close within its three-second budget and
returns errors instead of declaring an unacknowledged retirement.
Native workspace (including failed admission), mount-only CLI, and WSL
broker shutdown now wait for the close result with a bounded deadline.
Short-lived hook operation leases propagate close errors as well.

Live AWS ARM64 / Mac APFS acceptance on isolated scratch root, mandatory
lease and existing authenticated SSH transport: actual read/write/sync,
native watch delivery, structured uname -s on Mac, hook install/recover
independently verified by Mac, three distinct lease opens and three
confirmed closes before return, and subsequent lookup with each retired
lease rejected as mount_lease_expired. Workspace.Close took 1056ms.
The fixture stopped the connector before terminating the Hub, and both
MANAGED_SHUTDOWN_LIVE_PASS and MAC_AUTHORITY_LIVE_PASS were emitted;
exit 0 in 52.48 seconds. This validates normal retirement, not every
possible transport loss or ambiguous-open expiry path.

Existing ACP/connector/Hub regressions passed; Linux arm64 vet of native
mount, workspace, CLI and WSL broker passed; four CLI/RemoteFS builds
(arm64/amd64) passed. No new committed tests. No TTL, security or
authority consistency changes. WSL broker was compiled, not rerun on
Windows in this exercise. Scoped self_review, independent reviewer
unavailable; no production changes. Evidence:
.test-artifacts/native-session-cwd-20261202/shutdown/live.log and
regression.log. No WAN performance improvement claimed.

### 2026-12-03 — managed Codex executable admission and native protocol

Existing AWS ARM64 Codex 0.172.0 and 0.173.0 installations both executed
--version, but their binaries had mode 0775 and failed native executable
trust admission. The manual install and automatic upgrade paths now call
Transaction.PrepareNative before candidate version/app-server verification.
It limits Unix permission hardening to the transaction's private, owner-
controlled staging generation and single-link regular executable, rejects
setuid/setgid, and removes group/other write bits via the opened file.
Activation validates the hardened mode again; original selections and
rollback generations are not modified. Windows ACL behavior is unchanged.

Real AWS/Mac fixture: copied only the existing public package manifests and
actual 0.173.0 executable into a new isolated managed transaction. Verified
0775 before and 0755 after preparation, real --version and app-server boot,
scratch activation and digest-verified Current selection, original executable
unchanged. No fresh npm download or production activation claimed.
The real native Codex adapter admitted a Mac-backed FUSE thread with the
gpt-6.2-astra model parameter, read-only sandbox and no local environments.
Startup 10082ms; Mac-only marker readable through the admitted FUSE mount;
lease acknowledged closed; connector stopped. CODEX_NATIVE_PROTOCOL_LIVE_PASS
and MAC_AUTHORITY_LIVE_PASS, outer exit 0, 49.90s.
The thread used a dedicated empty profile without authentication; this is
protocol admission, not real model inference or Codex-directed file mutation.
Existing account #2 projection resolves but has nonempty config.toml
including project trust settings; the native adapter continues to reject
it. No credentials copied, no production config cleared, no trust relaxation.

Existing providercliupgrade/toolkit regression and Linux ARM64/Windows AMD64
vet passed. No new committed test cases. Scoped self_review; independent
reviewer unavailable. Evidence in ignored .test-artifacts/native-session-cwd-20261202/
codex-protocol/hardened-live.log and unsafe-executable.log. WAN metadata
performance was not changed.


### 2026-12-03 — Linux nsfs mount-table compatibility (R04/R08, D11)

The writable authority rejected legitimate local filesystems on hosts with
unrelated Docker network namespace mounts: Linux mountinfo can legitimately
expose an opaque nsfs source root (e.g. net:[...]), not an absolute path.
The parser now retains those entries. The selected native authority mount
must still have an absolute root; nested mounts and same-device aliases
with opaque or overlapping roots still fail closed. Native filesystem
allowlist, mount identity, journal and write fencing are unchanged.

Validated source: 24e2d4e93832192fe49226cedf480de8402a275f.
Mac ARM64: three existing Go package regressions (remotefs,
workspaceconnector, wslhost) and go vet exit 0. Real AWS ARM64 Linux: three
nsfs mounts, same uncached Go package regressions and vet exit 0, plus 14/14
existing Python supervisor checks. Real physical MacBookPro12,1 (Ubuntu
x86_64): one nsfs mount, scratch directories on actual ext4 rather than
tmpfs, SHA-256 verified AMD64 RemoteFS test binary, full existing package
regression exit 0. All three writer recovery checks passed on both Linux
machines. No new versioned test cases, Docker/network/production settings
or security policy changes. The temporary MacBook test artifact was removed.
The AWS run used TMPDIR=/var/tmp. These are filesystem compatibility and
existing regression results, not a new end-to-end FUSE/WSL or power-loss
acceptance. Scoped self-review/plan-check: verified absolute selected root,
same-device ambiguity rejection, nested mount rejection and unchanged
allowlist; no independent review result, no production deployment.

Evidence on Mac mini:
.test-artifacts/linux-mountinfo-closure-20261203/{BUILD_COMMIT,
mac-regression.log,aws-regression.log,macbook-environment.log,
macbook-native-regression.log,macbook-artifact.sha256}.
Original side-branch evidence remains historical; this entry supersedes
the open D11 integration gate when merged into main.

D11 regression follow-up: the tracked Linux RemoteFS tests now explicitly
cover (1) an unrelated nsfs mount with an opaque `net:[...]` root being
ignored, (2) a same-device opaque-root alias being rejected, and (3) an
opaque root on the selected authority mount being rejected. The complete
`internal/adapters/remotefs` Linux ARM64 test binary was cross-built on the
Mac mini, copied to the real AWS ARM64 host, and executed natively; all
package tests passed, including all three new cases and writer recovery.
Evidence: `.test-artifacts/linux-mountinfo-closure-20261203/
aws-nsfs-regression.log` (SHA-256
`c481ed383aba955819fe4857114e66c278d99f9dab6b9fce29ff2de2152b6d0b`).
The earlier physical Ubuntu MacBook run validates the mountinfo parser and
writer regressions on x86_64; this follow-up's three newly tracked cases
were executed on AWS ARM64, not claimed as separately rerun on the MacBook.
