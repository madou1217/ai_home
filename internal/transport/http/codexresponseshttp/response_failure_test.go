package codexresponseshttp

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	runtimecore "github.com/madou1217/ai_home/core/accountruntime"
	"github.com/madou1217/ai_home/internal/adapters/attemptfailure"
	sharedfailure "github.com/madou1217/ai_home/internal/adapters/upstreamfailure"
)

// TestStreamInterruptionFrame 保证只有「已提交且已有正文」的中断才补
// response.failed；其它情况保持原有 error/不补帧语义。
func TestStreamInterruptionFrame(t *testing.T) {
	failureOutcome := func() outcome {
		t.Helper()
		classification, err := sharedfailure.NewClassification(runtimecore.FailureStreamDisconnected, 0)
		if err != nil {
			t.Fatalf("build classification: %v", err)
		}
		failure, err := attemptfailure.New(classification)
		if err != nil {
			t.Fatalf("build failure: %v", err)
		}
		return outcome{sawContent: true, failure: failure}
	}
	cases := []struct {
		name      string
		committed bool
		observed  outcome
		want      streamInterruption
	}{
		{"not committed", false, outcome{sawContent: true}, streamInterruptionNone},
		{"completed", true, outcome{completed: true, sawContent: true}, streamInterruptionNone},
		{"incomplete", true, outcome{incomplete: true, sawContent: true}, streamInterruptionNone},
		{"upstream error frame", true, failureOutcome(), streamInterruptionNone},
		{"no content", true, outcome{}, streamInterruptionFailed},
		{"content delivered", true, outcome{sawContent: true}, streamInterruptionFailed},
	}
	for _, testCase := range cases {
		if got := streamInterruptionFrame(testCase.committed, testCase.observed); got != testCase.want {
			t.Fatalf("%s: streamInterruptionFrame() = %v, want %v", testCase.name, got, testCase.want)
		}
	}
}

func TestWriteStreamFailedFrameCarriesRequestID(t *testing.T) {
	recorder := httptest.NewRecorder()
	writeStreamFailedFrame(recorder, "resp_upstream", "req-abc123")
	body := recorder.Body.String()
	if !strings.Contains(body, "event: response.failed") {
		t.Fatalf("missing response.failed event: %q", body)
	}
	payload := strings.TrimSpace(strings.SplitN(body, "data: ", 2)[1])
	var frame struct {
		Type     string `json:"type"`
		Request  string `json:"aih_request_id"`
		Response struct {
			ID     string `json:"id"`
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
	if frame.Type != "response.failed" || frame.Response.Status != "failed" || frame.Response.ID != "resp_upstream" {
		t.Fatalf("unexpected frame: %+v", frame)
	}
	if frame.Request != "req-abc123" {
		t.Fatalf("aih_request_id = %q", frame.Request)
	}
	if !strings.Contains(frame.Response.Error.Message, "req-abc123") {
		t.Fatalf("message lost request id: %q", frame.Response.Error.Message)
	}
}
