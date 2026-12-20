package chatruntime

import (
	"encoding/json"
	"net"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"
)

// Replay a burst bigger than the entry limit through the real frame reader,
// dispatcher and canonical mapper while the first callback holds the worker.
func TestCodexDispatchPlanBurstPreservesTextAndCompletion(t *testing.T) {
	client := NewCodexAppServerClient(CodexAppServerClientOptions{})
	cmd := &exec.Cmd{}
	dispatcher := newCodexRPCDispatch(client, cmd)
	reader, writer := net.Pipe()
	waitDone := make(chan struct{})
	client.cmd, client.dispatch, client.dispatchers = cmd, dispatcher, 1
	client.stdout, client.waitDone, client.retiring = reader, waitDone, true

	var delivered []CodexMappedMessage
	disconnectedAfter := -1
	entered, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	binding := &codexTurnRegistration{binding: CodexTurnBinding{
		OnNotification: func(msg CodexJSONRPCMessage) {
			if msg.Method == "item/started" {
				close(entered)
				<-release
			}
			delivered = append(delivered, MapCodexAppServerMessage(msg, "session", nil))
		},
		OnDisconnected: func(error) { disconnectedAfter = len(delivered) },
	}}
	binding.active.Store(true)
	client.bindings["thread"] = binding
	probe := make(chan codexRPCResult, 1)
	client.pending[canonicalRPCIDKey("probe")] = probe
	go dispatcher.run()
	go client.readLoop(reader, cmd, waitDone, dispatcher)
	t.Cleanup(func() {
		unblock()
		_ = writer.Close()
		<-waitDone
		<-dispatcher.done
	})

	if err := writer.SetWriteDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	encoder := json.NewEncoder(writer)
	send := func(method string, params map[string]any) {
		t.Helper()
		if err := encoder.Encode(map[string]any{"method": method, "params": params}); err != nil {
			t.Fatal(err)
		}
	}
	item := map[string]any{"type": "plan", "id": "plan", "text": ""}
	lifecycle := map[string]any{"threadId": "thread", "turnId": "turn", "item": item}
	send("item/started", lifecycle)
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("worker did not enter the first callback")
	}
	fragments := []string{" ", "计", "\n", "🧭", "\t", "e", "\u0301", ""}
	var expected strings.Builder
	for i := 0; i < 344; i++ {
		chunk := fragments[i%len(fragments)]
		expected.WriteString(chunk)
		send("item/plan/delta", map[string]any{"threadId": "thread", "turnId": "turn", "itemId": "plan", "delta": chunk})
	}
	item["text"] = expected.String()
	send("item/completed", lifecycle)
	send("turn/completed", map[string]any{"threadId": "thread", "turn": map[string]any{"id": "turn", "status": "completed"}})
	if err := encoder.Encode(map[string]any{"id": "probe", "result": map[string]any{"ok": true}}); err != nil {
		t.Fatal(err)
	}
	select {
	case response := <-probe:
		if response.err != nil || response.result["ok"] != true {
			t.Fatalf("RPC response while worker blocked: %+v", response)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("reader blocked behind the notification worker")
	}

	_ = writer.Close()
	unblock()
	select {
	case <-dispatcher.done:
	case <-time.After(5 * time.Second):
		t.Fatal("notifications did not drain")
	}
	wantTypes := []string{"timeline.item.started", "timeline.item.delta", "timeline.item.completed", "turn.completed"}
	if len(delivered) != len(wantTypes) || disconnectedAfter != len(wantTypes) {
		t.Fatalf("deliveries=%d, disconnect after=%d", len(delivered), disconnectedAfter)
	}
	for i, want := range wantTypes {
		if delivered[i].Type != want || delivered[i].TurnID != "turn" {
			t.Fatalf("delivery %d: %+v", i, delivered[i])
		}
	}
	delta := delivered[1]
	if delta.ItemID != "plan" || delta.Payload["chunk"] != expected.String() {
		t.Fatalf("coalesced plan: %#v", delta)
	}
	completed, _ := delivered[2].Payload["item"].(map[string]any)
	if completed["content"] != expected.String() || completed["status"] != "completed" || delivered[3].Payload["status"] != "completed" {
		t.Fatalf("item and turn completion: %#v, %#v", completed, delivered[3])
	}
}

func TestCodexDispatchTextBoundaries(t *testing.T) {
	callbacks := CodexTurnBinding{OnNotification: func(CodexJSONRPCMessage) {}, OnServerRequest: func(CodexJSONRPCMessage) {}}
	binding, otherBinding := &codexTurnRegistration{binding: callbacks}, &codexTurnRegistration{binding: callbacks}
	base := map[string]any{"threadId": "thread", "turnId": "turn", "itemId": "item", "delta": " x\n"}
	for _, tc := range []struct {
		name, method, nextMethod string
		first, next              map[string]any
		rebind, request, merge   bool
		extraEnvelopeField       bool
	}{
		{name: "plan", method: "item/plan/delta", merge: true},
		{name: "assistant", method: "item/agentMessage/delta", merge: true},
		{name: "content", method: "item/reasoning/textDelta", first: map[string]any{"contentIndex": 0}, merge: true},
		{name: "summary", method: "item/reasoning/summaryTextDelta", first: map[string]any{"summaryIndex": 8}, merge: true},
		{name: "thread", method: "item/plan/delta", next: map[string]any{"threadId": "other"}},
		{name: "turn", method: "item/plan/delta", next: map[string]any{"turnId": "other"}},
		{name: "item", method: "item/plan/delta", next: map[string]any{"itemId": "other"}},
		{name: "binding", method: "item/plan/delta", rebind: true},
		{name: "channel", method: "item/plan/delta", nextMethod: "item/agentMessage/delta"},
		{name: "part index", method: "item/reasoning/textDelta", first: map[string]any{"contentIndex": 1}, next: map[string]any{"contentIndex": 2}},
		{name: "missing index", method: "item/reasoning/summaryTextDelta"},
		{name: "invalid index", method: "item/reasoning/textDelta", first: map[string]any{"contentIndex": -1}},
		{name: "future envelope field", method: "item/plan/delta", extraEnvelopeField: true},
		{name: "future field", method: "item/plan/delta", first: map[string]any{"metadata": "keep"}},
		{name: "missing turn", method: "item/plan/delta", first: map[string]any{"turnId": ""}},
		{name: "wrong delta type", method: "item/plan/delta", first: map[string]any{"delta": false}},
		{name: "tool output", method: "item/commandExecution/outputDelta", merge: true},
		{name: "server request", method: "item/plan/delta", request: true},
		{name: "item completion", method: "item/plan/delta", nextMethod: "item/completed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := NewCodexAppServerClient(CodexAppServerClientOptions{})
			cmd := &exec.Cmd{}
			client.cmd = cmd
			dispatcher := newCodexRPCDispatch(client, cmd)
			params := CloneMap(base)
			for k, v := range tc.first {
				params[k] = v
			}
			enq := func(method string, registration *codexTurnRegistration, request bool) {
				t.Helper()
				client.bindings[params["threadId"].(string)] = registration
				frame := map[string]any{"jsonrpc": "2.0", "method": method, "params": params}
				if request {
					frame["id"] = "approval"
				}
				if tc.extraEnvelopeField {
					frame["future"] = true
				}
				raw, err := json.Marshal(frame)
				if err != nil {
					t.Fatal(err)
				}
				if err := client.dispatchLine(cmd, dispatcher, raw); err != nil {
					t.Fatal(err)
				}
			}
			enq(tc.method, binding, false)
			for k, v := range tc.next {
				params[k] = v
			}
			next := binding
			if tc.rebind {
				next = otherBinding
			}
			method := tc.nextMethod
			if method == "" {
				method = tc.method
			}
			enq(method, next, tc.request)
			want := 2
			if tc.merge {
				want = 1
			}
			if dispatcher.count != want {
				t.Fatalf("queue entries=%d, want %d", dispatcher.count, want)
			}
			if tc.merge {
				got := dispatcher.entries[0].textBatch.notificationParams()
				if got["delta"] != " x\n x\n" {
					t.Fatalf("coalesced text=%q", got["delta"])
				}
				for key, want := range tc.first {
					index, valid := asSafeInt64(got[key])
					if !valid || index != int64(want.(int)) {
						t.Fatalf("coalesced index %s=%v, want %v", key, got[key], want)
					}
				}
			}
			// A third matching delta cannot jump across the previous event.
			if !tc.merge && (tc.nextMethod != "" || tc.request) {
				enq(tc.method, binding, false)
				if dispatcher.count != 3 {
					t.Fatalf("delta crossed barrier %q", method)
				}
			}
		})
	}
}

func TestCodexDispatchOverflowRetainsLimitsAndDiagnostics(t *testing.T) {
	assertLimit := func(d *codexRPCDispatch, event codexQueuedNotification, reason string) {
		t.Helper()
		entries, bytes := d.count, d.bytes
		err, ok := AsRuntimeError(d.enqueue(event))
		if !ok || err.Code != "codex_app_server_notification_overflow" || err.Details["reason"] != reason ||
			err.Details["pendingEntries"] != entries || err.Details["activeEntries"] != d.active ||
			err.Details["bufferedBytes"] != bytes || err.Details["incomingBytes"] != event.bytes ||
			err.Details["entryLimit"] != codexDispatchCapacity || err.Details["byteLimit"] != codexDispatchByteLimit {
			t.Fatalf("unexpected overflow: %+v", err)
		}
		if d.count != entries || d.bytes != bytes {
			t.Fatal("rejected notification changed the queue")
		}
		failure := failedTerminalResult(map[string]any{}, err)
		diagnostic, _ := failure.Payload["error"].(map[string]any)
		message, _ := diagnostic["message"].(string)
		if diagnostic["code"] != err.Code || !strings.Contains(message, "("+reason+")") || !strings.Contains(message, "buffered bytes") {
			t.Fatalf("canonical failure hides queue diagnostics: %#v", diagnostic)
		}
	}
	d := newCodexRPCDispatch(nil, nil)
	barrier := codexQueuedNotification{method: "item/completed", bytes: 90}
	for i := 0; i < codexDispatchCapacity; i++ {
		if err := d.enqueue(barrier); err != nil {
			t.Fatal(err)
		}
	}
	assertLimit(d, barrier, "entries")

	d = newCodexRPCDispatch(nil, nil)
	method := "item/agentMessage/delta"
	raw, err := json.Marshal(map[string]any{"method": method, "params": map[string]any{"threadId": "th", "turnId": "tu", "itemId": "i", "delta": "x"}})
	if err != nil {
		t.Fatal(err)
	}
	delta := codexQueuedNotification{method: method, registration: &codexTurnRegistration{}, bytes: codexDispatchByteLimit / 2}
	for i := 0; i < 2; i++ {
		delta.textBatch = codexBatchableText(method, raw)
		if err := d.enqueue(delta); err != nil {
			t.Fatal(err)
		}
	}
	if d.count != 1 || d.bytes != codexDispatchByteLimit {
		t.Fatalf("merged wire accounting: entries=%d, bytes=%d", d.count, d.bytes)
	}
	assertLimit(d, delta, "bytes")
}
