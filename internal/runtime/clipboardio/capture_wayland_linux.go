//go:build linux

package clipboardio

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

// ext-data-control-v1 and zwlr-data-control-v1 share these read-side opcodes.
// Keep the current offer until a replacement arrives. Reading from that exact
// offer avoids consuming a one-paste selection just to detect its type.
type waylandCapture struct {
	wire           *waylandWire
	done           chan struct{}
	mu             sync.Mutex
	offer          uint32
	formats        []string
	revision, seen uint64
}

func openWaylandCapture(ctx context.Context) (*waylandCapture, error) {
	wire, err := dialWayland(ctx)
	if err != nil {
		return nil, err
	}
	if err = wire.subscribe(); err != nil {
		wire.Close()
		return nil, err
	}
	w := &waylandCapture{wire: wire, done: make(chan struct{})}
	go w.listen()
	return w, nil
}

func (w *waylandCapture) listen() {
	defer close(w.done)
	pending := map[uint32][]string{}
	for {
		e, err := w.wire.event()
		if err != nil {
			return
		}
		if e.id == wlDevice {
			if e.op == 2 {
				return
			} // finished: seat or permissions went away
			if len(e.data) < 4 {
				return
			}
			id := binary.NativeEndian.Uint32(e.data)
			switch e.op {
			case 0:
				pending[id] = nil // data_offer followed by its MIME offers
			case 1: // selection (zero means empty)
				w.mu.Lock()
				old := w.offer
				w.offer, w.formats = id, rankedLinuxTypes(pending[id])
				w.revision++
				w.mu.Unlock()
				delete(pending, id)
				if old != 0 && w.wire.request(old, 1, nil, nil) != nil {
					return
				}
			case 3: // primary selection is separate from the regular clipboard
				delete(pending, id)
				if id != 0 && w.wire.request(id, 1, nil, nil) != nil {
					return
				}
			}
		} else if types, ok := pending[e.id]; ok && e.op == 0 {
			name := wlReadString(e.data)
			if len(types) < 256 {
				pending[e.id] = append(types, name)
			}
		}
	}
}

func (w *waylandCapture) ReadChange(ctx context.Context) (Snapshot, bool, error) {
	select {
	case <-w.done:
		return Snapshot{}, false, errors.New("Wayland clipboard subscription closed")
	default:
	}
	w.mu.Lock()
	rev, formats := w.revision, w.formats
	seen := rev == w.seen
	w.mu.Unlock()
	if seen {
		return Snapshot{}, false, nil
	}
	var item Snapshot
	for _, format := range formats {
		data, current, err := w.readOffer(ctx, rev, format)
		if err != nil || !current {
			return Snapshot{}, false, err
		}
		item = linuxSnapshot(format, data)
		if item.Kind != "" {
			break
		}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if rev != w.revision {
		return Snapshot{}, false, nil
	}
	w.seen = rev
	return item, true, nil
}

func (w *waylandCapture) readOffer(ctx context.Context, rev uint64, format string) ([]byte, bool, error) {
	// Dispatch receive before the event goroutine can destroy this offer.
	w.mu.Lock()
	if rev != w.revision {
		w.mu.Unlock()
		return nil, false, nil
	}
	r, tx, err := os.Pipe()
	if err != nil {
		w.mu.Unlock()
		return nil, false, err
	}
	err = w.wire.request(w.offer, 0, wlString(format), unix.UnixRights(int(tx.Fd())))
	tx.Close()
	w.mu.Unlock()
	defer r.Close()
	if err != nil {
		return nil, false, err
	}
	r.SetReadDeadline(time.Now().Add(linuxCommandTimeout))
	stop := context.AfterFunc(ctx, func() { r.Close() })
	defer stop()
	limit := linuxDataLimit(format)
	data, err := io.ReadAll(io.LimitReader(r, int64(limit)+1))
	if len(data) > limit {
		return nil, true, nil
	}
	return data, true, err
}

func (w *waylandCapture) Close() { w.wire.Close(); <-w.done }
