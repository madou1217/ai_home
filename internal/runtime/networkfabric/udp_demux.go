package networkfabric

import (
	"net"
	"net/netip"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

// DemuxPacket holds one incoming UDP datagram and its verified sender AddrPort.
type DemuxPacket struct {
	Data []byte
	From netip.AddrPort
}

// UDPDemuxConn is an exported alias for udpDemuxConn so callers across
// runtime and CLI packages can share one physical-bound UDP socket across
// STUN, HMAC punch packets, and QUIC.
type UDPDemuxConn = udpDemuxConn

// udpDemuxConn wraps a single physical-bound *net.UDPConn and demultiplexes
// incoming datagrams by first byte / framing into three independent lanes:
//  1. STUN lane (firstByte < 0x02) -> STUNConn() net.PacketConn
//  2. AIH HMAC punch lane ("AIHP" magic + v1 fixed length) -> PunchChan()
//  3. QUIC lane (all other frames) -> ReadFrom/WriteTo (net.PacketConn)
//
// Because every lane transmits and receives on the exact same OS socket, NAT
// port mappings observed by STUN or coordinator observation stay valid for
// punching and QUIC handshakes.
type udpDemuxConn struct {
	udp      *net.UDPConn
	stunCh   chan DemuxPacket
	punchCh  chan DemuxPacket
	quicCh   chan DemuxPacket
	closedCh chan struct{}
	once     sync.Once
	wg       sync.WaitGroup

	quicReadDeadline atomic.Int64
	quicDeadlineSig  chan struct{}
	stunReadDeadline atomic.Int64
	stunDeadlineSig  chan struct{}
}

// NewUDPDemuxConn wraps an already-bound *net.UDPConn and starts its reader loop.
func NewUDPDemuxConn(udp *net.UDPConn) *udpDemuxConn {
	d := &udpDemuxConn{
		udp:             udp,
		stunCh:          make(chan DemuxPacket, 64),
		punchCh:         make(chan DemuxPacket, 64),
		quicCh:          make(chan DemuxPacket, 256),
		closedCh:        make(chan struct{}),
		quicDeadlineSig: make(chan struct{}, 1),
		stunDeadlineSig: make(chan struct{}, 1),
	}
	d.wg.Add(1)
	go d.readLoop()
	return d
}

func (d *udpDemuxConn) readLoop() {
	defer d.wg.Done()
	buf := make([]byte, 4096)
	for {
		n, addr, err := d.udp.ReadFromUDPAddrPort(buf)
		if err != nil {
			select {
			case <-d.closedCh:
				return
			default:
				if ne, ok := err.(net.Error); ok && ne.Timeout() {
					continue
				}
				return
			}
		}
		if n <= 0 {
			continue
		}
		payload := make([]byte, n)
		copy(payload, buf[:n])
		pkt := DemuxPacket{
			Data: payload,
			From: netip.AddrPortFrom(addr.Addr().Unmap(), addr.Port()),
		}
		switch {
		case IsSTUNPacket(payload):
			select {
			case d.stunCh <- pkt:
			default:
			}
		case isPunchPacketFrame(payload):
			select {
			case d.punchCh <- pkt:
			default:
			}
		default:
			select {
			case d.quicCh <- pkt:
			default:
			}
		}
	}
}

// PunchChan returns the incoming HMAC-authenticated AIH punch packet lane.
func (d *udpDemuxConn) PunchChan() <-chan DemuxPacket { return d.punchCh }

// WritePunch transmits a raw punch or observation datagram from the shared UDP socket.
func (d *udpDemuxConn) WritePunch(data []byte, addr netip.AddrPort) (int, error) {
	select {
	case <-d.closedCh:
		return 0, net.ErrClosed
	default:
	}
	return d.udp.WriteToUDPAddrPort(data, addr)
}

// LocalAddrPort returns the local IP:port bound by the underlying UDP socket.
func (d *udpDemuxConn) LocalAddrPort() netip.AddrPort {
	if u, ok := d.udp.LocalAddr().(*net.UDPAddr); ok {
		return netip.AddrPortFrom(u.AddrPort().Addr().Unmap(), u.AddrPort().Port())
	}
	return netip.AddrPort{}
}

// STUNConn returns a net.PacketConn view whose reads come from the STUN demux
// lane and whose writes transmit through the shared underlying UDP socket.
func (d *udpDemuxConn) STUNConn() net.PacketConn {
	return &demuxSTUNConn{parent: d}
}

// ReadFrom implements net.PacketConn for the QUIC lane.
func (d *udpDemuxConn) ReadFrom(p []byte) (int, net.Addr, error) {
	return readFromDemuxLane(p, d.quicCh, d.closedCh, &d.quicReadDeadline, d.quicDeadlineSig)
}

// WriteTo implements net.PacketConn by writing directly to the shared UDP socket.
func (d *udpDemuxConn) WriteTo(p []byte, addr net.Addr) (int, error) {
	select {
	case <-d.closedCh:
		return 0, net.ErrClosed
	default:
	}
	return d.udp.WriteTo(p, addr)
}

// Close closes the underlying UDP socket and stops the demux reader loop.
func (d *udpDemuxConn) Close() error {
	var err error
	d.once.Do(func() {
		close(d.closedCh)
		err = d.udp.Close()
		d.wg.Wait()
	})
	return err
}

func (d *udpDemuxConn) LocalAddr() net.Addr { return d.udp.LocalAddr() }

func (d *udpDemuxConn) SetDeadline(t time.Time) error {
	if err := d.SetReadDeadline(t); err != nil {
		return err
	}
	return d.SetWriteDeadline(t)
}

func (d *udpDemuxConn) SetReadDeadline(t time.Time) error {
	storeDeadline(&d.quicReadDeadline, d.quicDeadlineSig, t)
	return nil
}

func (d *udpDemuxConn) SetWriteDeadline(t time.Time) error {
	return d.udp.SetWriteDeadline(t)
}

type demuxSTUNConn struct {
	parent *udpDemuxConn
}

func (s *demuxSTUNConn) ReadFrom(p []byte) (int, net.Addr, error) {
	return readFromDemuxLane(p, s.parent.stunCh, s.parent.closedCh, &s.parent.stunReadDeadline, s.parent.stunDeadlineSig)
}

func (s *demuxSTUNConn) WriteTo(p []byte, addr net.Addr) (int, error) {
	return s.parent.WriteTo(p, addr)
}

// Close is a no-op on the STUN view so closing a helper cannot tear down the
// shared physical UDP socket owned by udpDemuxConn.
func (s *demuxSTUNConn) Close() error { return nil }

func (s *demuxSTUNConn) LocalAddr() net.Addr { return s.parent.LocalAddr() }

func (s *demuxSTUNConn) SetDeadline(t time.Time) error {
	if err := s.SetReadDeadline(t); err != nil {
		return err
	}
	return s.SetWriteDeadline(t)
}

func (s *demuxSTUNConn) SetReadDeadline(t time.Time) error {
	storeDeadline(&s.parent.stunReadDeadline, s.parent.stunDeadlineSig, t)
	return nil
}

func (s *demuxSTUNConn) SetWriteDeadline(t time.Time) error {
	return s.parent.SetWriteDeadline(t)
}

func storeDeadline(dst *atomic.Int64, sig chan struct{}, t time.Time) {
	if t.IsZero() {
		dst.Store(0)
	} else {
		dst.Store(t.UnixNano())
	}
	select {
	case sig <- struct{}{}:
	default:
	}
}

func readFromDemuxLane(p []byte, lane <-chan DemuxPacket, closed <-chan struct{}, deadlinePtr *atomic.Int64, deadlineSig <-chan struct{}) (int, net.Addr, error) {
	for {
		select {
		case <-closed:
			return 0, nil, net.ErrClosed
		default:
		}
		var timer *time.Timer
		var timerC <-chan time.Time
		if dl := deadlinePtr.Load(); dl > 0 {
			wait := time.Until(time.Unix(0, dl))
			if wait <= 0 {
				return 0, nil, os.ErrDeadlineExceeded
			}
			timer = time.NewTimer(wait)
			timerC = timer.C
		}
		select {
		case pkt := <-lane:
			if timer != nil {
				timer.Stop()
			}
			n := copy(p, pkt.Data)
			return n, net.UDPAddrFromAddrPort(pkt.From), nil
		case <-closed:
			if timer != nil {
				timer.Stop()
			}
			return 0, nil, net.ErrClosed
		case <-deadlineSig:
			if timer != nil {
				timer.Stop()
			}
			continue
		case <-timerC:
			return 0, nil, os.ErrDeadlineExceeded
		}
	}
}

var (
	_ net.PacketConn = (*udpDemuxConn)(nil)
	_ net.PacketConn = (*demuxSTUNConn)(nil)
)
