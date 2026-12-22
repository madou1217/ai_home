package pluginhost

// account.activity 批量协议：插件在一次调用里处理同 Provider 的多个账号。
//
// 只有 describe 声明 `batch.maxAccounts` 的动作会走这里。宿主仍然固定 Provider、
// 动作参数与账号集合：插件的每次反向请求必须点名批次内账号，结果也必须恰好覆盖
// 请求账号；缺项或越界一律按插件结果无效处理，由活动服务把整块账号记为失败。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/madou1217/ai_home/internal/adapters/accountactivity"
)

// RunAccountActivityBatch 调用插件的批量 execute，并按请求顺序返回逐账号结果。
func (s *Service) RunAccountActivityBatch(
	ctx context.Context,
	req accountactivity.BatchExecutionRequest,
	broker accountactivity.AccountRequester,
) ([]map[string]any, error) {
	if s == nil || s.runtime == nil {
		return nil, accountactivity.ErrExecutorUnavailable
	}
	refs, allowed, err := normalizeBatchAccountRefs(req.AccountRefs)
	if err != nil {
		return nil, err
	}
	lease := s.runtime.Acquire()
	if lease == nil {
		return nil, accountactivity.ErrExecutorUnavailable
	}
	defer lease.Release()
	binding, ok := lease.Snapshot.AccountActivityBindings[activityKey(req.Provider, req.ActionID)]
	if !ok {
		return nil, accountactivity.ErrExecutorUnavailable
	}
	if binding.Action.BatchAccounts < 2 || len(refs) > binding.Action.BatchAccounts {
		return nil, errors.New("activity_batch_unsupported")
	}
	params, code := accountactivity.NormalizeParams(binding.Action, req.Params)
	if code != "" {
		return nil, errors.New(code)
	}
	delete(params, "accountRefs")
	call := &activityCallContext{
		maxCalls:    maxActivityCallsPerAccount * len(refs),
		broker:      broker,
		requests:    binding.Requests,
		base:        accountactivity.ExecutionRequest{Provider: req.Provider, ActionID: req.ActionID, Params: params},
		readOnly:    binding.Action.ReadOnly,
		allowedRefs: allowed,
	}
	runCtx, cancel := context.WithTimeout(ctx, binding.Timeout)
	defer cancel()
	raw, err := s.runtime.InvokeEmbeddedReverse(runCtx, lease.Generation, binding.Action.ContributionID, map[string]any{
		"schemaVersion": 1,
		"kind":          "batch",
		"provider":      req.Provider,
		"actionId":      req.ActionID,
		"accountRefs":   refs,
		"params":        params,
	}, binding.Timeout, call.handle)
	if runCtx.Err() == context.DeadlineExceeded || errorCode(err) == "plugin_rpc_timeout" {
		return nil, errors.New("activity_plugin_timeout")
	}
	if err != nil {
		return nil, errors.New("activity_plugin_execution_failed")
	}
	var envelope struct {
		SchemaVersion float64          `json:"schemaVersion"`
		Status        string           `json:"status"`
		Results       []map[string]any `json:"results"`
	}
	if len(raw) > maxActivityBatchBytes || json.Unmarshal(raw, &envelope) != nil ||
		envelope.SchemaVersion != 1 || envelope.Status != "batch" || len(envelope.Results) > len(refs) {
		return nil, errors.New("activity_plugin_result_invalid")
	}
	byRef := make(map[string]map[string]any, len(envelope.Results))
	for _, item := range envelope.Results {
		ref := strings.TrimSpace(textField(item["accountRef"]))
		status := strings.TrimSpace(textField(item["status"]))
		if _, ok := allowed[ref]; !ok || byRef[ref] != nil || !validActivityStatus(status) {
			return nil, errors.New("activity_plugin_result_invalid")
		}
		if binding.Action.ReadOnly && status == "claimed" {
			return nil, errors.New("activity_plugin_result_invalid")
		}
		out := map[string]any{"status": status, "provider": req.Provider, "accountRef": ref, "actionId": req.ActionID}
		for key, value := range activityResultView(item) {
			out[key] = value
		}
		if status == "error" && (out["error"] == nil || out["error"] == "") {
			out["error"] = "activity_plugin_failed"
		}
		byRef[ref] = out
	}
	results := make([]map[string]any, 0, len(refs))
	for _, ref := range refs {
		result := byRef[ref]
		if result == nil {
			result = map[string]any{
				"status": "error", "error": "activity_batch_result_missing",
				"provider": req.Provider, "accountRef": ref, "actionId": req.ActionID,
			}
		}
		results = append(results, result)
	}
	return results, nil
}

func normalizeBatchAccountRefs(input []string) ([]string, map[string]struct{}, error) {
	if len(input) == 0 {
		return nil, nil, fmt.Errorf("activity_batch_selection_empty")
	}
	if len(input) > 200 {
		return nil, nil, fmt.Errorf("activity_batch_too_large")
	}
	refs := make([]string, 0, len(input))
	allowed := make(map[string]struct{}, len(input))
	for _, raw := range input {
		ref := strings.TrimSpace(raw)
		if !activityAccountRefPattern.MatchString(ref) {
			return nil, nil, fmt.Errorf("activity_account_scope_invalid")
		}
		if _, duplicate := allowed[ref]; duplicate {
			return nil, nil, fmt.Errorf("activity_account_scope_invalid")
		}
		allowed[ref] = struct{}{}
		refs = append(refs, ref)
	}
	return refs, allowed, nil
}

func textField(value any) string {
	text, _ := value.(string)
	return text
}
