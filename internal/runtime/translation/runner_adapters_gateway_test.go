package translation

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestExecuteGatewayStreamAndHumanizeError(t *testing.T) {
	ctx := context.Background()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("unexpected gateway path: %s", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer test-gw-key" {
			t.Errorf("unexpected gateway auth header: %q", r.Header.Get("Authorization"))
		}
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		chunks := []string{
			`data: {"choices":[{"delta":{"content":"你好，"}}]}`,
			`data: {"choices":[{"delta":{"content":"世界"}}],"usage":{"prompt_tokens":10,"completion_tokens":4,"total_tokens":14}}`,
			`data: [DONE]`,
		}
		for _, c := range chunks {
			_, _ = fmt.Fprintf(w, "%s\n\n", c)
			if flusher != nil {
				flusher.Flush()
			}
		}
	}))
	defer srv.Close()

	var deltas []string
	res := ExecuteGatewayStream(ctx, GatewayConfig{
		BaseURL:          func() string { return srv.URL },
		ClientKey:        func() string { return "test-gw-key" },
		HTTPClient:       srv.Client(),
		FirstByteTimeout: 3 * time.Second,
		IdleTimeout:      3 * time.Second,
	}, GatewayStreamInput{
		Model:      "gpt-5-mini",
		Provider:   "codex",
		SessionKey: "sess_1",
		Messages:   []ChatMessage{{Role: "user", Content: "Hello, world"}},
	}, func(ev StreamEvent) {
		if ev.Type == "delta" {
			deltas = append(deltas, ev.Content)
		}
	})
	if !res.OK || res.Text != "你好，世界" || len(deltas) != 2 || res.Usage == nil || res.Usage.TotalTokens != 14 {
		t.Fatalf("ExecuteGatewayStream failed: %+v deltas=%v", res, deltas)
	}

	msg := HumanizeUpstreamError(`{"error":"no_available_account","retryAfterSeconds":12,"availability":{"reasons":[{"reason":"codex quota_exhausted for model gpt-5 (schedulable: false)"}]}}`, 429, "gpt-5", "codex")
	if msg == "" || strings.Contains(msg, "{") {
		t.Fatalf("HumanizeUpstreamError returned raw json or empty: %q", msg)
	}
}

func TestRunRoutesAndHedging(t *testing.T) {
	ctx := context.Background()

	// 1. 第一条慢于对冲阈值，第二条快速成功（使用 ExecuteHedged 验证并发对冲；RunRoutes 为顺序回退）
	var primaryCalls, secondaryCalls atomic.Int32
	events := make([]StreamEvent, 0)
	res := RunRoutes(ctx, ExecuteRouteInput{
		Operation: "selection",
		Text:      "Hello",
		Source:    "en",
		Target:    "zh-Hans",
	}, RunOptions{
		Operation:     "selection",
		HedgeDisabled: true,
		Routes: []Route{
			{ID: "r1", Provider: "deepl", Model: "deepl-default", Enabled: true, Priority: 0, Operations: []string{"selection"}},
			{ID: "r2", Provider: "aih-gateway", Model: "gpt-5-mini", ModelProvider: "codex", Enabled: true, Priority: 1, Operations: []string{"selection"}},
		},
		ExecuteRoute: func(c context.Context, in ExecuteRouteInput, emit func(StreamEvent)) RunResult {
			if in.Route.ID == "r1" {
				primaryCalls.Add(1)
				return adapterFailure("timeout", "slow", 504, true)
			}
			secondaryCalls.Add(1)
			emit(StreamEvent{Type: "delta", Content: "你好"})
			return RunResult{OK: true, Text: "你好", Route: &in.Route}
		},
	}, func(ev StreamEvent) {
		events = append(events, ev)
	})
	if !res.OK || res.Text != "你好" || res.Route == nil || res.Route.ID != "r2" {
		t.Fatalf("sequential failover RunRoutes mismatch: %+v", res)
	}
	if primaryCalls.Load() != 1 || secondaryCalls.Load() != 1 {
		t.Fatalf("expected 1 call each, got primary=%d secondary=%d", primaryCalls.Load(), secondaryCalls.Load())
	}

	// 2. 验证 ExecuteHedged 首字对冲竞速
	hedgeRes := ExecuteHedged(ctx, []time.Duration{15 * time.Millisecond}, func(c context.Context, emit func(StreamEvent), idx int) RunResult {
		if idx == 0 {
			select {
			case <-time.After(150 * time.Millisecond):
				return adapterFailure("slow", "slow", 504, true)
			case <-c.Done():
				return abortedRunResult()
			}
		}
		emit(StreamEvent{Type: "delta", Content: "快译"})
		return RunResult{OK: true, Text: "快译"}
	}, nil)
	if !hedgeRes.OK || hedgeRes.Text != "快译" {
		t.Fatalf("ExecuteHedged mismatch: %+v", hedgeRes)
	}

	// 3. 已有局部输出后中途失败 -> 绝不切换到备用路由
	var fallbackCalled atomic.Bool
	partialRes := RunRoutes(ctx, ExecuteRouteInput{
		Operation: "selection",
		Text:      "Hello",
		Source:    "en",
		Target:    "zh-Hans",
	}, RunOptions{
		Operation:     "selection",
		HedgeDisabled: true,
		Routes: []Route{
			{ID: "r1", Provider: "aih-gateway", Model: "m1", Enabled: true, Priority: 0, Operations: []string{"selection"}},
			{ID: "r2", Provider: "aih-gateway", Model: "m2", Enabled: true, Priority: 1, Operations: []string{"selection"}},
		},
		ExecuteRoute: func(_ context.Context, in ExecuteRouteInput, emit func(StreamEvent)) RunResult {
			if in.Route.ID == "r1" {
				emit(StreamEvent{Type: "delta", Content: "partial-"})
				return RunResult{OK: false, Error: &ExecutionError{Code: "midstream_fail", Message: "断流", Retryable: true}}
			}
			fallbackCalled.Store(true)
			return RunResult{OK: true, Text: "should-not-happen"}
		},
	}, func(_ StreamEvent) {})
	if partialRes.OK || fallbackCalled.Load() {
		t.Fatalf("must not fail over after partial output: res=%+v fallbackCalled=%v", partialRes, fallbackCalled.Load())
	}

	// 4. ResolveTranslationRequestRoutes 校验保存的路由解析与 JSON 编解码兼容
	b, _ := json.Marshal(Route{ID: "x", Provider: "deepl", Model: "deepl-default", Enabled: true, Priority: 0, Operations: []string{"selection"}})
	var rawSlice []any
	_ = json.Unmarshal([]byte("["+string(b)+"]"), &rawSlice)
	routes, m, p, err := ResolveTranslationRequestRoutes(true, rawSlice, "", "", "selection", ModelCatalog{
		DefaultModel:    "gpt-5-mini",
		DefaultProvider: "codex",
	}, nil)
	if err != nil || len(routes) != 1 || routes[0].Provider != "deepl" || m != "deepl-default" || p != "" {
		t.Fatalf("ResolveTranslationRequestRoutes mismatch: routes=%+v m=%q p=%q err=%v", routes, m, p, err)
	}
}
