package networkfabric

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/netip"
	"sync"
	"time"

	"github.com/madou1217/ai_home/core/network"
	"github.com/quic-go/quic-go"
)

const (
	p2pProbePayloadBytes = 64 * 1024
	p2pProbeReplyLimit   = 2 * maxPunchRounds
)

// p2pProbeGatherCode describes only the observed gather outcome. It does not
// alter error chains, P2PProbeErrorCode, or resource-finalization classification.
func p2pProbeGatherCode(err error, publicCount int) string {
	if err != nil {
		return "gather_call_failed"
	}
	if publicCount == 0 {
		return "gather_no_public_ipv4"
	}
	return "gather_ready"
}

// P2PProbeErrorCode returns only fixed metadata, never an error message,
// endpoint, session nonce, certificate contents or packet bytes.
func P2PProbeErrorCode(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, errP2PPunchReplyBudget):
		return "punch_reply_budget"
	case errors.Is(err, errP2PPunchReply):
		return "punch_reply_failed"
	case errors.Is(err, context.Canceled):
		return "cancelled"
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline_exceeded"
	case errors.Is(err, ErrPunchFailed):
		return "punch_no_verified_pair"
	case errors.Is(err, network.ErrIdentity):
		return "identity_rejected"
	case errors.Is(err, network.ErrEvidence):
		return "path_evidence_rejected"
	case errors.Is(err, io.ErrShortWrite):
		return "short_write"
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return "peer_eof"
	}
	var handshake *quic.HandshakeTimeoutError
	var idle *quic.IdleTimeoutError
	var certificate *tls.CertificateVerificationError
	var application *quic.ApplicationError
	var transport *quic.TransportError
	switch {
	case errors.As(err, &handshake):
		return "quic_handshake_timeout"
	case errors.As(err, &idle):
		return "quic_idle_timeout"
	case errors.As(err, &certificate):
		return "tls_verification_failed"
	case errors.As(err, &application):
		return "quic_application_error"
	case errors.As(err, &transport):
		return "quic_transport_error"
	}
	var timed net.Error
	if errors.As(err, &timed) && timed.Timeout() {
		return "io_timeout"
	}
	return "operation_failed"
}

type p2pPunchReplyReport struct {
	requests, acks int
	err            error
}

func p2pProbePunchReplies(ctx context.Context, demux *UDPDemuxConn, cfg P2PProbeConfig, local network.NodeID, nonce [32]byte, peer netip.AddrPort) <-chan p2pPunchReplyReport {
	done := make(chan p2pPunchReplyReport, 1)
	go func() {
		var report p2pPunchReplyReport
		defer func() {
			clear(nonce[:])
			done <- report
		}()
		for {
			// Give cancellation priority even with a continuously nonempty lane.
			if ctx.Err() != nil {
				return
			}
			select {
			case <-ctx.Done():
				return
			case raw := <-demux.PunchChan():
				from := netip.AddrPortFrom(raw.From.Addr().Unmap(), raw.From.Port())
				if from != peer {
					continue
				}
				packet, ok := VerifyPunchPacket(raw.Data, from, nonce, cfg.Peer)
				if !ok || packet.Kind != punchKindRequest {
					continue
				}
				report.requests++
				if report.acks == p2pProbeReplyLimit {
					report.err = errP2PPunchReplyBudget
					return
				}
				ack := BuildPunchPacket(nonce, local, punchKindAck, packet.Round, packet.TxNonce)
				n, err := demux.WritePunch(ack, from)
				if err != nil || n != len(ack) {
					report.err = errors.Join(errP2PPunchReply, err)
					if n != len(ack) {
						report.err = errors.Join(report.err, io.ErrShortWrite)
					}
					return
				}
				report.acks++
			}
		}
	}()
	return done
}

// This adapter only preserves the original connection's close outcome. TLS,
// peer identity, trust epochs and the Fabric handshake use existing code.
type p2pOwnedStream struct {
	*quic.Stream
	conn *quic.Conn
	once sync.Once
	err  error
}

func (s *p2pOwnedStream) LocalAddr() net.Addr  { return s.conn.LocalAddr() }
func (s *p2pOwnedStream) RemoteAddr() net.Addr { return s.conn.RemoteAddr() }
func (s *p2pOwnedStream) CloseWrite() error    { return s.Stream.Close() }
func (s *p2pOwnedStream) Close() error {
	s.once.Do(func() { s.err = s.conn.CloseWithError(0, "") })
	return s.err
}

func p2pProbeStream(ctx context.Context, conn *quic.Conn, role string) (*p2pOwnedStream, error) {
	attempt, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	var stream *quic.Stream
	var err error
	if role == "dial" {
		stream, err = conn.OpenStreamSync(attempt)
	} else {
		stream, err = conn.AcceptStream(attempt)
	}
	if err != nil {
		return nil, err
	}
	return &p2pOwnedStream{Stream: stream, conn: conn}, nil
}

func writeP2PProbe(ch *Channel, payload []byte) (int, error) {
	written := 0
	for len(payload) > 0 {
		n, e := ch.Write(payload)
		written += n
		if e != nil {
			return written, e
		}
		if n == 0 {
			return written, io.ErrShortWrite
		}
		payload = payload[n:]
	}
	return written, nil
}

func requireP2PProbeEOF(ch *Channel) error {
	var extra [1]byte
	n, e := ch.Read(extra[:])
	if n != 0 || e != io.EOF {
		return errors.Join(ErrP2PProbe, e)
	}
	return nil
}

// Echo exactly64KiB in each direction. The dial side must consume response EOF
// BEFORE sending a32B digest confirmation. Thus the accepting owner does not
// close QUIC while its response is still queued. Neither raw payload nor nonce
// is returned. The digest is an integrity observation, not a new auth primitive.
func exchangeP2PProbe(ctx context.Context, ch *Channel, conn *quic.Conn, role string, result *P2PProbeResult) error {
	deadline := time.Now().Add(10 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	if e := ch.SetDeadline(deadline); e != nil {
		return e
	}
	payload := make([]byte, p2pProbePayloadBytes)
	defer clear(payload)
	if role == "dial" {
		if _, e := rand.Read(payload); e != nil {
			return e
		}
		n, e := writeP2PProbe(ch, payload)
		result.SentPayloadBytes = n
		if e != nil {
			return e
		}
		echo := make([]byte, len(payload))
		defer clear(echo)
		n, e = io.ReadFull(ch, echo)
		result.ReceivedPayloadBytes = n
		if e != nil {
			return e
		}
		if !bytes.Equal(echo, payload) {
			return ErrP2PProbe
		}
		if e := requireP2PProbeEOF(ch); e != nil {
			return e
		}
		result.ReceivedEOF = true
		sum := sha256.Sum256(payload)
		n, e = writeP2PProbe(ch, sum[:])
		result.ConfirmationBytes = n
		if e != nil {
			return e
		}
		if e := ch.CloseWrite(); e != nil {
			return e
		}
		select {
		case <-conn.Context().Done():
			var closed *quic.ApplicationError
			if !errors.As(context.Cause(conn.Context()), &closed) || !closed.Remote || closed.ErrorCode != 0 {
				return ErrP2PProbe
			}
			result.PeerNormalCloseObserved = true
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Until(deadline)):
			return context.DeadlineExceeded
		}
		result.PayloadSHA256 = hex.EncodeToString(sum[:])
		return nil
	}
	n, e := io.ReadFull(ch, payload)
	result.ReceivedPayloadBytes = n
	if e != nil {
		return e
	}
	n, e = writeP2PProbe(ch, payload)
	result.SentPayloadBytes = n
	if e != nil {
		return e
	}
	if e := ch.CloseWrite(); e != nil {
		return e
	}
	var confirmation [sha256.Size]byte
	n, e = io.ReadFull(ch, confirmation[:])
	result.ConfirmationBytes = n
	if e != nil {
		return e
	}
	sum := sha256.Sum256(payload)
	if confirmation != sum {
		return ErrP2PProbe
	}
	if e := requireP2PProbeEOF(ch); e != nil {
		return e
	}
	result.ReceivedEOF = true
	result.PayloadSHA256 = hex.EncodeToString(sum[:])
	return nil
}
