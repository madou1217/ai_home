# Proxy bridge authority contract

Status: unqualified source candidates. The original contract-only checkpoint
explicitly rejected `proxyBridge`. A following candidate now wires a private
host-owned serving backend, original-resource retirement, canonical config CAS
and a lifecycle-only Python adapter. The child still receives no native network
rights. None of this is compiled/runtime/OS/business acceptance, permission
consent or independent approval. Historical source checkpoints remain distinct;
the following source integration does not retroactively qualify them.

`permissions.proxyBridge` is a process-only object with three required fields:

| Field | Explicit authority ceiling |
| --- | --- |
| `listen.hosts` | One or both literal loopback addresses `127.0.0.1`, `::1`; no wildcard, hostname or public bind. |
| `listen.ports` | 1–16 distinct ports; `0` explicitly permits an OS-assigned port, not any fixed port. |
| `upstream.endpoints` | Up to 16 exact `{scheme,host,port}` SOCKS endpoints; no credentials, URL paths or implicit ports. `socks5h` uses remote target DNS; `socks5` explicitly permits local target DNS. Upstream hostname resolution is covered only for the declared endpoint hostname. |
| `upstream.managedRefs` | Empty or `proxy.serve.current`, reserved for the host's own local proxy-serve entry. Explicit consent covers its changing loopback port and credentials. Targets retain remote-DNS semantics even though the current producer emits a `socks5://` URL. The contract/configuration checkpoints alone do not provide that resolver; the later native-reader source candidate is described below. It grants no arbitrary external-file, profile, LAN discovery or service-start access. |
| `targets.allTCP` | `true` explicitly covers all TCP addresses and ports, including loopback and LAN; `authorities` must then be empty. This is not inferred from HTTPS origins or a probe URL. |
| `targets.authorities` | With `allTCP:false`, 1–64 exact hosts, each with 1–32 distinct nonzero ports. No wildcard or subnet syntax. |

At least one upstream endpoint/ref is required. Hosts are lowercase canonical
ASCII DNS names or canonical unbracketed IP literals. Reject URL/userinfo,
wildcards, IDNA conversion, trailing dots, IPv6 zones, mapped IPv4-in-IPv6,
unspecified/multicast IPs and alternate numeric IPv4 spellings. Arrays preserve
declaration order; reordered declarations change the fingerprint. Go and SDK
normalizers emit the same fixed object-field order. Absent `proxyBridge` leaves
old permission bytes unchanged; null/boolean/empty objects are not grants.

A future host service must intersect configuration with this ceiling, verify
actual accepted permissions and the current trusted artifact, and bind native
resources to the exact published generation/instance and epoch. An operation's
`confirmed:true`, a config/secret value, or parser success cannot supply that
admission. After an RPC ends, its parent must not become an immortal authority.
Listener/dial/relay resources and original completion receipts must outlive
bounded cancellation observations until genuinely collected.

The fixed logical managed source still requires bounded safe host-side
resolution and dynamic rotation, with no secret values projected to the plugin.
Arbitrary `socksUrlFile` migration remains open; do not silently reinterpret an
external path as the managed ref. Start/stop/restart/status/probe/autostart,
CONNECT and absolute-form HTTP forwarding, generation publication/retirement,
platform builds, real informed consent and business acceptance remain open.

## Configuration/private preparation follow-on

At the configuration checkpoint, the control preparer projects the existing verified signed artifact and
actual accepted fingerprint into a private preparation object. It is not a
serving-generation owner. The later integration permits only the private host
service, while keeping the child sandbox network-denied.
Configuration is intersected with the ceiling: exact loopback host/port, one
static SOCKS URL or one declared managed ref, no ambiguous dual source, no
unknown fields, no external-file aliasing and no silently truncated credentials.
An empty upstream remains representable as unconfigured, not a successful start.

The managed-entry wire decoder accepts bounded v1 producer data and requires
an exact loopback endpoint. The actual current producer emits `socks5://`; the
logical bridge ref explicitly preserves upstream/remote DNS rather than enabling
local target resolution. PID/timestamp fields are format metadata only, never
liveness or resource-collection evidence. At that configuration checkpoint there was no native file resolver, rotation
observation, dial, listener or publication/retirement backend.

The serving hook must remain after predecessor retirement and outside Runtime,
host and state locks. `ProcessHost.publish` only marks publication/epoch; it
must not bind or wait. Runtime's lifecycle-v1 `published` phase already follows
predecessor retirement and requires an actual `{ok:true}`. A bridge must opt in,
start there (not in prepare/activate), and acknowledge only a genuinely serving
listener. Failure/revocation must keep original resources reachable and prevent
READY; a fixed-port successor must not bind before the predecessor's original
listener has been collected. These hooks have not been implemented here.

## Native current-entry reader source candidate

A following source candidate adds a Darwin/Linux-only fixed managed-entry read
owner. It has not been compiled, run, wired to a serving generation or accepted
as working business. Windows still requires a real private-ACL/reparse backend;
Unix permission bits are not presented as that enforcement.

Four global read owners include late/UNKNOWN operations. Each owns at most
three original Root handles, one original directory File and one original entry
File (or its pre-transfer raw FD), plus one 16KiB+1 arena. Reservation precedes
allocation. The exact path is host home -> run -> proxy -> entry.json; there is
no caller-selected path, watcher, last-good credential cache or retry queue.

Check owner UID, non-writable directory chain, non-symlink original identities,
private single-link regular entry, byte bound, post-read original and published
identity/size/mtime, and revalidate the parent chain after reading. Root handles
are retained. Actual entry open uses anchored kernel openat with NOFOLLOW,
NONBLOCK and CLOEXEC. Local Go source inspection found that os.Root.OpenFile
intentionally follows internal symlinks even when passed O_NOFOLLOW; it is not
used as an atomic no-follow boundary here. No content is read before the opened
file's identity/privacy check succeeds.

Original native read/Close may outlive a caller's context. A timeout is UNKNOWN,
not completion. Original File/raw-FD/Root Close results and done remain retained;
failed Close never releases its finite slot or becomes success on a repeated
observation. Actual use still requires the selected managed ref and a current
published-owner callback. This reader is not itself that publication admission,
SOCKS transport, listener, lifecycle or real user consent.

## Target-aware client transport source candidate

The following candidate implements the client byte path, still without a
published listener/control adapter or any runtime acceptance. A global set of
32 original clients includes pending dials, relays, file reads, native closes
and UNKNOWN owners. Client admission cannot be supplied by plugin parameters;
it needs the future exact serving-owner callback and private prepared scope.

Each original client has two64KiB header arrays, two32KiB streaming buffers and
a768B SOCKS control array. The listed32-client arrays plus four17KiB reader
arenas are below7MiB, inside the planned16MiB controlled-storage budget; Go/OS,
DNS implementation and transient allocations are not a hard RSS guarantee.
The256MiB incremental service reservation is unchanged and still unqualified.
No body is buffered in full and no short tunnel lifetime substitutes business.

HTTP input has a10s header bound,64KiB header/8KiB request-line/128-header
limits before line-array allocation. Parse absolute HTTP or explicit CONNECT,
validate Host/authority, reject ambiguous Content-Length/Transfer-Encoding,
strip proxy authorization, preserve valid upgrade byte streams, and allow
HTTP/1.0 Host synthesis. CONNECT writes200 only after the actual SOCKS CONNECT
reply and a fresh current-owner/target check. No direct fallback or TLS
termination exists. Buffered post-header bytes and both relay directions are
preserved; normal EOF half-closes only the corresponding destination direction.

SOCKS dialing/handshake has one15s context. Static socks5 explicitly uses local
target DNS; socks5h and managed refs send domain addresses to the upstream.
Validate offered auth method, version/status/reserved/address frames and keep
credential bytes bounded without truncation/downgrade. Late original dial
results are stored before cancellation checks. The original sockets are each
closed once, and original file/close/relay/cancellation-callback joins determine
collection. A timeout or failed Close retains capacity and reports UNKNOWN.

This remains source-only self-review, not an independent approval, compiled
candidate, real permission grant, actual CONNECT transfer, DNS proof, long-run
acceptance, Windows readiness or H03/W9 closure. Listener/control/publication
and parent Runtime retirement integration remain mandatory next work.

## Listener/lifecycle/control integration source candidate

A following source candidate now routes the one declared network.connector of
a privately admitted bridge process into a focused Go controller. Other plugins
and protocols keep their routes. The child receives no upstream configuration
or credentials and must opt into lifecycle-v1. Its ACK alone is not service
readiness: native bind follows old-generation retirement and child published
ACK; failure cannot yield READY. No Listen/Dial/Close/Wait/trust-store read runs
under host/state locks. Existing Runtime lifecycle serialization remains intact.

Four original service owners include late Listen, Accept, overload-close,
clients, revocation monitor, native listener Close and UNKNOWN state. Accept
stores each original socket before admission; late/rejected accepts retain a
single original-close owner per service rather than an unbounded queue. Child
exit/retirement closes service admission, and a joined one-second trust monitor
also stops existing original tunnels on revocation. Fixed-port replacement waits
for the original listener, clients, relays, file reads and native closes to be
collected. Parent Runtime pending state now includes the controller/probe/service
receipts; failed/late Close cannot be hidden by nil process Stop/Dispose.

The network.connector adapter implements start/stop/restart/status and a bounded
actual SOCKS-CONNECT probe. Probe uses the same finite target-aware client owner,
records exact selected target scope, and waits for original close receipts;
it explicitly does not claim application/TLS/data acceptance. Status separates
listener existence from upstream connectivity, UNKNOWN and unconfigured state.

Authenticated configure/autostart changes are intercepted before native invoke
and applied through the existing InstanceOperator + pluginstatestore revision
CAS + ControlPreparer. Revalidate actual original digest/version/instance/accepted
fingerprint; never set acceptPermissions:true. Release the original generation
lease before replacing it to avoid self-blocked retirement. Errors preserve the
state-committed/activation-failed boundary without rolling back peer config.
There is no extra config store or in-memory-only persistence substitute.

The Python1.2.0 source is lifecycle-only. Static endpoints must fit the declared
signed artifact; the shipped example is limited to127.0.0.1:1080 socks5h plus the
explicit logical managed source. Its full TCP target grant is displayed, not
inferred from a probe URL. Generic external-file import is still OPEN, as are
Windows private-ACL/reparse handling, cross-platform sandbox qualification,
actual new-artifact consent, independent final review, compilation, actual byte
transfer/rotation/revocation/recovery, full H03/R18 and production acceptance.

A finite follow-on preserves the old upstream-rotation retry behavior: after a
managed upstream/handshake failure, close and collect the exact first original
socket/read, reread the actual fixed managed entry once, and dial again only
when endpoint/credentials genuinely changed. Preserve first-attempt error and
original receipt references. A target rejection/static upstream/unchanged entry,
expired scope, failed/UNKNOWN Close or exhausted15s shared deadline never
retries. There is no third attempt and no simultaneous second upstream socket.
This is still unexecuted source, not rotation or business acceptance evidence.

## Independent HTTP framing blocker and bounded source remediation

Actual fixed-source independent review of36d460c14 returned BLOCKED with
BRIDGE-HTTP-001: the old ordinary HTTP path forwarded unframed post-header bytes
and subsequent requests, so only the first request's proxy headers were removed.
Original report SHA256:
9c505bdcac44fea2bbb5e50ea849ed008fd4716a7667d388b20e59f180985ca5.
It is retained unchanged. No reproduction or test payload was created/run.

A follow-on source fix separates ordinary HTTP message bodies from TCP tunnels.
For ordinary HTTP forward only the exact validated Content-Length, or bounded
chunk metadata + streaming chunk payload + individually filtered bounded trailers.
No initially buffered or later second request is forwarded. Proxy credential
trailers are stripped too. Ordinary response streaming can start concurrently
for100-continue and early responses, while its complete original goroutine is
joined after the final cancellation/deadline action.

CONNECT remains an authorized raw TCP tunnel. Plain HTTP Upgrade becomes raw
only after the actual origin response is parsed, the status is101 and matching
Upgrade/Connection headers are validated and forwarded. Bounded informational
responses and buffered post101 bytes are preserved; unsuccessful/malformed
negotiation cannot enable client-to-origin raw forwarding. New finite response
header array64KiB and up/down buffered readers32KiB each raise listed storage to
below11MiB at32clients + four read arenas, still inside the16MiB planning arena;
this is not a hard Go/OS RSS guarantee. Actual compilation/runtime and independent
fixed-remediation review remain required; this section does not self-close the
independent blocker or qualify listener/control/platform/business behavior.

The first framing follow-up review (SHA256
54c4cfea64e40699ba7183cc7b17c40d4ced4fb9c1aa26eece63b5eeb8bfebdb)
confirmed BRIDGE-HTTP-001 CLOSED_SOURCE_ONLY, but remained BLOCKED on002/003:
ordinary-response terminal handling did not interrupt a blocked upstream upload,
and non101 Upgrade alternatives were over-restricted. The next source delta
expires both original input-read and output-write deadlines before completing
the downstream join; failure requests the same original Close receipt. Only
actual101 keeps singleton matching, while bounded non101 protocol-list/repeated
Upgrade fields are forwarded without enabling uplink raw relay. Negotiated
streams keep their original lifetime semantics. Original reports are immutable;
this delta still needs original independent fixed-source re-review, not author
self-closure, compilation or actual scheduling/interoperability acceptance.

## Independent service/control findings and source remediation

Actual fixed7a54 service/CAS/lifecycle review returned BLOCKED with three P2
findings. Original report SHA256:
e4e653457782c338a20db83e84da486f16766c0d12e14944e5ce12b6f0ae40d6.
It is preserved; no runtime reproduction or test case was created.

The source delta gives terminal control-RPC delivery a once-only, parent-lifetime
checked nonblocking state transition under stateMu; EOF uses the same rule.
The original IO/parser task now closes an actual readerDone receipt when its
ReadLoop fully finishes, and process retirement/policy cleanup includes that
receipt. Cleanup/Runtime exit notification is a separate observer role: the
Runtime callback takes opMu, so waiting for that callback inside the same gate
would be a self-deadlock. Native Cmd/pipes/policy/brokers stay on the original
process owner; timeout does not substitute an IO completion receipt.

Public status now preserves only parsed, nonzero-port, unzoned, non-mapped
literal loopback endpoints, while retaining existing private-IP/CIDR filtering
for other interface strings. This retains the actual native ephemeral/fixed port
without exposing an upstream credential. Schema sanitization treats enum as
semantic input: only exact127.0.0.1 and::1 literals bypass display-text address
redaction. Arbitrary enums/prose/credential data keep the existing policy.
Existing UI already renders the interface-address string; no new UI component
or style is needed for this representation. Actual page/rendering and full
control/retirement/runtime qualification remain unperformed. All three source
findings require original independent fixed-delta re-review, not author closure.
