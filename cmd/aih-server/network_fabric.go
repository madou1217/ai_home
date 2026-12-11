package main

import (
	"net"
	"net/netip"
	"strings"

	"github.com/madou1217/ai_home/internal/host/aihserver"
	"github.com/madou1217/ai_home/internal/runtime/networkfabric"
)

type resolvedFabricEnv struct {
	enabled              bool
	autoEnabled          bool
	p2pEnabled           bool
	p2pBindIP            string
	p2pBindIPv6          string
	quicListen           string
	clipboardQUICListen  string
	bulkTCPListen        string
	bulkTCPSessionListen string
	bulkQUICListen       string
	bulkMaxMiB           string
	bulkMinFreeMiB       string
	bulkRelayEnabled     bool
	relayAdvertise       string
	rendezvousAdvertise  string
	relayListen          string
	rendezvousListen     string
	rendezvousListenIPv6 string
	probeListen          string
	clipboardListen      string
	discoveryInterface   string
	discoveryIP          string
}

// resolveNetworkFabricEnv resolves Fabric + P2P startup options.
//
// Default behavior: when AIH_NETWORK_FABRIC_ENABLED is unset, Fabric P2P and
// multi-transport clipboard listeners are enabled automatically using ephemeral
// (:0) ports on the host's verified physical outbound interface (or loopback if
// no physical interface is present). Explicit AIH_NETWORK_FABRIC_ENABLED=0 opts
// out cleanly, and explicit AIH_NETWORK_FABRIC_* flags are preserved verbatim.
func resolveNetworkFabricEnv(runtime commandRuntime) resolvedFabricEnv {
	lookup := func(key string) (string, bool) {
		val, ok := runtime.lookupEnv(key)
		return strings.TrimSpace(val), ok
	}

	rawEnabled, hasEnabled := lookup("AIH_NETWORK_FABRIC_ENABLED")
	rawP2P, hasP2P := lookup("AIH_NETWORK_FABRIC_P2P_ENABLED")
	res := resolvedFabricEnv{
		p2pBindIP:            firstEnv(lookup, "AIH_NETWORK_FABRIC_P2P_BIND_IP"),
		p2pBindIPv6:          firstEnv(lookup, "AIH_NETWORK_FABRIC_P2P_BIND_IPV6"),
		quicListen:           firstEnv(lookup, "AIH_NETWORK_FABRIC_QUIC_LISTEN"),
		clipboardQUICListen:  firstEnv(lookup, "AIH_NETWORK_FABRIC_CLIPBOARD_QUIC_LISTEN"),
		bulkTCPListen:        firstEnv(lookup, "AIH_NETWORK_FABRIC_BULK_TCP_LISTEN"),
		bulkTCPSessionListen: firstEnv(lookup, "AIH_NETWORK_FABRIC_BULK_TCP_SESSION_LISTEN"),
		bulkQUICListen:       firstEnv(lookup, "AIH_NETWORK_FABRIC_BULK_QUIC_LISTEN"),
		bulkMaxMiB:           firstEnv(lookup, "AIH_NETWORK_FABRIC_BULK_MAX_MIB"),
		bulkMinFreeMiB:       firstEnv(lookup, "AIH_NETWORK_FABRIC_BULK_MIN_FREE_MIB"),
		bulkRelayEnabled:     firstEnv(lookup, "AIH_NETWORK_FABRIC_BULK_RELAY_ENABLED") == "1",
		relayAdvertise:       firstEnv(lookup, "AIH_NETWORK_FABRIC_RELAY_ADVERTISE"),
		rendezvousAdvertise:  firstEnv(lookup, "AIH_NETWORK_FABRIC_RENDEZVOUS_ADVERTISE"),
		relayListen:          firstEnv(lookup, "AIH_NETWORK_FABRIC_RELAY_LISTEN"),
		rendezvousListen:     firstEnv(lookup, "AIH_NETWORK_FABRIC_RENDEZVOUS_LISTEN"),
		rendezvousListenIPv6: firstEnv(lookup, "AIH_NETWORK_FABRIC_RENDEZVOUS_LISTEN_IPV6"),
		probeListen:          firstEnv(lookup, "AIH_NETWORK_FABRIC_PROBE_LISTEN"),
		clipboardListen:      firstEnv(lookup, "AIH_NETWORK_FABRIC_CLIPBOARD_LISTEN"),
		discoveryInterface:   firstEnv(lookup, "AIH_NETWORK_FABRIC_DISCOVERY_INTERFACE"),
		discoveryIP:          firstEnv(lookup, "AIH_NETWORK_FABRIC_DISCOVERY_IP"),
	}

	if hasEnabled {
		res.enabled = rawEnabled == "1"
		res.p2pEnabled = rawP2P == "1"
		return res
	}

	// Default-on Fabric + P2P mode when operator did not explicitly disable it.
	res.enabled = true
	res.autoEnabled = true
	if hasP2P {
		res.p2pEnabled = rawP2P == "1"
	} else {
		res.p2pEnabled = true
	}

	if res.clipboardListen == "" {
		res.clipboardListen = "127.0.0.1:0"
	}

	bindIP := "127.0.0.1"
	var discoveryAddr netip.Addr
	if out, err := networkfabric.SelectPhysicalOutbound(); err == nil && out.IPv4 != nil {
		if canBindLocalUDP(out.IPv4.IP) {
			bindIP = out.IPv4.IP.String()
			if res.discoveryInterface == "" && res.discoveryIP == "" &&
				networkfabric.ValidateDiscoveryInterface(out.IPv4.Interface, out.IPv4.IP) == nil {
				res.discoveryInterface = out.IPv4.Interface
				res.discoveryIP = out.IPv4.IP.String()
				discoveryAddr = out.IPv4.IP
			}
		}
	}

	if res.probeListen == "" {
		if discoveryAddr.IsValid() {
			res.probeListen = net.JoinHostPort(discoveryAddr.String(), "0")
		} else {
			res.probeListen = "127.0.0.1:0"
		}
	}

	if res.p2pEnabled {
		if res.p2pBindIP == "" {
			res.p2pBindIP = bindIP
		}
		if res.p2pBindIPv6 == "" {
			res.p2pBindIPv6 = "auto"
		}
		listenIP := res.p2pBindIP
		if strings.EqualFold(listenIP, "auto") {
			listenIP = bindIP
		}
		if res.quicListen == "" {
			res.quicListen = net.JoinHostPort(listenIP, "0")
		}
		if res.clipboardQUICListen == "" {
			res.clipboardQUICListen = net.JoinHostPort(listenIP, "0")
		}
		if res.bulkTCPListen == "" {
			res.bulkTCPListen = net.JoinHostPort(listenIP, "0")
		}
		if res.bulkTCPSessionListen == "" {
			res.bulkTCPSessionListen = net.JoinHostPort(listenIP, "0")
		}
		if res.bulkQUICListen == "" {
			res.bulkQUICListen = net.JoinHostPort(listenIP, "0")
		}
		if res.bulkMaxMiB == "" {
			res.bulkMaxMiB = "8192"
		}
		if _, hasRelay := lookup("AIH_NETWORK_FABRIC_BULK_RELAY_ENABLED"); !hasRelay {
			res.bulkRelayEnabled = true
		}
	}

	return res
}

func (f resolvedFabricEnv) applyToOptions(opts *aihserver.Options) {
	if opts == nil {
		return
	}
	opts.EnableNetworkFabric = f.enabled
	opts.NetworkFabricP2PEnabled = f.p2pEnabled
	opts.NetworkFabricP2PBindIP = f.p2pBindIP
	opts.NetworkFabricP2PBindIPv6 = f.p2pBindIPv6
	opts.NetworkFabricQUICListen = f.quicListen
	opts.NetworkFabricClipboardQUICListen = f.clipboardQUICListen
	opts.NetworkFabricBulkTCPListen = f.bulkTCPListen
	opts.NetworkFabricBulkTCPSessionListen = f.bulkTCPSessionListen
	opts.NetworkFabricBulkQUICListen = f.bulkQUICListen
	opts.NetworkFabricBulkMaxMiB = f.bulkMaxMiB
	opts.NetworkFabricBulkMinFreeMiB = f.bulkMinFreeMiB
	opts.NetworkFabricBulkRelayEnabled = f.bulkRelayEnabled
	opts.NetworkFabricRelayAdvertise = f.relayAdvertise
	opts.NetworkFabricRendezvousAdvertise = f.rendezvousAdvertise
	opts.NetworkFabricRelayListen = f.relayListen
	opts.NetworkFabricRendezvousListen = f.rendezvousListen
	opts.NetworkFabricRendezvousListenIPv6 = f.rendezvousListenIPv6
	opts.NetworkFabricProbeListen = f.probeListen
	opts.NetworkFabricClipboardListen = f.clipboardListen
	opts.NetworkFabricDiscoveryInterface = f.discoveryInterface
	opts.NetworkFabricDiscoveryIP = f.discoveryIP
}

func firstEnv(lookup func(string) (string, bool), key string) string {
	val, _ := lookup(key)
	return val
}

func canBindLocalUDP(ip netip.Addr) bool {
	if !ip.IsValid() {
		return false
	}
	networkName := "udp4"
	if ip.Is6() {
		networkName = "udp6"
	}
	conn, err := net.ListenUDP(networkName, net.UDPAddrFromAddrPort(netip.AddrPortFrom(ip, 0)))
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}
