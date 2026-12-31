package networkfabric

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"sort"
	"sync"
	"time"

	"github.com/madou1217/ai_home/core/network"
)

const (
	maxSignalingCandidates = 16
	defaultCandidateTTL    = 60 * time.Second
)

// ICECandidateType classifies a gathered candidate per RFC 8445.
type ICECandidateType string

const (
	ICECandidateHost  ICECandidateType = "host"
	ICECandidateSrflx ICECandidateType = "srflx"
	ICECandidatePrflx ICECandidateType = "prflx"
	ICECandidateRelay ICECandidateType = "relay"
)

// ICECandidate represents one gathered or signaled transport endpoint with
// RFC 8445 priority, deterministic foundation, and bounded observation TTL.
type ICECandidate struct {
	Foundation string           `json:"foundation"`
	Type       ICECandidateType `json:"type"`
	Protocol   string           `json:"protocol"`
	Address    netip.AddrPort   `json:"address"`
	Related    netip.AddrPort   `json:"related,omitempty"`
	Priority   uint32           `json:"priority"`
	Interface  string           `json:"interface,omitempty"`
	Family     int              `json:"family"`
	ObservedAt time.Time        `json:"observedAt"`
	ExpiresAt  time.Time        `json:"expiresAt"`
	Source     string           `json:"source,omitempty"`
}

// Validate checks that a candidate is syntactically valid, non-Fake-IP, and
// within a bounded observation window.
func (c ICECandidate) Validate(now time.Time) error {
	switch c.Type {
	case ICECandidateHost, ICECandidateSrflx, ICECandidatePrflx, ICECandidateRelay:
	default:
		return network.ErrPath
	}
	if c.Protocol != "udp" && c.Protocol != "tcp" {
		return network.ErrPath
	}
	if !c.Address.IsValid() || c.Address.Port() == 0 {
		return network.ErrPath
	}
	ip := c.Address.Addr().Unmap()
	if ip.Zone() != "" || ip.IsUnspecified() || ip.IsMulticast() || ip.IsLinkLocalUnicast() || network.IsFakeIP(ip) {
		return network.ErrPath
	}
	if c.Family != 4 && c.Family != 6 {
		return network.ErrPath
	}
	if (c.Family == 4 && !ip.Is4()) || (c.Family == 6 && !ip.Is6()) {
		return network.ErrPath
	}
	if !c.ExpiresAt.IsZero() && !now.IsZero() && !c.ExpiresAt.After(now) {
		return network.ErrEvidence
	}
	return nil
}

// ComputeICEPriority calculates an RFC 8445 Section 5.1.2.1 candidate priority.
// componentID is 1 for single-component QUIC/Fabric flows.
func ComputeICEPriority(typ ICECandidateType, localPref uint16, componentID uint8) uint32 {
	var typePref uint32
	switch typ {
	case ICECandidateHost:
		typePref = 126
	case ICECandidatePrflx:
		typePref = 110
	case ICECandidateSrflx:
		typePref = 100
	case ICECandidateRelay:
		typePref = 0
	default:
		typePref = 0
	}
	if componentID == 0 {
		componentID = 1
	}
	return (typePref << 24) | (uint32(localPref) << 8) | uint32(256-uint32(componentID))
}

// ComputeFoundation generates a deterministic RFC 8445 foundation token from
// candidate type, base address, protocol, and server source.
func ComputeFoundation(typ ICECandidateType, baseAddr netip.Addr, protocol, server string) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%s|%s", typ, baseAddr.Unmap().String(), protocol, server)))
	return hex.EncodeToString(sum[:6])
}

// GatherOptions configures multi-candidate ICE gathering on shared UDP sockets.
type GatherOptions struct {
	LocalV4            *PhysicalEndpoint
	LocalV6            *PhysicalEndpoint
	DemuxV4            *UDPDemuxConn
	DemuxV6            *UDPDemuxConn
	STUNServers        []string
	CoordinatorObserve func(ctx context.Context, family int, conn *UDPDemuxConn) (netip.AddrPort, error)
	RelayEndpoints     []netip.AddrPort
	TTL                time.Duration
	Timeout            time.Duration
}

// GatherDiagnostics contains only bounded counts and fixed failure labels. It
// never carries STUNErrors, server addresses, transaction IDs or packet bytes.
// Mutations during gathering are protected by the existing candidate mutex.
type GatherDiagnostics struct {
	STUNResolveFailures uint16 `json:"stunResolveFailures"`
	STUNBindAttempts    uint16 `json:"stunBindAttempts"`
	STUNBindSuccesses   uint16 `json:"stunBindSuccesses"`
	STUNBindFailures    uint16 `json:"stunBindFailures"`
	CandidateRejections uint16 `json:"candidateRejections"`
	FirstFailureStage   string `json:"firstFailureStage,omitempty"`
	FirstFailureClass   string `json:"firstFailureClass,omitempty"`
	CountsSaturated     bool   `json:"countsSaturated,omitempty"`
}

func (d *GatherDiagnostics) count(value *uint16) {
	if *value == ^uint16(0) {
		d.CountsSaturated = true
		return
	}
	(*value)++
}

// failure records the first observed failure, not a network root-cause claim.
// Call sites supply only fixed stages and classes; concurrent families may win
// this slot in either order. Counts still cover all existing attempted binds.
func (d *GatherDiagnostics) failure(stage, class string) {
	if d.FirstFailureStage == "" {
		d.FirstFailureStage, d.FirstFailureClass = stage, class
	}
}

func gatherErrorClass(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, context.Canceled):
		return "cancelled"
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline_exceeded"
	case errors.Is(err, ErrSTUNTimeout):
		return "stun_timeout"
	case errors.Is(err, ErrSTUNInvalid):
		return "stun_invalid"
	case errors.Is(err, network.ErrPath):
		return "path_rejected"
	case errors.Is(err, network.ErrEvidence):
		return "evidence_rejected"
	}
	var timed net.Error
	if errors.As(err, &timed) && timed.Timeout() {
		return "io_timeout"
	}
	return "other"
}

// GatherResult holds gathered host, srflx, and relay candidates plus diagnostics.
type GatherResult struct {
	Outbound   PhysicalOutbound `json:"outbound"`
	Candidates []ICECandidate   `json:"candidates"`
	STUNErrors []string         `json:"stunErrors,omitempty"`
	GatheredAt time.Time        `json:"gatheredAt"`

	Diagnostics GatherDiagnostics `json:"diagnostics"`
}

// GatherCandidates discovers host (physical IPv4 + IPv6), srflx (STUN +
// coordinator UDP observation on the same socket), and relay (trusted
// RelayService) candidates, enforcing Fake-IP exclusion and 60s TTL.
func GatherCandidates(ctx context.Context, opts GatherOptions) (GatherResult, error) {
	ttl := opts.TTL
	if ttl <= 0 {
		ttl = defaultCandidateTTL
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	gatherCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var outbound PhysicalOutbound
	if opts.LocalV4 != nil || opts.LocalV6 != nil {
		outbound.IPv4 = opts.LocalV4
		outbound.IPv6 = opts.LocalV6
		if opts.LocalV4 != nil {
			outbound.AllV4 = []PhysicalEndpoint{*opts.LocalV4}
		}
		if opts.LocalV6 != nil {
			outbound.AllV6 = []PhysicalEndpoint{*opts.LocalV6}
		}
	} else {
		selected, err := SelectPhysicalOutbound()
		if err != nil {
			return GatherResult{}, err
		}
		outbound = selected
	}

	servers := opts.STUNServers
	if len(servers) == 0 {
		servers = DefaultSTUNServers
	}

	var closeTemporary []*UDPDemuxConn
	defer func() {
		for _, d := range closeTemporary {
			_ = d.Close()
		}
	}()

	demuxV4 := opts.DemuxV4
	if demuxV4 == nil && outbound.IPv4 != nil {
		if udp, err := ListenPhysicalUDP(*outbound.IPv4, 0); err == nil {
			demuxV4 = NewUDPDemuxConn(udp)
			closeTemporary = append(closeTemporary, demuxV4)
		}
	}
	demuxV6 := opts.DemuxV6
	if demuxV6 == nil && outbound.IPv6 != nil {
		if udp, err := ListenPhysicalUDP(*outbound.IPv6, 0); err == nil {
			demuxV6 = NewUDPDemuxConn(udp)
			closeTemporary = append(closeTemporary, demuxV6)
		}
	}

	now := time.Now().UTC()
	var mu sync.Mutex
	candidates := make([]ICECandidate, 0, maxSignalingCandidates)
	var stunErrors []string
	var diagnostics GatherDiagnostics

	addCandidate := func(c ICECandidate) {
		c.Address = netip.AddrPortFrom(c.Address.Addr().Unmap(), c.Address.Port())
		if c.Related.IsValid() {
			c.Related = netip.AddrPortFrom(c.Related.Addr().Unmap(), c.Related.Port())
		}
		if err := c.Validate(now); err != nil {
			mu.Lock()
			diagnostics.count(&diagnostics.CandidateRejections)
			diagnostics.failure("candidate_validation", gatherErrorClass(err))
			mu.Unlock()
			return
		}
		mu.Lock()
		candidates = append(candidates, c)
		mu.Unlock()
	}

	// 1. Host candidates from verified physical IPv6 and IPv4 endpoints.
	if demuxV6 != nil {
		local6 := demuxV6.LocalAddrPort()
		iface6 := ""
		if outbound.IPv6 != nil {
			iface6 = outbound.IPv6.Interface
		}
		addCandidate(ICECandidate{
			Foundation: ComputeFoundation(ICECandidateHost, local6.Addr(), "udp", iface6),
			Type:       ICECandidateHost,
			Protocol:   "udp",
			Address:    local6,
			Priority:   ComputeICEPriority(ICECandidateHost, 65535, 1),
			Interface:  iface6,
			Family:     6,
			ObservedAt: now,
			ExpiresAt:  now.Add(ttl),
			Source:     "physical-host-ipv6",
		})
	}
	if demuxV4 != nil {
		local4 := demuxV4.LocalAddrPort()
		iface4 := ""
		if outbound.IPv4 != nil {
			iface4 = outbound.IPv4.Interface
		}
		addCandidate(ICECandidate{
			Foundation: ComputeFoundation(ICECandidateHost, local4.Addr(), "udp", iface4),
			Type:       ICECandidateHost,
			Protocol:   "udp",
			Address:    local4,
			Priority:   ComputeICEPriority(ICECandidateHost, 65534, 1),
			Interface:  iface4,
			Family:     4,
			ObservedAt: now,
			ExpiresAt:  now.Add(ttl),
			Source:     "physical-host-ipv4",
		})
	}

	// 2. Server-reflexive (srflx) candidates via STUN + optional coordinator
	// observation on the exact same physical UDP sockets.
	var wg sync.WaitGroup
	gatherFamilySrflx := func(family int, demux *UDPDemuxConn, ep *PhysicalEndpoint) {
		if demux == nil {
			return
		}
		localAddr := demux.LocalAddrPort()
		ifaceName := ""
		if ep != nil {
			ifaceName = ep.Interface
		}
		localPref := uint16(65530)
		if family == 6 {
			localPref = 65531
		}

		// Optional coordinator UDP observation on same socket.
		if opts.CoordinatorObserve != nil {
			wg.Add(1)
			go func() {
				defer wg.Done()
				obs, err := opts.CoordinatorObserve(gatherCtx, family, demux)
				if err != nil {
					mu.Lock()
					diagnostics.failure("coordinator_observe", gatherErrorClass(err))
					stunErrors = append(stunErrors, fmt.Sprintf("coordinator-v%d: %v", family, err))
					mu.Unlock()
					return
				}
				obsNow := time.Now().UTC()
				addCandidate(ICECandidate{
					Foundation: ComputeFoundation(ICECandidateSrflx, localAddr.Addr(), "udp", "coordinator"),
					Type:       ICECandidateSrflx,
					Protocol:   "udp",
					Address:    obs,
					Related:    localAddr,
					Priority:   ComputeICEPriority(ICECandidateSrflx, localPref, 1),
					Interface:  ifaceName,
					Family:     family,
					ObservedAt: obsNow,
					ExpiresAt:  obsNow.Add(ttl),
					Source:     "coordinator-udp-observation",
				})
			}()
		}

		// STUN probing (sequential per family on the single shared STUN lane so
		// transaction reads don't race each other, stopping after 2 verified
		// srflx observations or when servers are exhausted).
		wg.Add(1)
		go func() {
			defer wg.Done()
			stunConn := demux.STUNConn()
			successes := 0
			for idx, serverSpec := range servers {
				if gatherCtx.Err() != nil || successes >= 2 {
					return
				}
				addrs, err := resolveSTUNServerWithEndpoint(gatherCtx, serverSpec, family, ep)
				if err != nil {
					mu.Lock()
					diagnostics.count(&diagnostics.STUNResolveFailures)
					diagnostics.failure("resolve", gatherErrorClass(err))
					stunErrors = append(stunErrors, fmt.Sprintf("stun-v%d(%s): %v", family, serverSpec, err))
					mu.Unlock()
					continue
				}
				if len(addrs) == 0 {
					mu.Lock()
					diagnostics.failure("resolve", "no_address")
					mu.Unlock()
					continue
				}
				for _, serverAddr := range addrs {
					if gatherCtx.Err() != nil {
						return
					}
					mu.Lock()
					diagnostics.count(&diagnostics.STUNBindAttempts)
					mu.Unlock()
					probeCtx, probeCancel := context.WithTimeout(gatherCtx, 2200*time.Millisecond)
					res, err := STUNBindOnConn(probeCtx, stunConn, serverAddr)
					probeCancel()
					if err != nil {
						mu.Lock()
						diagnostics.count(&diagnostics.STUNBindFailures)
						diagnostics.failure("bind", gatherErrorClass(err))
						stunErrors = append(stunErrors, fmt.Sprintf("stun-v%d(%s): %v", family, serverSpec, err))
						mu.Unlock()
						continue
					}
					mu.Lock()
					diagnostics.count(&diagnostics.STUNBindSuccesses)
					mu.Unlock()
					pref := localPref - uint16(idx*2)
					addCandidate(ICECandidate{
						Foundation: ComputeFoundation(ICECandidateSrflx, localAddr.Addr(), "udp", serverSpec),
						Type:       ICECandidateSrflx,
						Protocol:   "udp",
						Address:    res.MappedAddr,
						Related:    localAddr,
						Priority:   ComputeICEPriority(ICECandidateSrflx, pref, 1),
						Interface:  ifaceName,
						Family:     family,
						ObservedAt: res.ObservedAt,
						ExpiresAt:  res.ObservedAt.Add(ttl),
						Source:     "stun:" + serverSpec,
					})
					successes++
					break
				}
			}
		}()
	}

	gatherFamilySrflx(4, demuxV4, outbound.IPv4)
	gatherFamilySrflx(6, demuxV6, outbound.IPv6)
	wg.Wait()

	// 3. Trusted RelayService candidates.
	for idx, relayAddr := range opts.RelayEndpoints {
		relayAddr = netip.AddrPortFrom(relayAddr.Addr().Unmap(), relayAddr.Port())
		if !relayAddr.IsValid() || relayAddr.Port() == 0 || network.IsFakeIP(relayAddr.Addr()) {
			continue
		}
		family := 4
		localPref := uint16(32760 - idx)
		if relayAddr.Addr().Is6() {
			family = 6
			localPref = uint16(32764 - idx)
		}
		addCandidate(ICECandidate{
			Foundation: ComputeFoundation(ICECandidateRelay, relayAddr.Addr(), "tcp", "fabric-relay"),
			Type:       ICECandidateRelay,
			Protocol:   "tcp",
			Address:    relayAddr,
			Priority:   ComputeICEPriority(ICECandidateRelay, localPref, 1),
			Family:     family,
			ObservedAt: now,
			ExpiresAt:  now.Add(ttl),
			Source:     "trusted-fabric-relay",
		})
	}

	deduped := deduplicateAndCapCandidates(candidates, maxSignalingCandidates)
	return GatherResult{
		Outbound:   outbound,
		Candidates: deduped,
		STUNErrors: stunErrors,
		GatheredAt: time.Now().UTC(),

		Diagnostics: diagnostics,
	}, nil
}

func deduplicateAndCapCandidates(in []ICECandidate, limit int) []ICECandidate {
	sort.SliceStable(in, func(i, j int) bool {
		if in[i].Priority != in[j].Priority {
			return in[i].Priority > in[j].Priority
		}
		return in[i].Address.String() < in[j].Address.String()
	})
	type key struct {
		typ   ICECandidateType
		proto string
		addr  netip.AddrPort
	}
	seen := make(map[key]bool, len(in))
	out := make([]ICECandidate, 0, min(len(in), limit))
	for _, c := range in {
		k := key{typ: c.Type, proto: c.Protocol, addr: c.Address}
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, c)
		if len(out) >= limit {
			break
		}
	}
	return out
}
