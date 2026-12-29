package codexresponsesws

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/madou1217/ai_home/application/accountcredentials"
	"github.com/madou1217/ai_home/application/gatewaytraffic"
	"github.com/madou1217/ai_home/application/inferencegateway"
	runtimecore "github.com/madou1217/ai_home/core/accountruntime"
	"github.com/madou1217/ai_home/core/requestid"
	"github.com/madou1217/ai_home/internal/adapters/attemptfailure"
	codexfailure "github.com/madou1217/ai_home/internal/adapters/codex/upstreamfailure"
	sharedfailure "github.com/madou1217/ai_home/internal/adapters/upstreamfailure"
	"github.com/madou1217/ai_home/internal/adapters/upstreamfailure/configured"
)

var (
	// ErrInvalidObserverState 表示上游终态与当前串行请求状态不一致。
	ErrInvalidObserverState  = errors.New("Codex Responses WebSocket 观察状态无效")
	ErrRelayEffortNotAllowed = errors.New("Relay effort not allowed")
)

// turnObserver 只观察请求是否在途、是否预热和上游终态，不保存帧正文。
type turnObserver struct {
	toolObserver     inferencegateway.GatewayToolObserver
	mu               sync.Mutex
	ctx              context.Context
	turnContext      context.Context
	model            string
	route            runtimecore.ModelRoute
	observation      accountcredentials.CredentialObservation
	attempts         *inferencegateway.ObservedAttemptRecorder
	modelRefreshes   inferencegateway.ModelRefreshScheduler
	clock            func() time.Time
	rules            configured.Rules
	responseAccounts *responseAccounts
	active           bool
	// A terminal frame is not reusable until its lease and client write finish.
	delivering bool
	generate   bool
	// ended 标记刚刚观察到的一帧结束了本轮（response.completed 时连接仍可复用，
	// 需要据此在下一轮之前归还并发名额）。由 TakeTurnEnded 消费一次。
	ended bool
	// committed 表示本轮已有非预备帧交给客户端；之后的失败绝不能换号重放。
	committed bool
	// retryableFailover 表示本轮终态是已记入运行态的可重试失败，可让客户端换号重连。
	retryableFailover bool
}

// newTurnObserver 创建连接级串行状态机。
func newTurnObserver(
	ctx context.Context,
	model string,
	route runtimecore.ModelRoute,
	observation accountcredentials.CredentialObservation,
	attempts *inferencegateway.ObservedAttemptRecorder,
	modelRefreshes inferencegateway.ModelRefreshScheduler,
	clock func() time.Time,
	rules configured.Rules,
	responseAccounts *responseAccounts,
) *turnObserver {
	return &turnObserver{
		ctx:              ctx,
		model:            model,
		route:            route,
		observation:      observation,
		attempts:         attempts,
		modelRefreshes:   modelRefreshes,
		clock:            clock,
		rules:            rules,
		responseAccounts: responseAccounts,
	}
}

// Begin 校验后续每轮仍使用同一模型，并拒绝同连接并行请求。
func (observer *turnObserver) Begin(payload []byte) error {
	return observer.begin(payload, nil)
}

func (observer *turnObserver) begin(payload []byte, opening context.Context) error {
	return observer.beginWithGate(payload, opening, nil)
}

func (observer *turnObserver) beginWithGate(payload []byte, opening context.Context, allowed func() bool) error {
	if observer == nil {
		return ErrInvalidObserverState
	}
	request, err := parseClientFrame(payload, observer.model)
	if err != nil {
		return ErrInvalidClientFrame
	}
	observer.mu.Lock()
	defer observer.mu.Unlock()
	if observer.active || observer.delivering {
		return ErrConcurrentTurn
	}
	if request.Model != observer.model {
		return ErrModelChanged
	}
	if allowed != nil && !allowed() {
		return ErrRelayEffortNotAllowed
	}
	observer.active = true
	observer.generate = request.Generate == nil || *request.Generate
	if observer.generate {
		if opening == nil {
			opening = request.startGeneration(observer.ctx)
		}
		observer.turnContext = opening
		gatewaytraffic.From(observer.turnContext).Routed("codex", observer.route.AccountRef().String(), observer.route.ModelID().String())
	}
	observer.committed = false
	observer.retryableFailover = false
	return nil
}

func (observer *turnObserver) markDelivered() {
	observer.mu.Lock()
	defer observer.mu.Unlock()
	observer.delivering = false
}

// MarkReplayUnavailable 标记当前轮次不可重放（控制帧等）。
// 效果与已交出输出一致：后续失败不能再换号重放，避免重复执行工具。
func (observer *turnObserver) MarkReplayUnavailable() {
	if observer == nil {
		return
	}
	observer.mu.Lock()
	defer observer.mu.Unlock()
	observer.committed = true
}

// MarkCommitted 记录本轮已有非预备帧交给客户端。
func (observer *turnObserver) MarkCommitted() {
	observer.mu.Lock()
	defer observer.mu.Unlock()
	observer.committed = true
}

// Committed 报告本轮是否已有非预备帧交给客户端。
func (observer *turnObserver) Committed() bool {
	observer.mu.Lock()
	defer observer.mu.Unlock()
	return observer.committed
}

// TakeRetryableFailover 读取并清除「本轮因可重试失败结束」标记。
func (observer *turnObserver) TakeRetryableFailover() bool {
	observer.mu.Lock()
	defer observer.mu.Unlock()
	failover := observer.retryableFailover
	observer.retryableFailover = false
	return failover
}

// ObserveUpstream 在终态转发给客户端前提交低敏运行态，并返回是否应结束
// 当前 WebSocket 连接。Codex 官方实现把 response.failed、response.incomplete
// 和 error 都视为当前响应流的终态；只有 response.completed 可以复用连接。
func (observer *turnObserver) ObserveUpstream(payload []byte) (bool, error) {
	terminal, err := observer.observeUpstream(payload, nil)
	if err == nil && !terminal {
		observer.markDelivered()
	}
	return terminal, err
}

// A completed response may be billable even if its final client write fails.
// Transfer that specific turn to the outbound pump, not to a mutable slot that
// the next client generation could already have replaced.
func (observer *turnObserver) observeUpstream(payload []byte, completed *context.Context) (bool, error) {
	if observer == nil || observer.attempts == nil ||
		!observer.observation.IsValid() ||
		observer.modelRefreshes == nil || observer.clock == nil {
		return false, ErrInvalidObserverState
	}
	var event struct {
		Type     string `json:"type"`
		Response struct {
			ID string `json:"id"`
		} `json:"response"`
	}
	if json.Unmarshal(payload, &event) != nil || event.Type == "" {
		// 未知未来事件仍原样透传；只有明确终态才影响状态机。
		return false, nil
	}
	switch event.Type {
	case "response.completed":
		// 先记住响应归属：后续换号/重连时用它把续接钉回原账号。
		if observer.responseAccounts != nil && event.Response.ID != "" {
			observer.responseAccounts.Bind(event.Response.ID, observer.route.AccountRef(), observer.route.ModelID().String(), observer.clock())
		}
		generate, turn, err := observer.finishTurn()
		if err != nil {
			return false, err
		}
		if !generate {
			return false, nil
		}
		if completed != nil {
			*completed = turn
		}
		success, successErr := inferencegateway.NewAttemptSuccess(observer.clock())
		if successErr != nil {
			return false, ErrInvalidObserverState
		}
		if usage, ok := decodeCompletedUsage(payload); ok {
			success = success.WithUsage(usage)
		}
		_, successErr = observer.attempts.RecordSuccess(
			context.WithoutCancel(turn),
			observer.route,
			observer.observation,
			success,
		)
		return false, successErr
	case "response.failed", "error":
		generate, turn, err := observer.finishTurn()
		if err != nil {
			// 连接级 error 可以出现在两轮之间，例如 60 分钟连接寿命结束；
			// 它没有可归属的账号请求，但仍必须结束这条上游连接。
			if event.Type != "error" {
				return true, err
			}
			return true, nil
		}
		if !generate {
			return true, nil
		}
		defer gatewaytraffic.From(turn).Finish(0, "websocket", "upstream_error")
		if usage, ok := decodeCompletedUsage(payload); ok {
			observer.attempts.RecordUsage(turn, observer.route, observer.observation, usage)
		}
		classification, observed, err := configured.ClassifySSEWithRules(
			observer.rules,
			string(observer.route.AccountRef()),
			http.StatusOK,
			payload,
			func() (sharedfailure.Classification, bool, error) {
				return codexfailure.ObserveWebSocket(
					sharedfailure.SSEInput{
						EventType:  event.Type,
						Data:       bytes.NewReader(payload),
						ObservedAt: observer.clock(),
					},
				)
			},
		)
		if err != nil || !observed {
			return true, ErrInvalidObserverState
		}
		failure, err := attemptfailure.New(classification)
		if err != nil {
			return true, ErrInvalidObserverState
		}
		gatewaytraffic.From(turn).Failed(failure.ResponseFailure().Code())
		recorded, err := recordCodexFailure(
			context.WithoutCancel(turn),
			observer.attempts,
			observer.modelRefreshes,
			observer.route,
			observer.observation,
			failure,
		)
		if err != nil {
			return true, err
		}
		committed := observer.Committed()
		failover := recorded && isRetryableFailoverKind(failure.RuntimeKind()) && !committed
		action := "forward"
		if failover {
			observer.mu.Lock()
			observer.retryableFailover = true
			observer.mu.Unlock()
			action = "failover"
		}
		// 上游终态在 WS 入口只有两种去向：未提交时换号（1011），已提交或
		// 不可重试时原样转发。把分类与去向写进日志，否则 unclassified 的
		// 容量错误在服务端完全不可见。
		log.Printf(
			"codex responses ws upstream failure model=%s account=%s kind=%s code=%s committed=%t action=%s request_id=%s",
			observer.model,
			observer.route.AccountRef(),
			failure.RuntimeKind(),
			failure.ResponseFailure().Code(),
			committed,
			action,
			requestid.FromContext(observer.ctx),
		)
		return true, nil
	case "response.incomplete":
		generate, turn, err := observer.finishTurn()
		if generate {
			if usage, ok := decodeCompletedUsage(payload); ok {
				observer.attempts.RecordUsage(turn, observer.route, observer.observation, usage)
			}
		}
		gatewaytraffic.From(turn).Finish(0, "websocket", "response_incomplete")
		return true, err
	default:
		return false, nil
	}
}

// RecordMalformedUpstream 提交明确的二进制业务帧协议错误，不进入 cooldown。
func (observer *turnObserver) RecordMalformedUpstream() error {
	if observer == nil {
		return ErrInvalidObserverState
	}
	generate, turn, err := observer.finishTurn()
	if err != nil || !generate {
		return err
	}
	defer gatewaytraffic.From(turn).Finish(0, "websocket", "invalid_upstream_response")
	failure, err := attemptfailure.NewClassified(
		runtimecore.FailureMalformedResponse,
	)
	if err != nil {
		return ErrInvalidObserverState
	}
	_, err = recordCodexFailure(
		context.WithoutCancel(turn),
		observer.attempts,
		observer.modelRefreshes,
		observer.route,
		observer.observation,
		failure,
	)
	return err
}

// recordCodexFailure 统一保护 WS 握手、转发与终态观察产生的运行态写入。
func recordCodexFailure(
	ctx context.Context,
	attempts *inferencegateway.ObservedAttemptRecorder,
	modelRefreshes inferencegateway.ModelRefreshScheduler,
	route runtimecore.ModelRoute,
	observation accountcredentials.CredentialObservation,
	failure inferencegateway.AttemptFailure,
) (bool, error) {
	recorded, _, err := recordCodexFailureWithReceipt(
		ctx,
		attempts,
		modelRefreshes,
		route,
		observation,
		failure,
	)
	return recorded, err
}

// recordCodexFailureWithReceipt 记录运行态失败，并在写入被接受时原子返回本次冷却代次凭证。
func recordCodexFailureWithReceipt(
	ctx context.Context,
	attempts *inferencegateway.ObservedAttemptRecorder,
	modelRefreshes inferencegateway.ModelRefreshScheduler,
	route runtimecore.ModelRoute,
	observation accountcredentials.CredentialObservation,
	failure inferencegateway.AttemptFailure,
) (bool, runtimecore.CooldownReceipt, error) {
	if attempts == nil || modelRefreshes == nil {
		return false, runtimecore.CooldownReceipt{}, ErrInvalidObserverState
	}
	recorded, receipt, err := attempts.RecordFailureWithReceipt(ctx, route, observation, failure)
	if err != nil || !recorded {
		return recorded, runtimecore.CooldownReceipt{}, err
	}
	if failure.RuntimeKind() == runtimecore.FailureModelUnsupported {
		_ = modelRefreshes.ScheduleModelRefresh(
			ctx,
			route.AccountRef(),
			"codex",
		)
	}
	return true, receipt, nil
}

// ActiveGenerating 判断连接断开时是否存在应归属到账号的真实生成请求。
func (observer *turnObserver) ActiveGenerating() bool {
	if observer == nil {
		return false
	}
	observer.mu.Lock()
	defer observer.mu.Unlock()
	return observer.active && observer.generate
}

// Route 返回当前连接固定使用的账号模型运行态键。
func (observer *turnObserver) Route() runtimecore.ModelRoute {
	if observer == nil {
		return runtimecore.ModelRoute{}
	}
	return observer.route
}

// CredentialObservation 返回当前连接建连时读取的低敏凭据观察。
func (observer *turnObserver) CredentialObservation() accountcredentials.CredentialObservation {
	if observer == nil {
		return accountcredentials.CredentialObservation{}
	}
	return observer.observation
}

// cancelUnwritten clears an active turn before any client output or upstream
// frame delivery occurs so the turn can be replayed on a fresh upstream
// connection without emitting a false interruption event.
func (observer *turnObserver) cancelUnwritten() {
	if observer == nil {
		return
	}
	observer.mu.Lock()
	defer observer.mu.Unlock()
	observer.active = false
	observer.generate = false
	observer.delivering = false
	observer.turnContext = nil
}

// finishTurn 原子清除当前轮，并返回它是否是真实生成请求。
func (observer *turnObserver) finishTurn() (bool, context.Context, error) {
	observer.mu.Lock()
	defer observer.mu.Unlock()
	if !observer.active {
		return false, nil, ErrInvalidObserverState
	}
	generate := observer.generate
	observer.active = false
	observer.generate = false
	observer.ended = true
	observer.delivering = true
	turn := observer.turnContext
	observer.turnContext = nil
	return generate, turn, nil
}

func (observer *turnObserver) rejectAdmission(err error) {
	_, turn, _ := observer.finishTurn()
	gatewaytraffic.From(turn).Finish(0, "websocket", admissionErrorCode(err))
}

// On disconnect only an in-flight generation is a failed request. Never
// count an idle connection, a warm-up or an HTTP upgrade as a generation.
func (observer *turnObserver) interrupt() {
	_, turn, _ := observer.finishTurn()
	gatewaytraffic.From(turn).Finish(0, "websocket", "websocket_interrupted")
}

// TakeTurnEnded 读取并清除「刚刚结束了一轮」标记；每轮只会为 true 一次。
func (observer *turnObserver) TakeTurnEnded() bool {
	if observer == nil {
		return false
	}
	observer.mu.Lock()
	defer observer.mu.Unlock()
	ended := observer.ended
	observer.ended = false
	return ended
}
