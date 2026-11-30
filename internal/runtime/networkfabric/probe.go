package networkfabric

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"sync"
	"time"

	"github.com/madou1217/ai_home/core/network"
)

const ProbeService network.ServiceID = "fabric-probe"

// ServeProbe owns the listener and accepts at most 16 concurrent channels,
// with bounded handshake and I/O time. It exposes only a fixed-size echo,
// never files, shell commands or management functions.
func (m *Manager) ServeProbe(ctx context.Context, l net.Listener) error {
	if l == nil {
		return network.ErrPath
	}
	var wg sync.WaitGroup
	slots := make(chan struct{}, 16)
	stop := context.AfterFunc(ctx, func() { l.Close() })
	defer func() { stop(); l.Close(); wg.Wait() }()
	for {
		raw, err := l.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		select {
		case slots <- struct{}{}:
		default:
			raw.Close()
			continue
		}
		wg.Add(1)
		go func(raw net.Conn) {
			defer wg.Done()
			defer func() { <-slots }()
			defer raw.Close()
			stop := context.AfterFunc(ctx, func() { raw.Close() })
			defer stop()
			ch, err := m.Accept(ctx, raw, ProbeService)
			if err != nil {
				return
			}
			defer ch.Close()
			if err = ch.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
				return
			}
			var challenge [32]byte
			if _, err = io.ReadFull(ch, challenge[:]); err != nil {
				return
			}
			_, _ = ch.Write(challenge[:])
		}(raw)
	}
}

// ProbePath performs a real authenticated request through the policy dialer.
func (d *Dialer) ProbePath(ctx context.Context, req network.Request) (time.Duration, error) {
	if req.Service != ProbeService {
		return 0, network.ErrService
	}
	start := time.Now()
	ch, err := d.DialPath(ctx, req)
	if err != nil {
		return 0, err
	}
	return finishProbe(ctx, ch, start)
}

// ProbeAny may fail over before a channel is established, but never repeats
// the application challenge after an authenticated connection is selected.
func (d *Dialer) ProbeAny(ctx context.Context, req network.Request, ids []network.PathID) (network.PathID, time.Duration, error) {
	if req.Service != ProbeService {
		return "", 0, network.ErrService
	}
	start := time.Now()
	ch, id, err := d.DialAny(ctx, req, ids)
	if err != nil {
		return "", 0, err
	}
	elapsed, err := finishProbe(ctx, ch, start)
	return id, elapsed, err
}
func finishProbe(ctx context.Context, ch *Channel, start time.Time) (time.Duration, error) {
	defer ch.Close()
	var err error
	deadline := time.Now().Add(5 * time.Second)
	if t, ok := ctx.Deadline(); ok && t.Before(deadline) {
		deadline = t
	}
	if err = ch.SetDeadline(deadline); err != nil {
		return 0, err
	}
	stop := context.AfterFunc(ctx, func() { ch.Close() })
	defer stop()
	var challenge, response [32]byte
	if _, err = rand.Read(challenge[:]); err != nil {
		return 0, err
	}
	if _, err = ch.Write(challenge[:]); err != nil {
		return 0, err
	}
	if _, err = io.ReadFull(ch, response[:]); err != nil {
		return 0, err
	}
	if !bytes.Equal(challenge[:], response[:]) {
		return 0, errors.New("fabric probe challenge mismatch")
	}
	return time.Since(start), nil
}
