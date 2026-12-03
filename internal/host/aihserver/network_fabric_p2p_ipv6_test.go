package aihserver

import (
	"context"
	"net"
	"net/netip"
	"testing"
)

func TestOpenFabricP2PIPv6RendezvousListener(t *testing.T) {
	probe, err := net.ListenUDP("udp6", &net.UDPAddr{IP: net.ParseIP("::1")})
	if err != nil {
		t.Skipf("IPv6 loopback unavailable: %v", err)
	}
	_ = probe.Close()

	p, err := openFabricP2P(context.Background(), nil, Options{
		NetworkFabricP2PEnabled:           true,
		NetworkFabricP2PBindIPv6:          "::1",
		NetworkFabricRendezvousListenIPv6: "[::1]:0",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer p.close()
	if len(p.rendezvous) != 1 {
		t.Fatalf("rendezvous listeners=%d want 1", len(p.rendezvous))
	}
	addr, err := netip.ParseAddrPort(p.rendezvous[0].Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	if !addr.Addr().Is6() || !addr.Addr().IsLoopback() || addr.Port() == 0 {
		t.Fatalf("unexpected IPv6 rendezvous address: %s", addr)
	}
	if p.local6 != netip.MustParseAddr("::1") {
		t.Fatalf("configured IPv6 bind=%s", p.local6)
	}
}

func TestOpenFabricP2PIPv6RendezvousRequiresIPv6Bind(t *testing.T) {
	_, err := openFabricP2P(context.Background(), nil, Options{
		NetworkFabricP2PEnabled:           true,
		NetworkFabricRendezvousListenIPv6: "[::1]:0",
	}, nil)
	if err == nil {
		t.Fatal("IPv6 rendezvous listener accepted without an explicit local IPv6 bind")
	}
}

func TestOpenFabricP2PRejectsIPv4MappedIPv6Bind(t *testing.T) {
	_, err := openFabricP2P(context.Background(), nil, Options{
		NetworkFabricP2PEnabled:  true,
		NetworkFabricP2PBindIPv6: "::ffff:192.0.2.10",
	}, nil)
	if err == nil {
		t.Fatal("IPv4-mapped address accepted as an IPv6 bind")
	}
}
