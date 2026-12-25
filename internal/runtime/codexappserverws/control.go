package codexappserverws

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
)

const controlRequestPrefix = "_aih_ctrl_"

var (
	ErrControlClosed       = errors.New("codex_bridge_closed")
	ErrControlNoThread     = errors.New("codex_no_active_thread")
	ErrControlWriteFailed  = errors.New("codex_control_write_failed")
	ErrControlRPCFailed    = errors.New("codex_control_rpc_failed")
	ErrControlInvalidInput = errors.New("codex_control_invalid_input")
)

// ControlStatus describes the live thread/turn state observed on the bridged
// Codex app-server connection.
type ControlStatus struct {
	Ready        bool   `json:"ready"`
	ThreadID     string `json:"threadId,omitempty"`
	ActiveTurnID string `json:"activeTurnId,omitempty"`
	State        string `json:"state"`
}

// ControlSendResult is the protocol receipt returned by Codex app-server for a
// control-initiated turn/start or turn/steer call.
type ControlSendResult struct {
	ReceiptStatus string `json:"receiptStatus"`
	ThreadID      string `json:"threadId"`
	TurnID        string `json:"turnId,omitempty"`
}

// ControlRPCError carries a JSON-RPC error returned by Codex app-server.
type ControlRPCError struct {
	Code    int
	Message string
}

func (e *ControlRPCError) Error() string {
	if e == nil {
		return ""
	}
	if e.Message != "" {
		return fmt.Sprintf("codex app-server rpc %d: %s", e.Code, e.Message)
	}
	return fmt.Sprintf("codex app-server rpc %d", e.Code)
}

type controlResponse struct {
	result json.RawMessage
	rpcErr *ControlRPCError
	err    error
}

type pendingClientKind int

const (
	pendingClientThread pendingClientKind = iota + 1
	pendingClientTurn
)

// ControlBridge multiplexes authenticated local control RPC calls onto an
// active BridgeStdio session while passively tracking the TUI's active thread
// and turn IDs.
type ControlBridge struct {
	mu      sync.Mutex
	stdinMu sync.Mutex

	writeFn func(context.Context, []byte) error
	closed  bool
	seq     atomic.Uint64

	activeThreadID string
	activeTurnID   string
	approvalPolicy json.RawMessage
	sandboxPolicy  json.RawMessage

	pendingClient  map[string]pendingClientKind
	pendingControl map[string]chan controlResponse
}

// NewControlBridge constructs a bridge ready to attach to FrameBridgeOptions.
func NewControlBridge() *ControlBridge {
	return &ControlBridge{
		pendingClient:  make(map[string]pendingClientKind),
		pendingControl: make(map[string]chan controlResponse),
	}
}

func (b *ControlBridge) attachWriter(writeFn func(context.Context, []byte) error) {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.writeFn = writeFn
	b.mu.Unlock()
}

// writeLine serializes writes to stdio.Stdin across client forwarding and
// control RPC calls so JSON-RPC frames never interleave.
func (b *ControlBridge) writeLine(ctx context.Context, stdin io.Writer, frame []byte) error {
	if b == nil {
		_, err := stdin.Write(frame)
		if err == nil {
			_, err = stdin.Write([]byte{'\n'})
		}
		return err
	}
	b.stdinMu.Lock()
	defer b.stdinMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	_, err := stdin.Write(frame)
	if err == nil {
		_, err = stdin.Write([]byte{'\n'})
	}
	return err
}

// Close marks the bridge closed and unblocks any in-flight control calls.
func (b *ControlBridge) Close() {
	if b == nil {
		return
	}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.closed = true
	pending := b.pendingControl
	b.pendingControl = make(map[string]chan controlResponse)
	b.writeFn = nil
	b.mu.Unlock()
	for _, ch := range pending {
		ch <- controlResponse{err: ErrControlClosed}
		close(ch)
	}
}

// Status returns the current thread and turn state observed on the connection.
func (b *ControlBridge) Status() ControlStatus {
	if b == nil {
		return ControlStatus{Ready: false, State: "offline"}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed || b.writeFn == nil {
		return ControlStatus{Ready: false, State: "offline"}
	}
	state := "idle"
	if b.activeThreadID == "" {
		state = "starting"
	} else if b.activeTurnID != "" {
		state = "working"
	}
	return ControlStatus{
		Ready:        true,
		ThreadID:     b.activeThreadID,
		ActiveTurnID: b.activeTurnID,
		State:        state,
	}
}

// ObserveClientMessage tracks client-initiated thread and turn requests and
// caches the latest approval/sandbox policy seen on client turn/start calls.
func (b *ControlBridge) ObserveClientMessage(raw []byte) {
	if b == nil {
		return
	}
	var payload map[string]json.RawMessage
	if json.Unmarshal(raw, &payload) != nil {
		return
	}
	method := jsonString(payload["method"])
	if method == "" {
		return
	}
	id := requestIDKey(payload["id"])
	var kind pendingClientKind
	switch method {
	case "thread/start", "thread/resume", "thread/fork":
		kind = pendingClientThread
	case "turn/start":
		kind = pendingClientTurn
	default:
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if kind == pendingClientTurn {
		var params map[string]json.RawMessage
		if json.Unmarshal(payload["params"], &params) == nil {
			if len(params["approvalPolicy"]) > 0 && string(params["approvalPolicy"]) != "null" {
				b.approvalPolicy = append(json.RawMessage(nil), params["approvalPolicy"]...)
			}
			if len(params["sandboxPolicy"]) > 0 && string(params["sandboxPolicy"]) != "null" {
				b.sandboxPolicy = append(json.RawMessage(nil), params["sandboxPolicy"]...)
			}
			if threadID := jsonString(params["threadId"]); threadID != "" {
				b.activeThreadID = threadID
			}
		}
	}
	if id != "" {
		b.pendingClient[id] = kind
	}
}

// HandleServerMessage intercepts responses for internal control requests and
// passively updates activeThreadID/activeTurnID from TUI traffic.
func (b *ControlBridge) HandleServerMessage(raw []byte) bool {
	if b == nil {
		return false
	}
	var payload map[string]json.RawMessage
	if json.Unmarshal(raw, &payload) != nil {
		return false
	}
	method := jsonString(payload["method"])
	if method == "" {
		// Response frame.
		if rawID := jsonString(payload["id"]); strings.HasPrefix(rawID, controlRequestPrefix) {
			b.mu.Lock()
			ch, ok := b.pendingControl[rawID]
			if ok {
				delete(b.pendingControl, rawID)
			}
			b.mu.Unlock()
			if !ok {
				return true
			}
			resp := controlResponse{result: payload["result"]}
			if len(payload["error"]) > 0 && string(payload["error"]) != "null" {
				var parsed struct {
					Code    int    `json:"code"`
					Message string `json:"message"`
				}
				if json.Unmarshal(payload["error"], &parsed) == nil {
					resp.rpcErr = &ControlRPCError{Code: parsed.Code, Message: parsed.Message}
				} else {
					resp.rpcErr = &ControlRPCError{Code: -1, Message: string(payload["error"])}
				}
			}
			ch <- resp
			close(ch)
			return true
		}

		id := requestIDKey(payload["id"])
		if id == "" {
			return false
		}
		b.mu.Lock()
		kind, tracked := b.pendingClient[id]
		if tracked {
			delete(b.pendingClient, id)
		}
		b.mu.Unlock()
		if !tracked {
			return false
		}
		switch kind {
		case pendingClientThread:
			if threadID := responseThreadID(payload["result"]); threadID != "" {
				turnID := responseActiveTurnID(payload["result"])
				b.mu.Lock()
				if b.activeThreadID != threadID {
					b.activeTurnID = ""
				}
				b.activeThreadID = threadID
				if turnID != "" {
					b.activeTurnID = turnID
				}
				b.mu.Unlock()
			}
		case pendingClientTurn:
			if turnID := responseTurnID(payload["result"]); turnID != "" {
				b.mu.Lock()
				b.activeTurnID = turnID
				b.mu.Unlock()
			}
		}
		return false
	}

	// Notification frame.
	var params map[string]json.RawMessage
	if json.Unmarshal(payload["params"], &params) != nil {
		return false
	}
	switch method {
	case "thread/started":
		if threadID := extractNestedID(params["thread"]); threadID != "" {
			b.mu.Lock()
			if b.activeThreadID != threadID {
				b.activeTurnID = ""
			}
			b.activeThreadID = threadID
			b.mu.Unlock()
		}
	case "turn/started":
		threadID := jsonString(params["threadId"])
		turnID := extractNestedID(params["turn"])
		b.mu.Lock()
		if threadID != "" {
			b.activeThreadID = threadID
		}
		if turnID != "" {
			b.activeTurnID = turnID
		}
		b.mu.Unlock()
	case "turn/completed":
		threadID := jsonString(params["threadId"])
		turnID := extractNestedID(params["turn"])
		b.mu.Lock()
		if (turnID != "" && turnID == b.activeTurnID) || (threadID != "" && threadID == b.activeThreadID) {
			b.activeTurnID = ""
		}
		b.mu.Unlock()
	}
	return false
}

// SendMessage submits a text message via turn/steer (when a turn is active and
// mode != "turn") or turn/start against the live Codex thread.
func (b *ControlBridge) SendMessage(ctx context.Context, body, mode string) (ControlSendResult, error) {
	if strings.TrimSpace(body) == "" {
		return ControlSendResult{}, ErrControlInvalidInput
	}
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode != "" && mode != "auto" && mode != "turn" && mode != "steer" {
		return ControlSendResult{}, ErrControlInvalidInput
	}
	b.mu.Lock()
	if b.closed || b.writeFn == nil {
		b.mu.Unlock()
		return ControlSendResult{}, ErrControlClosed
	}
	threadID := b.activeThreadID
	turnID := b.activeTurnID
	approvalPolicy := append(json.RawMessage(nil), b.approvalPolicy...)
	sandboxPolicy := append(json.RawMessage(nil), b.sandboxPolicy...)
	b.mu.Unlock()

	if threadID == "" {
		return ControlSendResult{}, ErrControlNoThread
	}

	input := []map[string]any{{"type": "text", "text": body}}
	if turnID != "" && mode != "turn" {
		params := map[string]any{
			"threadId":       threadID,
			"expectedTurnId": turnID,
			"input":          input,
		}
		_, err := b.call(ctx, "turn/steer", params)
		if err == nil {
			return ControlSendResult{
				ReceiptStatus: "steered",
				ThreadID:      threadID,
				TurnID:        turnID,
			}, nil
		}
		var rpcErr *ControlRPCError
		if errors.As(err, &rpcErr) && mode != "steer" && isCompletedTurnSteerError(rpcErr) {
			// Turn settled during the race; fall through once to turn/start.
		} else {
			return ControlSendResult{}, err
		}
	} else if mode == "steer" {
		return ControlSendResult{}, fmt.Errorf("%w: no active turn to steer", ErrControlRPCFailed)
	}

	params := map[string]any{
		"threadId": threadID,
		"input":    input,
	}
	raw, err := b.call(ctx, "turn/start", params)
	if err != nil {
		var rpcErr *ControlRPCError
		if errors.As(err, &rpcErr) && len(approvalPolicy) > 0 && isPolicyRequiredError(rpcErr) {
			var policyVal any
			if json.Unmarshal(approvalPolicy, &policyVal) == nil {
				params["approvalPolicy"] = policyVal
			}
			if len(sandboxPolicy) > 0 {
				var sandboxVal any
				if json.Unmarshal(sandboxPolicy, &sandboxVal) == nil {
					params["sandboxPolicy"] = sandboxVal
				}
			}
			raw, err = b.call(ctx, "turn/start", params)
		}
		if err != nil {
			return ControlSendResult{}, err
		}
	}
	newTurnID := responseTurnID(raw)
	if newTurnID != "" {
		b.mu.Lock()
		b.activeThreadID = threadID
		b.activeTurnID = newTurnID
		b.mu.Unlock()
	}
	return ControlSendResult{
		ReceiptStatus: "accepted",
		ThreadID:      threadID,
		TurnID:        newTurnID,
	}, nil
}

func (b *ControlBridge) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	id := fmt.Sprintf("%s%d", controlRequestPrefix, b.seq.Add(1))
	frame, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
		"params":  params,
	})
	if err != nil {
		return nil, err
	}
	ch := make(chan controlResponse, 1)
	b.mu.Lock()
	if b.closed || b.writeFn == nil {
		b.mu.Unlock()
		return nil, ErrControlClosed
	}
	writeFn := b.writeFn
	b.pendingControl[id] = ch
	b.mu.Unlock()

	if err := writeFn(ctx, frame); err != nil {
		b.mu.Lock()
		delete(b.pendingControl, id)
		b.mu.Unlock()
		return nil, fmt.Errorf("%w: %v", ErrControlWriteFailed, err)
	}

	select {
	case resp := <-ch:
		if resp.err != nil {
			return nil, resp.err
		}
		if resp.rpcErr != nil {
			return nil, resp.rpcErr
		}
		return resp.result, nil
	case <-ctx.Done():
		b.mu.Lock()
		delete(b.pendingControl, id)
		b.mu.Unlock()
		return nil, ctx.Err()
	}
}

func isCompletedTurnSteerError(err *ControlRPCError) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Message)
	return strings.Contains(msg, "no active turn") ||
		strings.Contains(msg, "not active") ||
		strings.Contains(msg, "expected turn") ||
		strings.Contains(msg, "turn mismatch") ||
		strings.Contains(msg, "already completed") ||
		strings.Contains(msg, "no running turn")
}

func isPolicyRequiredError(err *ControlRPCError) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Message)
	return strings.Contains(msg, "approval") || strings.Contains(msg, "sandbox") || strings.Contains(msg, "missing field")
}

func extractNestedID(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) != nil {
		return ""
	}
	return jsonString(obj["id"])
}

func responseTurnID(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var result map[string]json.RawMessage
	if json.Unmarshal(raw, &result) != nil {
		return ""
	}
	if id := extractNestedID(result["turn"]); id != "" {
		return id
	}
	return jsonString(result["turnId"])
}

func responseActiveTurnID(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var result map[string]json.RawMessage
	if json.Unmarshal(raw, &result) != nil {
		return ""
	}
	var thread struct {
		Turns []struct {
			ID     string `json:"id"`
			Status string `json:"status"`
		} `json:"turns"`
	}
	if json.Unmarshal(result["thread"], &thread) != nil {
		return ""
	}
	for i := len(thread.Turns) - 1; i >= 0; i-- {
		status := strings.ToLower(strings.TrimSpace(thread.Turns[i].Status))
		if status == "inprogress" || status == "in_progress" || status == "running" {
			return strings.TrimSpace(thread.Turns[i].ID)
		}
	}
	return ""
}
