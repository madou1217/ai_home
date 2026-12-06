package networkfabric

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"net/netip"
	"sort"
	"time"

	"github.com/madou1217/ai_home/core/network"
)

const (
	punchVersion     byte = 1
	punchKindRequest byte = 1
	punchKindAck     byte = 2
	punchHeaderSize       = 48
	punchMACSize          = 32
	punchPacketSize       = punchHeaderSize + punchMACSize // 80 bytes
	maxPunchRounds        = 3
)

var (
	punchMagic = [4]byte{'A', 'I', 'H', 'P'}
	// ErrPunchFailed indicates bounded punch rounds completed without verified
	// bidirectional HMAC-authenticated reachability.
	ErrPunchFailed = errors.New("fabric_punch_no_verified_pair")
)

// isPunchPacketFrame checks fixed magic/version/length framing for UDP demuxing.
// Cryptographic authenticity is enforced by VerifyPunchPacket.
func isPunchPacketFrame(data []byte) bool {
	return len(data) == punchPacketSize &&
		bytes.Equal(data[:4], punchMagic[:]) &&
		data[4] == punchVersion &&
		(data[5] == punchKindRequest || data[5] == punchKindAck)
}

// PunchPacket is a decoded, HMAC-verified AIH NAT punch datagram.
type PunchPacket struct {
	Kind           byte
	Round          uint16
	TxNonce        [8]byte
	SenderNodeHash [32]byte
	From           netip.AddrPort
}

func derivePunchKey(sessionNonce [32]byte, sender network.NodeID) []byte {
	mac := hmac.New(sha256.New, sessionNonce[:])
	mac.Write([]byte("aih-punch-v1:"))
	mac.Write([]byte(sender))
	return mac.Sum(nil)
}

// BuildPunchPacket creates an 80-byte HMAC-SHA256 authenticated "AIHP" punch
// frame keyed by sessionNonce and sender NodeID.
func BuildPunchPacket(sessionNonce [32]byte, sender network.NodeID, kind byte, round uint16, txNonce [8]byte) []byte {
	pkt := make([]byte, punchPacketSize)
	copy(pkt[0:4], punchMagic[:])
	pkt[4] = punchVersion
	pkt[5] = kind
	binary.BigEndian.PutUint16(pkt[6:8], round)
	copy(pkt[8:16], txNonce[:])
	senderHash := sha256.Sum256([]byte(sender))
	copy(pkt[16:48], senderHash[:])
	key := derivePunchKey(sessionNonce, sender)
	mac := hmac.New(sha256.New, key)
	mac.Write(pkt[:punchHeaderSize])
	copy(pkt[punchHeaderSize:], mac.Sum(nil))
	return pkt
}

// VerifyPunchPacket verifies framing, sender hash, and constant-time HMAC-SHA256
// authentication for an incoming "AIHP" packet against expectedPeer.
func VerifyPunchPacket(data []byte, from netip.AddrPort, sessionNonce [32]byte, expectedPeer network.NodeID) (PunchPacket, bool) {
	var zero PunchPacket
	if !isPunchPacketFrame(data) || !network.ValidNodeID(expectedPeer) {
		return zero, false
	}
	expectedHash := sha256.Sum256([]byte(expectedPeer))
	if !hmac.Equal(data[16:48], expectedHash[:]) {
		return zero, false
	}
	key := derivePunchKey(sessionNonce, expectedPeer)
	mac := hmac.New(sha256.New, key)
	mac.Write(data[:punchHeaderSize])
	if !hmac.Equal(data[punchHeaderSize:], mac.Sum(nil)) {
		return zero, false
	}
	var out PunchPacket
	out.Kind = data[5]
	out.Round = binary.BigEndian.Uint16(data[6:8])
	copy(out.TxNonce[:], data[8:16])
	copy(out.SenderNodeHash[:], data[16:48])
	out.From = from
	return out, true
}

// PunchConfig configures the bounded 3-round staggered UDP hole-punching state machine.
type PunchConfig struct {
	SessionNonce  [32]byte
	LocalNode     network.NodeID
	PeerNode      network.NodeID
	Candidates    []ICECandidate
	Trickle       <-chan []ICECandidate // optional live trickle candidate updates
	Rounds        int                   // default 3, capped at 3
	RoundInterval time.Duration         // default 250ms
	Stagger       time.Duration         // default 40ms between candidates
	Timeout       time.Duration         // default 4s
}

// PunchResult describes the first HMAC-verified reachable peer UDP endpoint.
type PunchResult struct {
	PeerAddr      netip.AddrPort   `json:"peerAddr"`
	LocalAddr     netip.AddrPort   `json:"localAddr"`
	CandidateType ICECandidateType `json:"candidateType"`
	RTT           time.Duration    `json:"rtt"`
	RoundsUsed    int              `json:"roundsUsed"`
}

// RunPunch executes the bounded 3-round staggered punch state machine across
// prioritized peer candidates (host -> srflx v6 -> srflx v4) on demux,
// capturing verified peer-reflexive (prflx) addresses if an authenticated
// packet arrives from a NAT-rewritten endpoint.
func RunPunch(ctx context.Context, demux *UDPDemuxConn, cfg PunchConfig) (PunchResult, error) {
	var zero PunchResult
	var zeroNonce [32]byte
	if demux == nil || !network.ValidNodeID(cfg.LocalNode) || !network.ValidNodeID(cfg.PeerNode) || cfg.LocalNode == cfg.PeerNode || cfg.SessionNonce == zeroNonce {
		return zero, network.ErrIdentity
	}
	localAddr := demux.LocalAddrPort()
	if !localAddr.IsValid() {
		return zero, network.ErrPath
	}
	family := 4
	if localAddr.Addr().Is6() {
		family = 6
	}
	rounds := cfg.Rounds
	if rounds <= 0 || rounds > maxPunchRounds {
		rounds = maxPunchRounds
	}
	roundInterval := cfg.RoundInterval
	if roundInterval <= 0 {
		roundInterval = 250 * time.Millisecond
	}
	stagger := cfg.Stagger
	if stagger <= 0 {
		stagger = 40 * time.Millisecond
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 4 * time.Second
	}

	punchCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	targets := prioritizePunchTargets(cfg.Candidates, family)
	knownType := make(map[netip.AddrPort]ICECandidateType, len(targets))
	for _, t := range targets {
		knownType[t.Address] = t.Type
	}
	sentNonces := make(map[[8]byte]time.Time)

	sendProbe := func(dst netip.AddrPort, round uint16) error {
		var tx [8]byte
		if _, err := rand.Read(tx[:]); err != nil {
			return err
		}
		pkt := BuildPunchPacket(cfg.SessionNonce, cfg.LocalNode, punchKindRequest, round, tx)
		sentNonces[tx] = time.Now()
		_, err := demux.WritePunch(pkt, dst)
		return err
	}

	handleIncoming := func(raw DemuxPacket, roundsUsed int) (PunchResult, bool) {
		addr := netip.AddrPortFrom(raw.From.Addr().Unmap(), raw.From.Port())
		if !addr.IsValid() || addr.Port() == 0 || !isValidPunchTarget(addr.Addr(), family) {
			return zero, false
		}
		verified, ok := VerifyPunchPacket(raw.Data, addr, cfg.SessionNonce, cfg.PeerNode)
		if !ok {
			return zero, false
		}
		if verified.Kind == punchKindRequest {
			// Immediately reply with an authenticated Ack to the observed source.
			ack := BuildPunchPacket(cfg.SessionNonce, cfg.LocalNode, punchKindAck, verified.Round, verified.TxNonce)
			_, _ = demux.WritePunch(ack, addr)
			if _, seen := knownType[addr]; !seen && len(targets) < maxSignalingCandidates {
				// Capture verified peer-reflexive (prflx) address and probe it back.
				knownType[addr] = ICECandidatePrflx
				targets = append(targets, ICECandidate{
					Type:     ICECandidatePrflx,
					Protocol: "udp",
					Address:  addr,
					Family:   family,
				})
				_ = sendProbe(addr, verified.Round)
			}
			return zero, false
		}
		if verified.Kind == punchKindAck {
			sentAt, matched := sentNonces[verified.TxNonce]
			if !matched {
				return zero, false
			}
			cType, exists := knownType[addr]
			if !exists {
				cType = ICECandidatePrflx
			}
			return PunchResult{
				PeerAddr:      addr,
				LocalAddr:     localAddr,
				CandidateType: cType,
				RTT:           time.Since(sentAt),
				RoundsUsed:    roundsUsed,
			}, true
		}
		return zero, false
	}

	roundsCompleted := 0
	for round := 1; round <= rounds; round++ {
		roundsCompleted = round
		for idx, cand := range targets {
			if err := punchCtx.Err(); err != nil {
				return zero, err
			}
			_ = sendProbe(cand.Address, uint16(round))
			if idx+1 < len(targets) {
				timer := time.NewTimer(stagger)
				select {
				case raw := <-demux.PunchChan():
					timer.Stop()
					if res, done := handleIncoming(raw, roundsCompleted); done {
						return res, nil
					}
				case more, ok := <-cfg.Trickle:
					timer.Stop()
					if ok {
						targets = mergeTrickleTargets(targets, knownType, more, family)
					} else {
						cfg.Trickle = nil
					}
				case <-punchCtx.Done():
					timer.Stop()
					return zero, punchCtx.Err()
				case <-timer.C:
				}
			}
		}
		waitWindow := roundInterval
		if round == rounds {
			// Final bounded grace window for in-flight Ack packets.
			waitWindow = 2 * roundInterval
		}
		roundTimer := time.NewTimer(waitWindow)
		waitDone := false
		for !waitDone {
			select {
			case raw := <-demux.PunchChan():
				if res, done := handleIncoming(raw, roundsCompleted); done {
					roundTimer.Stop()
					return res, nil
				}
			case more, ok := <-cfg.Trickle:
				if ok {
					added := mergeTrickleTargets(targets, knownType, more, family)
					for i := len(targets); i < len(added); i++ {
						_ = sendProbe(added[i].Address, uint16(round))
					}
					targets = added
				} else {
					cfg.Trickle = nil
				}
			case <-punchCtx.Done():
				roundTimer.Stop()
				return zero, punchCtx.Err()
			case <-roundTimer.C:
				waitDone = true
			}
		}
	}
	return zero, ErrPunchFailed
}

func isValidPunchTarget(ip netip.Addr, family int) bool {
	if !ip.IsValid() || ip.Zone() != "" {
		return false
	}
	ip = ip.Unmap()
	if network.IsFakeIP(ip) || ip.IsUnspecified() || ip.IsMulticast() || ip.IsLinkLocalUnicast() {
		return false
	}
	if family == 4 {
		return ip.Is4()
	}
	return ip.Is6()
}

// prioritizePunchTargets orders valid candidates matching family:
// host -> prflx -> srflx v6 -> srflx v4 (excluding relay and Fake-IPs).
func prioritizePunchTargets(candidates []ICECandidate, family int) []ICECandidate {
	filtered := make([]ICECandidate, 0, len(candidates))
	seen := make(map[netip.AddrPort]bool, len(candidates))
	now := time.Now()
	for _, c := range candidates {
		if c.Type == ICECandidateRelay || (c.Protocol != "" && c.Protocol != "udp") {
			continue
		}
		if !c.ExpiresAt.IsZero() && !c.ExpiresAt.After(now) {
			continue
		}
		ap := netip.AddrPortFrom(c.Address.Addr().Unmap(), c.Address.Port())
		if !ap.IsValid() || ap.Port() == 0 || !isValidPunchTarget(ap.Addr(), family) || seen[ap] {
			continue
		}
		seen[ap] = true
		c.Address = ap
		filtered = append(filtered, c)
	}
	rank := func(c ICECandidate) int {
		switch c.Type {
		case ICECandidateHost:
			if c.Address.Addr().Is6() {
				return 0
			}
			return 1
		case ICECandidatePrflx:
			return 2
		case ICECandidateSrflx:
			if c.Address.Addr().Is6() {
				return 3
			}
			return 4
		default:
			return 5
		}
	}
	sort.SliceStable(filtered, func(i, j int) bool {
		ri, rj := rank(filtered[i]), rank(filtered[j])
		if ri != rj {
			return ri < rj
		}
		return filtered[i].Priority > filtered[j].Priority
	})
	return filtered
}

func mergeTrickleTargets(existing []ICECandidate, known map[netip.AddrPort]ICECandidateType, incoming []ICECandidate, family int) []ICECandidate {
	for _, c := range incoming {
		if len(existing) >= maxSignalingCandidates {
			break
		}
		if c.Type == ICECandidateRelay || (c.Protocol != "" && c.Protocol != "udp") {
			continue
		}
		ap := netip.AddrPortFrom(c.Address.Addr().Unmap(), c.Address.Port())
		if !ap.IsValid() || ap.Port() == 0 || !isValidPunchTarget(ap.Addr(), family) {
			continue
		}
		if _, exists := known[ap]; exists {
			continue
		}
		known[ap] = c.Type
		c.Address = ap
		existing = append(existing, c)
	}
	return existing
}
