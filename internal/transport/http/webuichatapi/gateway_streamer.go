package webuichatapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/madou1217/ai_home/application/inferencegateway"
	runtimecore "github.com/madou1217/ai_home/core/accountruntime"
	"github.com/madou1217/ai_home/core/requestid"
	"github.com/madou1217/ai_home/internal/adapters/attemptfailure"
	"github.com/madou1217/ai_home/internal/runtime/chatruntime"
	"github.com/madou1217/ai_home/internal/transport/http/inferenceapi"
)

// GatewayChatTurnStreamer uses the complete gateway, including canonical
// providers, aliases, account routing and its single usage recorder.
type GatewayChatTurnStreamer struct {
	Client    HTTPClient
	ClientKey func() string
	BaseURL   string
}

func (s *GatewayChatTurnStreamer) StreamTurn(ctx context.Context, input chatruntime.ChatTurnStreamRequest, emit func(chatruntime.ChatTurnStreamEvent) error) error {
	if s.Client == nil || s.ClientKey == nil {
		return chatruntime.NewError("chat_gateway_unavailable", http.StatusServiceUnavailable, nil)
	}
	payload := map[string]any{
		"model": input.Model, "messages": input.Messages, "stream": true,
		"stream_options": map[string]any{"include_usage": true},
	}
	if input.ReasoningEffort != "" {
		payload["reasoning_effort"] = input.ReasoningEffort
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	// The in-process transport bypasses the public request-ID middleware.
	id := requestid.Sanitize(input.TurnID)
	if id == "" {
		id = requestid.New()
	}
	ctx, cancel := context.WithCancel(requestid.WithContext(ctx, id))
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost,
		strings.TrimRight(s.BaseURL, "/")+"/v1/chat/completions", bytes.NewReader(body))
	if err != nil {
		return err
	}
	request.Header.Set(requestid.HeaderName, id)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "text/event-stream")
	request.Header.Set("Authorization", "Bearer "+s.ClientKey())
	request.Header.Set("X-Session-Id", input.SessionID)
	var retryAt atomic.Int64
	if input.AccountRef != "" {
		// Selecting one account in Chat is not the gateway's soft preference.
		// A failure/cooldown must not send the conversation to a second account.
		request.Header.Set(inferenceapi.AccountRefHeader, input.AccountRef)
		pinned, err := inferenceapi.ContextWithPinnedAccount(request)
		if err != nil {
			return chatruntime.ErrInvalid("invalid_account_ref")
		}
		strict, err := inferencegateway.WithStrictPinnedAccount(pinned)
		if err != nil {
			return chatruntime.ErrInvalid("invalid_account_ref")
		}
		// The in-process handler runs on a separate goroutine. No provider
		// diagnostics or private headers are passed through the public API.
		request = request.WithContext(inferencegateway.WithChatCapacityFeedback(strict, func(until time.Time) {
			retryAt.Store(until.UnixMilli())
		}))
	}
	response, err := s.Client.Do(request)
	if err != nil {
		return chatruntime.NewErrorWithMessage("chat_gateway_unavailable", http.StatusServiceUnavailable, "无法连接推理网关，请稍后重试", nil)
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		var doc struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		raw, _ := io.ReadAll(io.LimitReader(response.Body, 1024*1024))
		_ = json.Unmarshal(raw, &doc)
		return gatewayFailure(doc.Error.Code, response.StatusCode, "chat_gateway_request_failed", retryAt.Load())
	}
	started := time.Now()
	var firstToken time.Time
	items := map[string]*gatewayStreamItem{}
	emitDelta := func(kind, text string) error {
		if text == "" {
			return nil
		}
		item := items[kind]
		if item == nil {
			item = &gatewayStreamItem{id: chatruntime.DefaultIDFactory("item")}
			items[kind] = item
			if firstToken.IsZero() {
				firstToken = time.Now()
			}
			if err := emit(chatruntime.ChatTurnStreamEvent{Type: eventTypeTimelineItemStarted,
				Kind: kind, ItemID: item.id, Role: "assistant", CreatedAt: started.UnixMilli()}); err != nil {
				return err
			}
		}
		item.content.WriteString(text)
		return emit(chatruntime.ChatTurnStreamEvent{Type: eventTypeTimelineItemDelta, Kind: kind, ItemID: item.id, Chunk: text})
	}
	reader := newChatStreamReader(response.Body)
	for {
		next, ok, err := reader.Next()
		if err != nil {
			var upstream *upstreamError
			if errors.As(err, &upstream) {
				if upstream.Code == "chat_upstream_error" {
					// Give the in-process handler time to finish [DONE] and accounting.
					// A relay can keep sending heartbeats instead: cancel its pipe even
					// when no more bytes arrive, without replacing the first failure.
					timer := time.AfterFunc(150*time.Millisecond, cancel)
					_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 64<<10))
					timer.Stop()
				}
				return gatewayFailure(upstream.GatewayCode, http.StatusBadGateway, upstream.Code, retryAt.Load())
			}
			failure := streamFailureDetail(err)
			return chatruntime.NewErrorWithMessage(failure.Code, http.StatusBadGateway, failure.Message, nil)
		}
		if !ok {
			break
		}
		if err := emitDelta("reasoning", next.Reasoning); err != nil {
			return err
		}
		if err := emitDelta("message", next.Content); err != nil {
			return err
		}
	}
	if !reader.terminalSeen {
		return chatruntime.NewErrorWithMessage("chat_upstream_stream_incomplete", 502, "上游连接在回复完成前断开，请重试", nil)
	}
	// Drain through handler completion before closing its context: gateway
	// accounting may run after writing the final SSE frame.
	if _, err := io.Copy(io.Discard, response.Body); err != nil {
		return chatruntime.NewErrorWithMessage("chat_upstream_stream_failed", http.StatusBadGateway, "上游流中断", nil)
	}
	if items["message"] == nil {
		return chatruntime.NewErrorWithMessage("chat_upstream_empty_response", 502, "上游未返回回复内容", nil)
	}
	usage, hasUsage := reader.Result()
	completed := time.Now()
	for _, kind := range []string{"reasoning", "message"} {
		item := items[kind]
		if item == nil {
			continue
		}
		var metrics map[string]any
		if kind == "message" {
			metrics = map[string]any{"durationMs": completed.Sub(started).Milliseconds(), "ttftMs": firstToken.Sub(started).Milliseconds()}
			if hasUsage {
				metrics["inputTokens"], metrics["outputTokens"] = int64(usage.InputTokens()), int64(usage.OutputTokens())
			}
		}
		if err := emit(chatruntime.ChatTurnStreamEvent{Type: eventTypeTimelineItemCompleted,
			Kind: kind, ItemID: item.id, Role: "assistant", Content: item.content.String(),
			Metrics: metrics, CreatedAt: started.UnixMilli(), UpdatedAt: completed.UnixMilli()}); err != nil {
			return err
		}
	}
	return emit(chatruntime.ChatTurnStreamEvent{Type: eventTypeTurnCompleted})
}

// gatewayFailure accepts only registered failure kinds as diagnostic codes.
// HTTP errors and post-commit SSE errors must preserve the same safe reason.
func gatewayFailure(code string, status int, fallback string, retryAt int64) error {
	kind := runtimecore.FailureKind(code)
	// A pinned account held back by this model's cooldown is not an empty
	// account pool. Do not reinterpret auth, quota, transport or plugin errors.
	if (kind == runtimecore.FailureModelOverloaded || code == "no_routable_account") && retryAt > time.Now().UnixMilli() {
		return chatruntime.NewErrorWithMessage("chat_upstream_model_overloaded", status,
			"目标模型暂时容量不足，请稍后重试或切换模型", map[string]any{"retryAtMs": retryAt})
	}
	if _, err := runtimecore.PolicyFor(kind); err == nil {
		message := attemptfailure.SafeMessage(kind)
		switch kind {
		case runtimecore.FailureModelOverloaded, runtimecore.FailureRateLimited, runtimecore.FailureUpstreamUnavailable:
			message += "，请稍后重试"
		}
		return chatruntime.NewErrorWithMessage("chat_upstream_"+strings.TrimPrefix(code, "upstream_"), status, message, nil)
	}
	// Unknown relay errors may echo input, credentials or a provider URL.
	// Neither their free text nor arbitrary code strings belong in a chat event.
	message := fmt.Sprintf("AIH 网关请求失败（%d）", status)
	switch code {
	case "account_temporarily_unavailable":
		message = "当前推理并发或频率已达上限，请稍后重试"
	case "account_egress_unavailable":
		message = "账号绑定的网络出口不可用，请检查出口设置"
	case "no_routable_account":
		message = "当前模型没有可用账号，请检查账号状态或稍后重试"
	case "model_not_found":
		message = "当前模型不可用，请重新选择模型"
	case "model_not_allowed", "provider_not_allowed":
		message = "当前密钥无权访问该模型或账号池"
	case "unsupported_parameter", "unsupported_feature":
		message = "当前模型不支持本次请求参数"
	default:
		if fallback == "chat_upstream_frame_invalid" {
			message = "上游返回了无法解析的数据帧"
		} else {
			message = safeHTTPStatusFallbackMessage(status)
		}
		return chatruntime.NewErrorWithMessage(fallback, status, message, nil)
	}
	return chatruntime.NewErrorWithMessage("chat_gateway_"+code, status, message, nil)
}

func safeHTTPStatusFallbackMessage(status int) string {
	switch status {
	case http.StatusPaymentRequired:
		return "上游账号额度、账单或套餐权限不足（402），请检查对应账号状态或切换其他账号/模型"
	case http.StatusUnauthorized:
		return "上游鉴权失败（401），请重新登录或刷新对应账号凭据"
	case http.StatusForbidden:
		return "上游拒绝了当前账号或模型的访问权限（403），请检查账号权限或切换模型"
	case http.StatusTooManyRequests:
		return "上游触发限流（429），请稍后重试或切换其他账号/模型"
	case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return fmt.Sprintf("上游服务或网络出口暂时不可用（%d），请稍后重试", status)
	default:
		return fmt.Sprintf("AIH 网关请求失败（%d）", status)
	}
}

type gatewayStreamItem struct {
	id      string
	content strings.Builder
}
