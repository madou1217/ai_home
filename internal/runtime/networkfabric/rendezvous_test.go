package networkfabric

import (
	"bytes"
	"net"
	"net/netip"
	"testing"
	"time"
)

func TestUsableRendezvousIPSupportsBothFamilies(t *testing.T) {
	for _, tc := range []struct {
		name string
		ip   string
		want bool
	}{
		{"ipv4-loopback", "127.0.0.1", true},
		{"ipv4-public", "198.51.100.10", true},
		{"ipv4-unspecified", "0.0.0.0", false},
		{"ipv4-broadcast", "255.255.255.255", false},
		{"ipv4-link-local", "169.254.1.2", false},
		{"ipv4-proxy-fake-ip-start", "198.18.0.1", false},
		{"ipv4-proxy-fake-ip-end", "198.19.255.254", false},
		{"ipv6-loopback", "::1", true},
		{"ipv6-global", "2001:db8::10", true},
		{"ipv6-unspecified", "::", false},
		{"ipv6-multicast", "ff02::1", false},
		{"ipv6-link-local", "fe80::1", false},
		{"ipv6-zoned", "fe80::1%en0", false},
		{"ipv4-mapped", "::ffff:198.51.100.10", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := usableRendezvousIP(netip.MustParseAddr(tc.ip)); got != tc.want {
				t.Fatalf("usableRendezvousIP(%s)=%v want %v", tc.ip, got, tc.want)
			}
		})
	}
}

func TestRendezvousEndpointWireRoundTrip(t *testing.T) {
	for _, tc := range []struct {
		name string
		own  netip.AddrPort
		peer netip.AddrPort
		size int
	}{
		{
			name: "legacy-ipv4-v1",
			own:  netip.MustParseAddrPort("192.0.2.10:41001"),
			peer: netip.MustParseAddrPort("198.51.100.20:42002"),
			size: 12,
		},
		{
			name: "legacy-ipv4-magic-prefix-remains-valid",
			own:  netip.MustParseAddrPort("65.73.72.82:518"),
			peer: netip.MustParseAddrPort("198.51.100.20:42002"),
			size: 12,
		},
		{
			name: "ipv6-v2",
			own:  netip.MustParseAddrPort("[2001:db8::10]:41001"),
			peer: netip.MustParseAddrPort("[2001:db8::20]:42002"),
			size: 48,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var frame bytes.Buffer
			if err := writeRendezvousEndpoints(&frame, tc.own, tc.peer); err != nil {
				t.Fatal(err)
			}
			if frame.Len() != tc.size {
				t.Fatalf("frame length=%d want %d", frame.Len(), tc.size)
			}
			if tc.size == 48 && (!bytes.Equal(frame.Bytes()[:4], []byte{0, 0, 0, 0}) || !bytes.Equal(frame.Bytes()[4:8], []byte("AIHR"))) {
				t.Fatal("IPv6 frame sentinel or magic missing")
			}
			own, peer, err := readRendezvousEndpoints(&frame, tc.own.Addr())
			if err != nil {
				t.Fatal(err)
			}
			if own != tc.own || peer != tc.peer {
				t.Fatalf("decoded (%s,%s), want (%s,%s)", own, peer, tc.own, tc.peer)
			}
		})
	}
}

func TestRendezvousEndpointWireRejectsInvalidFrames(t *testing.T) {
	v4 := netip.MustParseAddrPort("192.0.2.10:41001")
	v4Peer := netip.MustParseAddrPort("198.51.100.20:42002")
	v6 := netip.MustParseAddrPort("[2001:db8::10]:41001")
	v6Peer := netip.MustParseAddrPort("[2001:db8::20]:42002")

	if err := writeRendezvousEndpoints(&bytes.Buffer{}, v4, v6Peer); err == nil {
		t.Fatal("mixed address families were encoded")
	}
	var frame bytes.Buffer
	if err := writeRendezvousEndpoints(&frame, v6, v6Peer); err != nil {
		t.Fatal(err)
	}
	badHeader := append([]byte(nil), frame.Bytes()...)
	badHeader[0] = 'X'
	if _, _, err := readRendezvousEndpoints(bytes.NewReader(badHeader), v6.Addr()); err == nil {
		t.Fatal("invalid IPv6 frame header accepted")
	}
	if _, _, err := readRendezvousEndpoints(bytes.NewReader(frame.Bytes()[:7]), v6.Addr()); err == nil {
		t.Fatal("truncated IPv6 frame header accepted")
	}
	var legacy bytes.Buffer
	if err := writeRendezvousEndpoints(&legacy, v4, v4Peer); err != nil {
		t.Fatal(err)
	}
	if _, _, err := readRendezvousEndpoints(bytes.NewReader(legacy.Bytes()), v6.Addr()); err == nil {
		t.Fatal("IPv4 frame accepted for IPv6 socket")
	}
	if _, _, err := readRendezvousEndpoints(bytes.NewReader(frame.Bytes()), v4.Addr()); err == nil {
		t.Fatal("IPv6 v2 frame accepted by a legacy IPv4 decoder")
	}
}

func TestRendezvousJoinRejectsDifferentAddressFamilies(t *testing.T) {
	key := relayKey{source: "source-node", target: "target-node", service: ProbeService}
	h := &rendezvousHub{
		tokens:  make(map[[32]byte]chan netip.AddrPort),
		waiting: make(map[relayKey]*rendezvousWaiter),
	}
	first := &rendezvousWaiter{
		role:     "dial",
		observed: netip.MustParseAddrPort("198.51.100.10:41001"),
		result:   make(chan netip.AddrPort, 1),
	}
	second := &rendezvousWaiter{
		role:     "accept",
		observed: netip.MustParseAddrPort("[2001:db8::20]:42002"),
		result:   make(chan netip.AddrPort, 1),
	}
	if _, err := h.join(key, first); err != nil {
		t.Fatal(err)
	}
	if _, err := h.join(key, second); err != rendezvousRejected {
		t.Fatalf("mixed-family join error=%v want %v", err, rendezvousRejected)
	}
	if h.waiting[key] != first {
		t.Fatal("rejected mixed-family peer displaced the waiting participant")
	}
}

func TestValidateRendezvousIPExplainsProxyFakeIP(t *testing.T) {
	if err := ValidateRendezvousIP(netip.MustParseAddr("198.18.0.1")); err != ErrRendezvousFakeIP {
		t.Fatalf("fake-IP validation error = %v, want %v", err, ErrRendezvousFakeIP)
	}
	if err := ValidateRendezvousIP(netip.MustParseAddr("203.0.113.10")); err != nil {
		t.Fatalf("documented test endpoint should remain usable in isolated tests: %v", err)
	}
}

func TestOpenRendezvousRejectsProxyFakeIP(t *testing.T) {
	if _, err := OpenRendezvous(netip.MustParseAddrPort("198.18.0.1:3478")); err != ErrRendezvousFakeIP {
		t.Fatalf("OpenRendezvous fake-IP error = %v, want %v", err, ErrRendezvousFakeIP)
	}
}

func TestOpenRendezvousIPv4AndIPv6(t *testing.T) {
	for _, tc := range []struct {
		name string
		addr string
		v6   bool
	}{
		{name: "ipv4", addr: "127.0.0.1:0"},
		{name: "ipv6", addr: "[::1]:0", v6: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			listener, err := OpenRendezvous(netip.MustParseAddrPort(tc.addr))
			if err != nil {
				if tc.v6 {
					t.Skipf("IPv6 loopback unavailable: %v", err)
				}
				t.Fatal(err)
			}
			defer listener.Close()
			tcpAddr, err := netip.ParseAddrPort(listener.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			udpAddr := listener.udp.LocalAddr().(*net.UDPAddr).AddrPort()
			if tcpAddr.Port() == 0 || tcpAddr.Port() != udpAddr.Port() {
				t.Fatalf("TCP/UDP ports differ: %s / %s", tcpAddr, udpAddr)
			}
			if tcpAddr.Addr().Is6() != tc.v6 || udpAddr.Addr().Is6() != tc.v6 {
				t.Fatalf("wrong address family: TCP=%s UDP=%s", tcpAddr, udpAddr)
			}
		})
	}
}

func TestRendezvousObserveIPv6Token(t *testing.T) {
	listener, err := OpenRendezvous(netip.MustParseAddrPort("[::1]:0"))
	if err != nil {
		t.Skipf("IPv6 loopback unavailable: %v", err)
	}
	defer listener.Close()

	var token [32]byte
	token[0] = 1
	observed := make(chan netip.AddrPort, 1)
	h := &rendezvousHub{
		tokens:  map[[32]byte]chan netip.AddrPort{token: observed},
		waiting: make(map[relayKey]*rendezvousWaiter),
	}
	observeDone := make(chan error, 1)
	go func() { observeDone <- h.observe(listener.udp) }()

	sender, err := net.ListenUDP("udp6", &net.UDPAddr{IP: net.ParseIP("::1")})
	if err != nil {
		t.Skipf("IPv6 UDP sender unavailable: %v", err)
	}
	defer sender.Close()
	target := listener.udp.LocalAddr().(*net.UDPAddr).AddrPort()
	if _, err := sender.WriteToUDPAddrPort(token[:], target); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-observed:
		if !got.Addr().Is6() || got.Port() == 0 {
			t.Fatalf("unexpected IPv6 observation: %s", got)
		}
	case <-time.After(time.Second):
		t.Fatal("IPv6 UDP token was not observed")
	}
	_ = listener.Close()
	select {
	case <-observeDone:
	case <-time.After(time.Second):
		t.Fatal("IPv6 observation loop did not stop after listener close")
	}
}

func TestRendezvousTransportSelectsLocalAddressFamily(t *testing.T) {
	v4 := netip.MustParseAddr("192.0.2.10")
	v6 := netip.MustParseAddr("2001:db8::10")
	transport := RendezvousTransport{LocalIP: v4, LocalIPv6: v6}
	if got := transport.localFor(netip.MustParseAddr("198.51.100.20")); got != v4 {
		t.Fatalf("IPv4 candidate selected %s, want %s", got, v4)
	}
	if got := transport.localFor(netip.MustParseAddr("2001:db8::20")); got != v6 {
		t.Fatalf("IPv6 candidate selected %s, want %s", got, v6)
	}
	if got := (RendezvousTransport{LocalIP: v4}).localFor(netip.MustParseAddr("2001:db8::20")); got.IsValid() {
		t.Fatalf("IPv6 candidate unexpectedly selected without local IPv6 bind: %s", got)
	}
}
