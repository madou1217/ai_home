package remotedesktop

import (
	"errors"
	"fmt"
	"time"
)

// Media queues must shed expired packets without closing a live connection.
// QUIC SendDatagram has no cancellation API, so one worker owns each lane's
// bounded queue; a blocked worker makes subsequent packets use another lane.
const mediaSendBudget = 100 * time.Millisecond
const quicMediaQueueSize = 32

var errMediaCongested = errors.New("remote_desktop_media_congested")

type quicUDPSend struct {
	targetPort uint16
	clientPort uint16
	seq        uint32
	payload    []byte
	expires    time.Time
}

func (l *quicLane) enqueueUDP(targetPort, clientPort uint16, seq uint32, payload []byte) (int, error) {
	if l.ctx.Err() != nil {
		return 0, errLaneClosed
	}
	if len(payload) == 0 {
		return 0, nil
	}
	fragments := (len(payload) + SafeDatagramPayload - 1) / SafeDatagramPayload
	if fragments > maxFragCount {
		return 0, fmt.Errorf("udp payload too large (%d bytes)", len(payload))
	}
	now := time.Now()
	if since := l.udpSendingSince.Load(); since != 0 && now.UnixNano()-since >= int64(mediaSendBudget) {
		return 0, errMediaCongested
	}
	req := quicUDPSend{targetPort: targetPort, clientPort: clientPort, seq: seq,
		payload: append([]byte(nil), payload...), expires: now.Add(mediaSendBudget)}
	select {
	case <-l.ctx.Done():
		return 0, errLaneClosed
	case l.udpSendCh <- req:
		return fragments, nil
	default:
		return 0, errMediaCongested
	}
}

func (l *quicLane) sendUDPLoop() {
	for {
		select {
		case <-l.ctx.Done():
			return
		case req := <-l.udpSendCh:
			if time.Now().After(req.expires) {
				l.metrics.drops.Add(1)
				continue
			}
			l.udpSendingSince.Store(time.Now().UnixNano())
			sent, err := sendFramedUDP(l.conn, req.targetPort, req.clientPort, req.seq, req.payload)
			l.udpSendingSince.Store(0)
			l.metrics.datagramsSent.Add(int64(sent))
			if err != nil {
				l.metrics.drops.Add(1)
				continue
			}
			l.metrics.txBytes.Add(int64(len(req.payload)))
		}
	}
}
