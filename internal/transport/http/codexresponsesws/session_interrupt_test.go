package codexresponsesws

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"

	"github.com/coder/websocket"
	"github.com/madou1217/ai_home/core/requestid"
)

type captureConnection struct {
	writes [][]byte
}

func (connection *captureConnection) Read(context.Context) (websocket.MessageType, []byte, error) {
	return 0, nil, nil
}

func (connection *captureConnection) Write(_ context.Context, _ websocket.MessageType, payload []byte) error {
	connection.writes = append(connection.writes, append([]byte(nil), payload...))
	return nil
}

func (connection *captureConnection) SetReadLimit(int64)                       {}
func (connection *captureConnection) Close(websocket.StatusCode, string) error { return nil }
func (connection *captureConnection) CloseNow() error                          { return nil }

func TestShouldWriteInterruptedFrame(t *testing.T) {
	if shouldWriteInterruptedFrame(nil) {
		t.Fatal("nil observer must not write a frame")
	}
	if shouldWriteInterruptedFrame(&turnObserver{}) {
		t.Fatal("fresh observer must not write a frame")
	}
	if shouldWriteInterruptedFrame(&turnObserver{committed: true, active: true}) {
		t.Fatal("prewarm/non-generating turn must not write a frame")
	}
	if shouldWriteInterruptedFrame(&turnObserver{committed: true, generate: true}) {
		t.Fatal("turn without active flag must not write a frame")
	}
	if !shouldWriteInterruptedFrame(&turnObserver{committed: true, active: true, generate: true}) {
		t.Fatal("committed generating turn must write a frame")
	}
}

type upstreamFailureConnection struct {
	captureConnection
}

func (connection *upstreamFailureConnection) Read(context.Context) (websocket.MessageType, []byte, error) {
	return 0, nil, io.ErrUnexpectedEOF
}

// TestPumpUpstreamToClientWritesFailedFrameAfterCommit 覆盖接线：已交付正文
// 后上游断开，客户端必须先收到带 request id 的 response.failed，再收到关闭。
func TestPumpUpstreamToClientWritesFailedFrameAfterCommit(t *testing.T) {
	client := &captureConnection{}
	session := &managedSession{
		ctx:      requestid.WithContext(context.Background(), "req-pump-1"),
		client:   client,
		upstream: &upstreamFailureConnection{},
	}
	observer := &turnObserver{committed: true, active: true, generate: true}
	results := make(chan pumpResult, 1)
	pumpUpstreamToClient(session, observer, nil, results)
	if len(client.writes) != 1 {
		t.Fatalf("client writes = %d, want 1", len(client.writes))
	}
	if !strings.Contains(string(client.writes[0]), "response.failed") ||
		!strings.Contains(string(client.writes[0]), "req-pump-1") {
		t.Fatalf("unexpected frame: %s", client.writes[0])
	}
	result := <-results
	if result.source != pumpSourceUpstream {
		t.Fatalf("result source = %v", result.source)
	}
}

// TestPumpUpstreamToClientKeepsPrecommitClose 保证没交付正文时仍按 1011 关闭，
// 让 Codex 换号重试，而不是把上游抖动当成本轮终态。
func TestPumpUpstreamToClientKeepsPrecommitClose(t *testing.T) {
	client := &captureConnection{}
	session := &managedSession{
		ctx:      context.Background(),
		client:   client,
		upstream: &upstreamFailureConnection{},
	}
	observer := &turnObserver{active: true, generate: true}
	results := make(chan pumpResult, 1)
	pumpUpstreamToClient(session, observer, nil, results)
	if len(client.writes) != 0 {
		t.Fatalf("precommit close must not write a frame, got %s", client.writes[0])
	}
}

func TestWriteUpstreamInterruptedFrameCarriesRequestID(t *testing.T) {
	connection := &captureConnection{}
	session := &managedSession{ctx: context.Background(), client: connection}
	writeUpstreamInterruptedFrame(session, "req-xyz789")
	if len(connection.writes) != 1 {
		t.Fatalf("writes = %d, want 1", len(connection.writes))
	}
	payload := string(connection.writes[0])
	var frame struct {
		Type     string `json:"type"`
		Request  string `json:"aih_request_id"`
		Response struct {
			Status string `json:"status"`
			Error  struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		} `json:"response"`
	}
	if err := json.Unmarshal([]byte(payload), &frame); err != nil {
		t.Fatalf("decode frame: %v", err)
	}
	if frame.Type != "response.failed" || frame.Response.Status != "failed" {
		t.Fatalf("unexpected frame: %s", payload)
	}
	if frame.Request != "req-xyz789" || !strings.Contains(frame.Response.Error.Message, "req-xyz789") {
		t.Fatalf("request id missing: %s", payload)
	}
}
