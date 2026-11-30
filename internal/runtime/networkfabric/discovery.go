package networkfabric

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"sort"
	"time"

	"github.com/madou1217/ai_home/core/network"
	"golang.org/x/net/ipv4"
)

const discoveryGroup = "239.255.74.72:47742"
const discoveryDomain = "aih-fabric/discovery/1:"
const discoveryMaxAge = 15 * time.Second

type DiscoveryCandidate struct {
	NodeID     network.NodeID `json:"nodeId"`
	PublicKey  []byte         `json:"publicKey"`
	Endpoint   string         `json:"endpoint"`
	ObservedAt time.Time      `json:"observedAt"`
}
type discoveryBeacon struct {
	NodeID    network.NodeID `json:"nodeId"`
	PublicKey []byte         `json:"publicKey"`
	Endpoint  string         `json:"endpoint"`
	Issued    int64          `json:"issued"`
}
type discoveryEnvelope struct {
	Payload   []byte `json:"payload"`
	Signature []byte `json:"signature"`
}

func discoveryInterface(name string, src netip.Addr) (*net.Interface, netip.Prefix, error) {
	if !src.Is4() || !src.IsPrivate() || src.IsLoopback() {
		return nil, netip.Prefix{}, network.ErrPath
	}
	iface, e := net.InterfaceByName(name)
	if e != nil || iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagMulticast == 0 || iface.Flags&net.FlagLoopback != 0 {
		return nil, netip.Prefix{}, network.ErrPath
	}
	addrs, e := iface.Addrs()
	if e != nil {
		return nil, netip.Prefix{}, e
	}
	for _, a := range addrs {
		p, e := netip.ParsePrefix(a.String())
		if e == nil && p.Addr() == src && p.Bits() > 0 {
			return iface, p, nil
		}
	}
	return nil, netip.Prefix{}, network.ErrPath
}

// ValidateDiscoveryInterface checks the explicitly configured private IPv4 binding.
func ValidateDiscoveryInterface(name string, src netip.Addr) error {
	_, _, err := discoveryInterface(name, src)
	return err
}
func (m *Manager) beacon(endpoint netip.AddrPort) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, net.ErrClosed
	}
	b := discoveryBeacon{NodeID: m.id, PublicKey: m.PublicKey(), Endpoint: endpoint.String(), Issued: time.Now().Unix()}
	payload, e := json.Marshal(b)
	if e != nil {
		return nil, e
	}
	sig := ed25519.Sign(m.cert.PrivateKey.(ed25519.PrivateKey), append([]byte(discoveryDomain), payload...))
	return json.Marshal(discoveryEnvelope{Payload: payload, Signature: sig})
}
func verifyBeacon(raw []byte, source netip.Addr, prefix netip.Prefix, now time.Time) (DiscoveryCandidate, error) {
	var none DiscoveryCandidate
	if len(raw) > 2048 || !source.IsPrivate() || !prefix.Contains(source) {
		return none, network.ErrEvidence
	}
	var env discoveryEnvelope
	if json.Unmarshal(raw, &env) != nil || len(env.Signature) != ed25519.SignatureSize {
		return none, network.ErrEvidence
	}
	var b discoveryBeacon
	if json.Unmarshal(env.Payload, &b) != nil || len(b.PublicKey) != ed25519.PublicKeySize {
		return none, network.ErrIdentity
	}
	id, e := network.DeriveNodeID(ed25519.PublicKey(b.PublicKey))
	if e != nil || id != b.NodeID {
		return none, network.ErrIdentity
	}
	if !ed25519.Verify(ed25519.PublicKey(b.PublicKey), append([]byte(discoveryDomain), env.Payload...), env.Signature) {
		return none, network.ErrIdentity
	}
	stamp := time.Unix(b.Issued, 0)
	if stamp.After(now.Add(2*time.Second)) || now.Sub(stamp) > discoveryMaxAge {
		return none, network.ErrEvidence
	}
	a, e := netip.ParseAddrPort(b.Endpoint)
	if e != nil || a.Port() == 0 || a.Addr() != source {
		return none, network.ErrPath
	}
	return DiscoveryCandidate{NodeID: id, PublicKey: b.PublicKey, Endpoint: b.Endpoint, ObservedAt: stamp}, nil
}

// AnnounceProbe sends a signed, non-authorizing IPv4 multicast beacon, only on
// the explicitly selected private interface. The caller must own a listener
// on that exact endpoint for the full announcement lifetime.
func (m *Manager) AnnounceProbe(ctx context.Context, name string, endpoint netip.AddrPort) error {
	iface, _, e := discoveryInterface(name, endpoint.Addr())
	if e != nil || endpoint.Port() == 0 {
		return network.ErrPath
	}
	raw, e := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(netip.AddrPortFrom(endpoint.Addr(), 0)))
	if e != nil {
		return e
	}
	defer raw.Close()
	pc := ipv4.NewPacketConn(raw)
	if e = pc.SetMulticastInterface(iface); e != nil {
		return e
	}
	if e = pc.SetMulticastTTL(1); e != nil {
		return e
	}
	if e = pc.SetMulticastLoopback(true); e != nil {
		return e
	}
	group, e := net.ResolveUDPAddr("udp4", discoveryGroup)
	if e != nil {
		return e
	}
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		if ctx.Err() != nil {
			return nil
		}
		data, e := m.beacon(endpoint)
		if e != nil {
			return e
		}
		if e = raw.SetWriteDeadline(time.Now().Add(time.Second)); e != nil {
			return e
		}
		if _, e = raw.WriteToUDP(data, group); e != nil {
			return e
		}
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}
	}
}

// Discover scans for at most ten seconds and 512 datagrams, retaining at most
// 128 signed candidates. Source-IP/prefix checks are routing hints, not trust.
// Replays within the short freshness window are possible; no liveness claim.
func Discover(ctx context.Context, name string, src netip.Addr, duration time.Duration) ([]DiscoveryCandidate, error) {
	if duration < time.Second || duration > 10*time.Second {
		return nil, network.ErrPath
	}
	iface, prefix, e := discoveryInterface(name, src)
	if e != nil {
		return nil, e
	}
	group, e := net.ResolveUDPAddr("udp4", discoveryGroup)
	if e != nil {
		return nil, e
	}
	l, e := net.ListenMulticastUDP("udp4", iface, group)
	if e != nil {
		return nil, e
	}
	defer l.Close()
	pc := ipv4.NewPacketConn(l)
	if e = pc.SetControlMessage(ipv4.FlagInterface|ipv4.FlagDst, true); e != nil {
		return nil, e
	}
	stop := context.AfterFunc(ctx, func() { l.Close() })
	defer stop()
	if e = l.SetReadDeadline(time.Now().Add(duration)); e != nil {
		return nil, e
	}
	seen := make(map[network.NodeID]DiscoveryCandidate)
	buf := make([]byte, 2049)
	for i := 0; i < 512; i++ {
		n, cm, addr, e := pc.ReadFrom(buf)
		if e != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			var ne net.Error
			if errors.As(e, &ne) && ne.Timeout() {
				break
			}
			return nil, e
		}
		a, ok := addr.(*net.UDPAddr)
		if !ok || cm == nil || cm.IfIndex != iface.Index || !cm.Dst.Equal(group.IP) {
			continue
		}
		source := a.AddrPort().Addr().Unmap()
		candidate, e := verifyBeacon(buf[:n], source, prefix, time.Now())
		if e != nil {
			continue
		}
		old, ok := seen[candidate.NodeID]
		if ok && !candidate.ObservedAt.After(old.ObservedAt) {
			continue
		}
		if !ok && len(seen) >= 128 {
			continue
		}
		seen[candidate.NodeID] = candidate
	}
	result := make([]DiscoveryCandidate, 0, len(seen))
	for _, c := range seen {
		result = append(result, c)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].NodeID < result[j].NodeID })
	return result, nil
}
