package chatruntime

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	codexDispatchCapacity  = 256
	codexDispatchByteLimit = 16 << 20
)

type codexTurnRegistration struct {
	binding CodexTurnBinding
	legacy  bool // only legacy registrations may be released by thread name
	active  atomic.Bool
	owners  atomic.Pointer[stageToolOwners] // one committed tool prefix, never shared across bindings
	cmd     *exec.Cmd                       // guarded by client.mu; survives successful recovery of the same binding.
}

type codexQueuedNotification struct {
	id            any
	method        string
	params        json.RawMessage
	registration  *codexTurnRegistration
	serverRequest bool
	textBatch     *codexTextBatch
	bytes         int
}

// codexRPCDispatch 用固定环形数组保持连接内通知顺序，同时让 reader 始终可处理响应。
// 条数/原始字节都有限制，包含正在执行的回调；溢出明确断连而不是丢终态或堵 reader。
// 每条连接只有一个 worker，回调内同步 Request 不会自等待。
type codexRPCDispatch struct {
	client                     *CodexAppServerClient
	cmd                        *exec.Cmd
	mu                         sync.Mutex
	ready                      *sync.Cond
	entries                    [codexDispatchCapacity]codexQueuedNotification
	head, count, bytes, active int
	awaitingAnchor             map[*codexTurnRegistration]*codexStageDelivery
	stopped                    bool
	terminal                   map[string]*codexTurnRegistration
	reason                     error
	gated                      bool
	recovering                 bool
	done                       chan struct{}
}

func newCodexRPCDispatch(client *CodexAppServerClient, cmd *exec.Cmd) *codexRPCDispatch {
	d := &codexRPCDispatch{client: client, cmd: cmd, done: make(chan struct{})}
	d.ready = sync.NewCond(&d.mu)
	return d
}

func (d *codexRPCDispatch) enqueue(event codexQueuedNotification) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	overflow := func(reason string) error {
		// Turn settlement exposes the message even when structured details are omitted.
		message := fmt.Sprintf("notification queue rejected frame (%s): %d pending, %d active (limit %d), %d buffered bytes, %d incoming bytes (limit %d)",
			reason, d.count, d.active, codexDispatchCapacity, d.bytes, event.bytes, codexDispatchByteLimit)
		return NewErrorWithMessage("codex_app_server_notification_overflow", http.StatusServiceUnavailable, message, map[string]any{
			"reason": reason, "pendingEntries": d.count, "activeEntries": d.active,
			"bufferedBytes": d.bytes, "incomingBytes": event.bytes,
			"entryLimit": codexDispatchCapacity, "byteLimit": codexDispatchByteLimit,
		})
	}
	if d.stopped {
		return overflow("stopped")
	}
	gate := d.awaitingAnchor[event.registration]
	if gate != nil && !gate.reserveLocked(event.bytes) {
		if !event.serverRequest {
			return nil
		}
		// Retain only the ID needed for a rejection on this pipe.
		event.registration = nil
		event.bytes -= len(event.params)
		event.params = nil
	}
	// Charge every wire byte even when several notifications use one slot.
	if event.bytes > codexDispatchByteLimit-d.bytes {
		return overflow("bytes")
	}
	if d.count > 0 && event.textBatch != nil {
		tail := &d.entries[(d.head+d.count-1)%codexDispatchCapacity]
		if tail.textBatch != nil && tail.registration == event.registration &&
			tail.method == event.method && tail.textBatch.identity == event.textBatch.identity {
			tail.textBatch.chunks = append(tail.textBatch.chunks, event.textBatch.chunks[0])
			tail.bytes += event.bytes
			d.bytes += event.bytes
			return nil
		}
	}
	if d.count+d.active >= codexDispatchCapacity {
		return overflow("entries")
	}
	d.entries[(d.head+d.count)%codexDispatchCapacity] = event
	d.count++
	d.bytes += event.bytes
	d.ready.Signal()
	return nil
}

func (d *codexRPCDispatch) finish(bindings map[string]*codexTurnRegistration, reason error, recovering bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.stopped {
		return
	}
	d.stopped, d.terminal, d.reason, d.recovering = true, bindings, reason, recovering
	if len(d.awaitingAnchor) != 0 {
		// EOF fails pending requests first. An already received ACK may still
		// be committing its anchor; let that owner release its own frames.
		time.AfterFunc(defaultCodexRecoveryCleanupTimeout, d.expireStageDeliveries)
	}
	// Candidate notifications are not committed until history restore succeeds.
	if d.gated {
		clear(d.entries[:])
		d.head = 0
		d.count = 0
		d.bytes = 0
	}
	d.ready.Signal()
}

// Keep early stage frames in the original bounded queue. Only skip the
// registrations awaiting an ACK, preserving FIFO within each registration.
// Neither the reader nor unrelated conversations wait for anchor persistence.
func (d *codexRPCDispatch) nextLocked() (codexQueuedNotification, bool) {
	if d.gated {
		return codexQueuedNotification{}, false
	}
	for offset := 0; offset < d.count; offset++ {
		i := (d.head + offset) % codexDispatchCapacity
		event := d.entries[i]
		if g := d.awaitingAnchor[event.registration]; g != nil && g.err == nil {
			continue
		}
		for i != d.head {
			prev := (i + codexDispatchCapacity - 1) % codexDispatchCapacity
			d.entries[i] = d.entries[prev]
			i = prev
		}
		d.entries[d.head] = codexQueuedNotification{}
		d.head = (d.head + 1) % codexDispatchCapacity
		d.count--
		return event, true
	}
	return codexQueuedNotification{}, false
}

func (d *codexRPCDispatch) run() {
	defer func() { d.client.mu.Lock(); d.client.dispatchers--; d.client.mu.Unlock(); close(d.done) }()
	for {
		d.mu.Lock()
		event, ok := d.nextLocked()
		for !ok && (!d.stopped || len(d.awaitingAnchor) != 0) {
			d.ready.Wait()
			event, ok = d.nextLocked()
		}
		if !ok {
			terminal, reason, recovering := d.terminal, d.reason, d.recovering
			d.terminal = nil
			d.mu.Unlock()
			// 已收到的正常终态先交付，断连是最后一项；不会盖掉排队中的 completed。
			for _, binding := range terminal {
				if recovering {
					continue
				}
				if binding.active.Swap(false) && binding.binding.OnDisconnected != nil {
					binding.binding.OnDisconnected(reason)
				}
			}
			return
		}
		d.active = 1
		d.mu.Unlock()
		d.deliver(event)
		d.mu.Lock()
		d.active = 0
		d.bytes -= event.bytes
		d.mu.Unlock()
	}
}

func (d *codexRPCDispatch) deliver(event codexQueuedNotification) {
	registration := event.registration
	if registration == nil || !registration.active.Load() {
		if event.serverRequest {
			_ = d.client.writeConnectionEnvelope(context.Background(), d.cmd, map[string]any{
				"jsonrpc": "2.0", "id": event.id, "error": map[string]any{"code": -32601, "message": "unsupported server request method"},
			})
		}
		return
	}
	var params map[string]any
	if event.textBatch != nil {
		params = event.textBatch.notificationParams()
	} else if len(event.params) > 0 {
		decoder := json.NewDecoder(bytes.NewReader(event.params))
		decoder.UseNumber()
		if err := decoder.Decode(&params); err != nil {
			_ = d.client.disconnectConnection(d.cmd, NewError("codex_app_server_invalid_message", http.StatusBadGateway, nil), false)
			return
		}
	}
	ctx := context.WithValue(context.Background(), codexRPCConnectionKey{}, d.cmd)
	ctx = context.WithValue(ctx, stageDispatchKey{}, d)
	message := CodexJSONRPCMessage{Context: ctx, registration: registration, ID: event.id, Method: event.method, Params: params}
	if event.serverRequest {
		if registration.binding.OnServerRequest != nil {
			registration.binding.OnServerRequest(message)
		}
	} else if registration.binding.OnNotification != nil {
		registration.binding.OnNotification(message)
	}
}

type codexWireEnvelope struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	Result json.RawMessage `json:"result"`
	Error  *CodexRPCError  `json:"error"`
}

func (c *CodexAppServerClient) dispatchLine(cmd *exec.Cmd, dispatcher *codexRPCDispatch, line []byte) error {
	var wire codexWireEnvelope
	if err := json.Unmarshal(line, &wire); err != nil {
		return NewError("codex_app_server_invalid_message", http.StatusBadGateway, nil)
	}
	var id any
	if len(wire.ID) > 0 {
		decoder := json.NewDecoder(bytes.NewReader(wire.ID))
		decoder.UseNumber()
		if err := decoder.Decode(&id); err != nil {
			return NewError("codex_app_server_invalid_message", http.StatusBadGateway, nil)
		}
	}
	method := strings.TrimSpace(wire.Method)
	c.mu.Lock()
	if c.cmd != cmd {
		c.mu.Unlock()
		return nil
	}
	if len(wire.ID) > 0 && method == "" {
		key := canonicalRPCIDKey(id)
		ch := c.pending[key]
		delete(c.pending, key)
		c.mu.Unlock()
		if ch == nil {
			return nil
		}
		result := codexRPCResult{}
		if wire.Error != nil {
			result.err = NewErrorWithMessage("codex_app_server_rpc_error", http.StatusBadGateway, wire.Error.Error(), map[string]any{"rpcCode": wire.Error.Code})
		} else if len(wire.Result) > 0 {
			decoder := json.NewDecoder(bytes.NewReader(wire.Result))
			decoder.UseNumber()
			if err := decoder.Decode(&result.result); err != nil {
				result.err = NewError("codex_app_server_invalid_response", http.StatusBadGateway, nil)
			}
		}
		ch <- result
		close(ch)
		return nil
	}
	c.mu.Unlock()
	if method == "" {
		return nil
	}
	var route struct {
		ThreadID string `json:"threadId"`
		Thread   *struct {
			ThreadID string `json:"threadId"`
		} `json:"turn"`
	}
	if len(wire.Params) > 0 && json.Unmarshal(wire.Params, &route) != nil {
		return NewError("codex_app_server_invalid_message", http.StatusBadGateway, nil)
	}
	threadID := route.ThreadID
	if route.Thread != nil && route.Thread.ThreadID != "" {
		if threadID != "" && threadID != route.Thread.ThreadID {
			threadID = ""
		} else {
			threadID = route.Thread.ThreadID
		}
	}
	c.mu.Lock()
	if c.cmd != cmd {
		c.mu.Unlock()
		return nil
	}
	// An unaddressed frame does not belong to the last remaining thread.
	// Unroutable server requests still receive an error on this connection.
	var registration *codexTurnRegistration
	if threadID != "" && threadID == strings.TrimSpace(threadID) {
		registration = c.bindings[threadID]
	}
	c.mu.Unlock()
	serverRequest := len(wire.ID) > 0
	if !serverRequest && (registration == nil || registration.binding.OnNotification == nil) {
		return nil
	}
	if serverRequest && registration != nil && registration.binding.OnServerRequest == nil {
		registration = nil
	}
	event := codexQueuedNotification{
		id: id, method: method, params: wire.Params, registration: registration, serverRequest: serverRequest, bytes: len(line),
	}
	if !serverRequest {
		event.textBatch = codexBatchableText(method, line)
		if event.textBatch != nil {
			event.params = nil // The parsed fields now own this notification.
		}
	}
	return dispatcher.enqueue(event)
}
