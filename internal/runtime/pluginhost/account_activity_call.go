package pluginhost

// account.activity 的反向请求绑定与结果归一。
//
// 单账号与批量调用共用同一份约束：插件只能对父调用固定的 Provider/动作发起
// 已声明的操作；批量再额外要求每次请求点名批次内账号，且账号不可越界。
// 结果字段做白名单拷贝，插件无法注入身份或任意顶层字段。

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"

	"github.com/madou1217/ai_home/internal/adapters/accountactivity"
)

const (
	// maxActivityCallsPerAccount 是单账号允许的反向请求数。
	maxActivityCallsPerAccount = 16
	// maxActivityBatchBytes 是批量结果的序列化上限（账号数 × 单账号结果各留余量）。
	maxActivityBatchBytes = 256 * 1024
)

var activityResultFields = []string{
	"message", "error", "auth", "credits", "streakDays", "isStreakDay", "activity", "claimable", "metadata",
}

// activityCallContext 把一次插件调用的反向请求固定到父调用。
type activityCallContext struct {
	mu       sync.Mutex
	calls    int
	maxCalls int
	broker   accountactivity.AccountRequester
	requests map[string]accountactivity.AccountOperation
	base     accountactivity.ExecutionRequest
	dryRun   bool
	readOnly bool
	// fixedRef 非空时是单账号调用；allowedRefs 非空时是批量调用。
	fixedRef    string
	allowedRefs map[string]struct{}
}

func (call *activityCallContext) handle(callCtx context.Context, method string, value json.RawMessage) (any, error) {
	call.mu.Lock()
	defer call.mu.Unlock()
	call.calls++
	if method != "account.activity.request" || call.broker == nil || call.calls > call.maxCalls {
		return nil, errors.New("account_request_denied")
	}
	var request struct {
		AccountRef string          `json:"accountRef"`
		Operation  string          `json:"operation"`
		Body       json.RawMessage `json:"body"`
	}
	dec := json.NewDecoder(strings.NewReader(string(value)))
	dec.DisallowUnknownFields()
	var extra any
	if dec.Decode(&request) != nil || dec.Decode(&extra) != io.EOF {
		return nil, errors.New("account_request_invalid")
	}
	accountRef, err := call.resolveAccountRef(strings.TrimSpace(request.AccountRef))
	if err != nil {
		return nil, err
	}
	op, ok := call.requests[request.Operation]
	if !ok || ((call.dryRun || call.readOnly) && !op.ReadOnly) {
		return nil, errors.New("account_request_operation_denied")
	}
	perAccount := call.base
	perAccount.AccountRef = accountRef
	return call.broker.Request(callCtx, perAccount, op, request.Body)
}

func (call *activityCallContext) resolveAccountRef(requested string) (string, error) {
	if call.allowedRefs != nil {
		if requested == "" {
			return "", errors.New("account_request_scope_invalid")
		}
		if _, ok := call.allowedRefs[requested]; !ok {
			return "", errors.New("account_request_scope_invalid")
		}
		return requested, nil
	}
	if requested != "" && requested != call.fixedRef {
		return "", errors.New("account_request_scope_invalid")
	}
	return call.fixedRef, nil
}

// activityResultView 只拷贝契约允许的字段，并对类型/长度做有界校验。
func activityResultView(result map[string]any) map[string]any {
	out := make(map[string]any, len(activityResultFields))
	for _, key := range activityResultFields {
		if value, ok := result[key]; ok {
			out[key] = value
		}
	}
	if message, ok := out["message"].(string); ok {
		out["message"] = boundedTaskText(message, 1024)
	} else {
		delete(out, "message")
	}
	if code, ok := out["error"].(string); ok {
		out["error"] = boundedTaskText(code, 128)
	} else {
		delete(out, "error")
	}
	if _, ok := out["auth"].(bool); !ok {
		delete(out, "auth")
	}
	for _, key := range []string{"credits", "streakDays"} {
		if n, ok := out[key].(float64); !ok || n < 0 {
			delete(out, key)
		}
	}
	if _, ok := out["isStreakDay"].(bool); !ok {
		delete(out, "isStreakDay")
	}
	for _, key := range []string{"activity", "metadata"} {
		if _, ok := out[key].(map[string]any); !ok {
			delete(out, key)
		}
	}
	if _, ok := out["claimable"].([]any); !ok {
		delete(out, "claimable")
	}
	return out
}

func validActivityStatus(status string) bool {
	switch status {
	case "completed", "claimed", "already_claimed", "nothing_claimable", "not_applicable", "dry_run", "skipped", "error":
		return true
	default:
		return false
	}
}
