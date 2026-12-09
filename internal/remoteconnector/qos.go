package remoteconnector

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/coder/websocket"
)

const (
	// PriorityControl covers heartbeats, mount leases, watch cursors, and
	// error/lifecycle frames. Control frames always jump ahead of data.
	PriorityControl = 0
	// PriorityInteractive covers metadata, lookups, directory listings,
	// PTY I/O, approvals, opens/releases, and small <=64 KiB reads/writes.
	PriorityInteractive = 1
	// PriorityBulk covers large >64 KiB reads and writes.
	PriorityBulk = 2

	qosSmallPayloadBytes = 64 * 1024
	// Prevent unbounded starvation of bulk traffic during continuous metadata
	// bursts while keeping interactive latency strictly bounded.
	qosInteractiveBurstBeforeBulk = 8
)

// OperationPriority classifies a Workspace Connector RPC into one of the three
// QoS tiers. payloadBytes is the raw or JSON payload size when known.
func OperationPriority(operation string, payload json.RawMessage, binaryBytes int) int {
	switch operation {
	case "", OperationMountLeaseOpen, OperationMountLeaseRenew, OperationMountLeaseClose,
		OperationMountWatch, OperationWatchConflicts, OperationClearWatchConflict,
		OperationMountWriteStatus, OperationMountMutationOutcome:
		return PriorityControl
	case OperationMountRead, OperationMountWriteRead, OperationMountReadConditional, OperationRemoteFSRead:
		if binaryBytes > qosSmallPayloadBytes {
			return PriorityBulk
		}
		if len(payload) > 0 {
			var r struct {
				Length int `json:"length"`
			}
			if json.Unmarshal(payload, &r) == nil && r.Length > qosSmallPayloadBytes {
				return PriorityBulk
			}
		}
		return PriorityInteractive
	case OperationMountWriteHandle, OperationMountMutate, OperationWriteFile:
		if binaryBytes > qosSmallPayloadBytes {
			return PriorityBulk
		}
		// Base64 expands raw bytes by ~4/3; use conservative 96 KiB JSON cutoff.
		if len(payload) > (qosSmallPayloadBytes*4)/3+512 {
			return PriorityBulk
		}
		return PriorityInteractive
	default:
		return PriorityInteractive
	}
}

// FramePriority returns the QoS tier for an outbound protocol message.
func FramePriority(message Message) int {
	switch message.Type {
	case MessageHello, MessageHelloEnrollV2, MessageHelloAccepted, MessageReady, MessageReadyAck,
		MessageHeartbeat, MessageHeartbeatAck, MessageError, MessageGoodbye, MessageStatus:
		return PriorityControl
	case MessageRequest:
		binBytes := 0
		if message.BinaryWrite != nil {
			binBytes = len(message.BinaryWrite.Data)
		}
		return OperationPriority(message.Operation, message.Payload, binBytes)
	case MessageResponse:
		if message.BinaryRead != nil {
			if len(message.BinaryRead.Data) > qosSmallPayloadBytes {
				return PriorityBulk
			}
			return PriorityInteractive
		}
		if len(message.Payload) > (qosSmallPayloadBytes*4)/3+512 {
			return PriorityBulk
		}
		return PriorityInteractive
	default:
		return PriorityInteractive
	}
}

type queuedFrame struct {
	frameType websocket.MessageType
	payload   []byte
	done      chan error
	cancelled bool
	dequeued  bool
}

// PriorityFrameWriter serializes outbound WebSocket writes through a single
// writer goroutine with 3-tier QoS scheduling (Control > Interactive > Bulk).
// Caller context cancellation before dequeue drops the frame without closing
// the shared socket; active writes use a decoupled writeWait budget.
type PriorityFrameWriter struct {
	ws        *websocket.Conn
	writeWait time.Duration
	onFail    func(error)

	mu                sync.Mutex
	queues            [3][]*queuedFrame
	interactiveStreak int
	lastInteractive   time.Time
	closed            bool
	notify            chan struct{}
	done              chan struct{}
	closeOnce         sync.Once
}

var ErrPriorityWriterClosed = errors.New("priority frame writer closed")

func NewPriorityFrameWriter(ws *websocket.Conn, writeWait time.Duration, onFail func(error)) *PriorityFrameWriter {
	if writeWait <= 0 {
		writeWait = 10 * time.Second
	}
	w := &PriorityFrameWriter{
		ws:        ws,
		writeWait: writeWait,
		onFail:    onFail,
		notify:    make(chan struct{}, 1),
		done:      make(chan struct{}),
	}
	go w.loop()
	return w
}

func (w *PriorityFrameWriter) Enqueue(ctx context.Context, priority int, frameType websocket.MessageType, payload []byte) error {
	if w == nil || w.ws == nil {
		return ErrPriorityWriterClosed
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if priority < PriorityControl {
		priority = PriorityControl
	} else if priority > PriorityBulk {
		priority = PriorityBulk
	}
	item := &queuedFrame{
		frameType: frameType,
		payload:   payload,
		done:      make(chan error, 1),
	}
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return ErrPriorityWriterClosed
	}
	if priority <= PriorityInteractive {
		w.lastInteractive = time.Now()
	}
	w.queues[priority] = append(w.queues[priority], item)
	w.mu.Unlock()
	select {
	case w.notify <- struct{}{}:
	default:
	}

	select {
	case err := <-item.done:
		return err
	case <-ctx.Done():
		w.mu.Lock()
		if !item.dequeued {
			item.cancelled = true
			w.mu.Unlock()
			return ctx.Err()
		}
		w.mu.Unlock()
		// Already handed to ws.Write; wait briefly or return ctx.Err() without
		// tearing down the shared socket.
		select {
		case err := <-item.done:
			return err
		default:
			return ctx.Err()
		}
	}
}

func (w *PriorityFrameWriter) Close() {
	if w == nil {
		return
	}
	w.closeOnce.Do(func() {
		w.mu.Lock()
		w.closed = true
		var pending []*queuedFrame
		for p := range w.queues {
			pending = append(pending, w.queues[p]...)
			w.queues[p] = nil
		}
		w.mu.Unlock()
		for _, item := range pending {
			if !item.cancelled {
				item.done <- ErrPriorityWriterClosed
			}
		}
		select {
		case w.notify <- struct{}{}:
		default:
		}
	})
}

func (w *PriorityFrameWriter) popNextLocked() (*queuedFrame, int) {
	for {
		var pick int = -1
		switch {
		case len(w.queues[PriorityControl]) > 0:
			pick = PriorityControl
		case len(w.queues[PriorityInteractive]) > 0 && (len(w.queues[PriorityBulk]) == 0 || w.interactiveStreak < qosInteractiveBurstBeforeBulk):
			pick = PriorityInteractive
		case len(w.queues[PriorityBulk]) > 0:
			pick = PriorityBulk
		case len(w.queues[PriorityInteractive]) > 0:
			pick = PriorityInteractive
		default:
			return nil, -1
		}
		item := w.queues[pick][0]
		w.queues[pick][0] = nil
		w.queues[pick] = w.queues[pick][1:]
		if len(w.queues[pick]) == 0 {
			w.queues[pick] = nil
		}
		if item.cancelled {
			continue
		}
		item.dequeued = true
		if pick == PriorityInteractive {
			w.interactiveStreak++
		} else if pick == PriorityBulk {
			w.interactiveStreak = 0
		}
		return item, pick
	}
}

func (w *PriorityFrameWriter) loop() {
	defer close(w.done)
	for {
		w.mu.Lock()
		if w.closed {
			w.mu.Unlock()
			return
		}
		item, prio := w.popNextLocked()
		recentInteractive := time.Since(w.lastInteractive) < 2*time.Second
		w.mu.Unlock()
		if item == nil {
			<-w.notify
			continue
		}
		writeCtx, cancel := context.WithTimeout(context.Background(), w.writeWait)
		started := time.Now()
		err := w.ws.Write(writeCtx, item.frameType, item.payload)
		dur := time.Since(started)
		cancel()
		item.done <- err
		if err != nil {
			w.Close()
			if w.onFail != nil {
				w.onFail(err)
			}
			return
		}
		// When interactive traffic was recently active and a bulk frame took
		// noticeable wire time, briefly yield to let any arriving P0/P1 frame
		// jump ahead before enqueueing the next large bulk frame onto the socket.
		if prio == PriorityBulk && recentInteractive && dur > 50*time.Millisecond {
			timer := time.NewTimer(25 * time.Millisecond)
			select {
			case <-w.notify:
				timer.Stop()
			case <-timer.C:
			}
		}
	}
}
