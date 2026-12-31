# Proxy bridge authority contract

Status: source-only contract checkpoint. `proxyBridge` does not yet have a
serving backend. A process declaring it is explicitly rejected with
`plugin_proxy_bridge_unavailable`. This is not working bridge migration,
platform qualification, permission acceptance, or independent review.
The existing bridge artifact and Python implementation are unchanged.

`permissions.proxyBridge` is a process-only object with three required fields:

| Field | Explicit authority ceiling |
| --- | --- |
| `listen.hosts` | One or both literal loopback addresses `127.0.0.1`, `::1`; no wildcard, hostname or public bind. |
| `listen.ports` | 1–16 distinct ports; `0` explicitly permits an OS-assigned port, not any fixed port. |
| `upstream.endpoints` | Up to 16 exact `{scheme,host,port}` SOCKS endpoints; no credentials, URL paths or implicit ports. `socks5h` uses remote target DNS; `socks5` explicitly permits local target DNS. Upstream hostname resolution is covered only for the declared endpoint hostname. |
| `upstream.managedRefs` | Empty or `proxy.serve.current`, reserved for the host's own local proxy-serve entry. Explicit consent covers its changing loopback port and credentials. This checkpoint does not provide that resolver. It grants no arbitrary external-file, profile, LAN discovery or service-start access. |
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
