// Package remotedesktop implements a zero-privilege, low-latency remote desktop
// bridge for Moonlight/Apollo/Sunshine over AI Home's Network Fabric QUIC
// Streams (TCP control/pairing/RTSP) and RFC 9221 QUIC Unreliable Datagrams
// (UDP video/audio/input), with simultaneous STUN Cone-NAT hole-punching.
package remotedesktop

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"sync"
	"time"

	"github.com/quic-go/quic-go"
)

const (
	// StreamALPN identifies the AI Home Remote Desktop QUIC bridge protocol.
	StreamALPN = "aih-remote-desktop/1"

	// HandshakeMagic prefixes stream 0 authentication.
	HandshakeMagic = "AIHRD1"

	// StreamKindTCP signals a bridged TCP stream to a local Apollo/Sunshine port.
	StreamKindTCP byte = 0x01
	// StreamKindPing signals a lightweight RTT heartbeat exchange.
	StreamKindPing byte = 0x02
	// StreamKindMode updates the remote host's multipath scheduling mode live.
	StreamKindMode byte = 0x03

	// DatagramHeaderLen is [targetPort:2][clientPort:2][msgSeq:4][fragIdx:1][fragTotal:1].
	DatagramHeaderLen = 10
	// SafeDatagramPayload fits well inside QUIC v1 minimum path MTU (1200 bytes)
	// while still carrying audio, control/ENet, ping, and WAN video frames in 1 datagram.
	SafeDatagramPayload = 1110
	maxFragCount        = 4
	reassemblyTTL       = 45 * time.Millisecond
	reassemblySlots     = 256
)

// DefaultTCPPorts are the fixed Apollo/Sunshine TCP ports (base 47989).
var DefaultTCPPorts = []uint16{47984, 47989, 47990, 48010}

// DefaultUDPPorts are the fixed Apollo/Sunshine UDP ports (video, control/ENet, audio, mic, RTSP ping).
var DefaultUDPPorts = []uint16{47998, 47999, 48000, 48002, 48010}

// IsAllowedTCPPort returns true iff port is an explicit Apollo/Sunshine TCP service port.
func IsAllowedTCPPort(port uint16) bool {
	for _, p := range DefaultTCPPorts {
		if p == port {
			return true
		}
	}
	return false
}

// IsAllowedUDPPort returns true iff port is an explicit Apollo/Sunshine UDP media/control port.
func IsAllowedUDPPort(port uint16) bool {
	for _, p := range DefaultUDPPorts {
		if p == port {
			return true
		}
	}
	return false
}

func bridgeQUICConfig() *quic.Config {
	return &quic.Config{
		EnableDatagrams:                true,
		DisablePathMTUDiscovery:        true,
		HandshakeIdleTimeout:           8 * time.Second,
		KeepAlivePeriod:                3 * time.Second,
		MaxIdleTimeout:                 18 * time.Second,
		MaxIncomingStreams:             256,
		MaxIncomingUniStreams:          -1,
		InitialStreamReceiveWindow:     512 << 10,
		MaxStreamReceiveWindow:         4 << 20,
		InitialConnectionReceiveWindow: 1 << 20,
		MaxConnectionReceiveWindow:     16 << 20,
		InitialPacketSize:              1200,
	}
}

// generateEphemeralCert builds a short-lived Ed25519 self-signed TLS 1.3 cert
// and returns both the tls.Certificate and its lowercase hex SHA-256 fingerprint.
func generateEphemeralCert() (tls.Certificate, string, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return tls.Certificate{}, "", err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 62))
	if err != nil {
		return tls.Certificate{}, "", err
	}
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "aih-remote-desktop-ephemeral"},
		NotBefore:             now.Add(-2 * time.Minute),
		NotAfter:              now.Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, pub, priv)
	if err != nil {
		return tls.Certificate{}, "", err
	}
	sum := sha256.Sum256(der)
	fp := hex.EncodeToString(sum[:])
	cert := tls.Certificate{
		Certificate: [][]byte{der},
		PrivateKey:  priv,
	}
	return cert, fp, nil
}

func serverTLSConfig(cert tls.Certificate) *tls.Config {
	return &tls.Config{
		MinVersion:             tls.VersionTLS13,
		Certificates:           []tls.Certificate{cert},
		NextProtos:             []string{StreamALPN},
		SessionTicketsDisabled: true,
	}
}

func clientPinnedTLSConfig(expectedCertSHA256 string) *tls.Config {
	want := expectedCertSHA256
	return &tls.Config{
		MinVersion:             tls.VersionTLS13,
		InsecureSkipVerify:     true,
		NextProtos:             []string{StreamALPN},
		SessionTicketsDisabled: true,
		VerifyConnection: func(cs tls.ConnectionState) error {
			if cs.NegotiatedProtocol != StreamALPN || len(cs.PeerCertificates) != 1 {
				return errors.New("remote desktop TLS protocol or cert mismatch")
			}
			sum := sha256.Sum256(cs.PeerCertificates[0].Raw)
			got := hex.EncodeToString(sum[:])
			if got != want {
				return fmt.Errorf("remote desktop cert fingerprint mismatch")
			}
			// Guard against accidental non-Ed25519/ECDSA weak keys.
			switch cs.PeerCertificates[0].PublicKey.(type) {
			case ed25519.PublicKey, *ecdsa.PublicKey:
				return nil
			default:
				return errors.New("unexpected remote desktop cert key type")
			}
		},
	}
}

// sendFramedUDP splits large UDP payloads (e.g. 1392B Moonlight video packets)
// into 1-2 QUIC Unreliable Datagrams without ever causing HOL blocking.
func sendFramedUDP(conn *quic.Conn, targetPort, clientPort uint16, msgSeq uint32, payload []byte) (int, error) {
	if len(payload) == 0 {
		return 0, nil
	}
	chunkSize := SafeDatagramPayload
	total := (len(payload) + chunkSize - 1) / chunkSize
	if total > maxFragCount {
		return 0, fmt.Errorf("udp payload too large (%d bytes)", len(payload))
	}
	sent := 0
	for i := 0; i < total; i++ {
		start := i * chunkSize
		end := start + chunkSize
		if end > len(payload) {
			end = len(payload)
		}
		seg := payload[start:end]
		frame := make([]byte, DatagramHeaderLen+len(seg))
		binary.BigEndian.PutUint16(frame[0:2], targetPort)
		binary.BigEndian.PutUint16(frame[2:4], clientPort)
		binary.BigEndian.PutUint32(frame[4:8], msgSeq)
		frame[8] = byte(i)
		frame[9] = byte(total)
		copy(frame[DatagramHeaderLen:], seg)
		if err := conn.SendDatagram(frame); err != nil {
			return sent, err
		}
		sent++
	}
	return sent, nil
}

type reassemblyKey struct {
	targetPort uint16
	clientPort uint16
	msgSeq     uint32
}

type reassemblyEntry struct {
	created time.Time
	total   byte
	got     byte
	frags   [maxFragCount][]byte
}

// datagramReassembler reassembles 2-4 fragment UDP packets with a strict 45ms TTL
// so late/incomplete video frames are discarded immediately instead of stalling.
type datagramReassembler struct {
	mu      sync.Mutex
	entries map[reassemblyKey]*reassemblyEntry
}

func newDatagramReassembler() *datagramReassembler {
	return &datagramReassembler{
		entries: make(map[reassemblyKey]*reassemblyEntry, 32),
	}
}

func (r *datagramReassembler) push(frame []byte) (targetPort, clientPort uint16, msgSeq uint32, payload []byte, complete bool) {
	if len(frame) <= DatagramHeaderLen {
		return 0, 0, 0, nil, false
	}
	targetPort = binary.BigEndian.Uint16(frame[0:2])
	clientPort = binary.BigEndian.Uint16(frame[2:4])
	msgSeq = binary.BigEndian.Uint32(frame[4:8])
	fragIdx := frame[8]
	fragTotal := frame[9]
	data := frame[DatagramHeaderLen:]

	if fragTotal == 1 && fragIdx == 0 {
		return targetPort, clientPort, msgSeq, data, true
	}
	if fragTotal == 0 || fragTotal > maxFragCount || fragIdx >= fragTotal {
		return 0, 0, 0, nil, false
	}

	now := time.Now()
	key := reassemblyKey{targetPort: targetPort, clientPort: clientPort, msgSeq: msgSeq}

	r.mu.Lock()
	defer r.mu.Unlock()

	if len(r.entries) >= reassemblySlots {
		for k, e := range r.entries {
			if now.Sub(e.created) > reassemblyTTL {
				delete(r.entries, k)
			}
		}
		if len(r.entries) >= reassemblySlots {
			// Drop oldest burst cleanly under heavy loss.
			clear(r.entries)
		}
	}

	ent, ok := r.entries[key]
	if !ok || now.Sub(ent.created) > reassemblyTTL || ent.total != fragTotal {
		ent = &reassemblyEntry{created: now, total: fragTotal}
		r.entries[key] = ent
	}
	if ent.frags[fragIdx] == nil {
		cp := make([]byte, len(data))
		copy(cp, data)
		ent.frags[fragIdx] = cp
		ent.got++
	}
	if ent.got < ent.total {
		return 0, 0, 0, nil, false
	}
	totalLen := 0
	for i := byte(0); i < ent.total; i++ {
		totalLen += len(ent.frags[i])
	}
	out := make([]byte, 0, totalLen)
	for i := byte(0); i < ent.total; i++ {
		out = append(out, ent.frags[i]...)
	}
	delete(r.entries, key)
	return targetPort, clientPort, msgSeq, out, true
}

func randomHex(nBytes int) string {
	buf := make([]byte, nBytes)
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}
