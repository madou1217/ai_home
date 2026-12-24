package pluginhost

import (
	"context"
	"encoding/json"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/madou1217/ai_home/internal/pluginerr"
)

// AppInstancesCapability 是插件运行态实例的通用能力槽。
const AppInstancesCapability = "app.instances"

const (
	appInstancesListTimeout    = 10 * time.Second
	appInstancesOperateTimeout = 2 * time.Minute
	appInstancesLogsTimeout    = 5 * time.Second
	maxAppInstances            = 64
	maxAppInstanceActions      = 32
	maxAppInstanceText         = 512
	maxIdentityFields          = 8
)

var appInstanceActionPattern = regexp.MustCompile(`^[a-z][a-z0-9._-]{0,31}$`)
var appInstanceStatePattern = regexp.MustCompile(`^[a-z][a-z0-9._-]{0,31}$`)
var runtimeSecretPattern = regexp.MustCompile(`(?i)(eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]*)|((?:access|refresh|id)_token\s*["'=:]\s*[^\s"',}]+)|(authorization\s*[:=]\s*(?:bearer\s+)?[^\s"',}]+)`)

// RuntimeInstanceAction 是插件声明的运行态动作，宿主只按声明渲染。
//
// 全局动作（例如“添加账号”）不属于某个实例，PluginID/ContributionID 让
// 管理面在没有实例时也能把动作路由回声明它的插件。
type RuntimeInstanceAction struct {
	ID             string `json:"id"`
	Label          string `json:"label"`
	Kind           string `json:"kind,omitempty"`
	Confirm        bool   `json:"confirm,omitempty"`
	PluginID       string `json:"pluginId,omitempty"`
	ContributionID string `json:"contributionId,omitempty"`
}

// RuntimeInstance 是跨插件的通用运行态账号/实例。
type RuntimeInstance struct {
	PluginID       string                  `json:"pluginId"`
	ContributionID string                  `json:"contributionId"`
	InstanceID     string                  `json:"instanceId"`
	Label          string                  `json:"label"`
	State          string                  `json:"state"`
	Online         bool                    `json:"online"`
	Identity       map[string]string       `json:"identity,omitempty"`
	Actions        []RuntimeInstanceAction `json:"actions"`
	UpdatedAt      string                  `json:"updatedAt,omitempty"`
}

// RuntimeInstanceList 是 GET /plugin-instances 的结果。
//
// Actions 是不依赖具体实例的全局动作；实例动作仍在每个 Instance.Actions 里。
type RuntimeInstanceList struct {
	Instances []RuntimeInstance       `json:"instances"`
	Actions   []RuntimeInstanceAction `json:"actions,omitempty"`
	Warnings  []string                `json:"warnings,omitempty"`
}

// RuntimeOperationResult 是一次运行态动作的结果。
type RuntimeOperationResult struct {
	OK              bool             `json:"ok"`
	Changed         bool             `json:"changed"`
	Message         string           `json:"message,omitempty"`
	VerificationURI string           `json:"verificationUri,omitempty"`
	UserCode        string           `json:"userCode,omitempty"`
	Instance        *RuntimeInstance `json:"instance,omitempty"`
	Output          []string         `json:"output,omitempty"`
	Warnings        []string         `json:"warnings,omitempty"`
}

// RuntimeLogs 是插件返回的脱敏日志尾。
type RuntimeLogs struct {
	InstanceID string   `json:"instanceId"`
	LogPath    string   `json:"logPath,omitempty"`
	Lines      []string `json:"lines"`
}

type rawRuntimeAction struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	Kind    string `json:"kind"`
	Confirm bool   `json:"confirm"`
}

type rawRuntimeInstance struct {
	InstanceID string             `json:"instanceId"`
	Label      string             `json:"label"`
	State      string             `json:"state"`
	Online     bool               `json:"online"`
	Identity   map[string]string  `json:"identity"`
	Actions    []rawRuntimeAction `json:"actions"`
	UpdatedAt  string             `json:"updatedAt"`
}

type rawRuntimeInstanceList struct {
	Warnings  []string             `json:"warnings"`
	Instances []rawRuntimeInstance `json:"instances"`
	Actions   []rawRuntimeAction   `json:"actions"`
}

// ListRuntimeInstances 汇总所有 app.instances 插件返回的实例。
func (s *Service) ListRuntimeInstances(ctx context.Context) (RuntimeInstanceList, error) {
	return s.ListRuntimeInstancesFor(ctx, "")
}

// RuntimeInventoryKey validates a filter against the published generation.
// Only real plugin IDs may allocate per-filter discovery state.
func (s *Service) RuntimeInventoryKey(filter string) (int64, bool) {
	if s == nil || s.runtime == nil {
		return 0, false
	}
	lease := s.runtime.Acquire()
	if lease == nil {
		return 0, false
	}
	defer lease.Release()
	if filter == "" {
		return lease.Generation, true
	}
	for _, item := range lease.Snapshot.Projection.ByCapability(AppInstancesCapability) {
		if item.InstanceID == filter {
			return lease.Generation, true
		}
	}
	return lease.Generation, false
}

// ListRuntimeInstancesFor filters before RPC. Independent plugins can probe in
// parallel; retain projection order for warnings and global actions.
func (s *Service) ListRuntimeInstancesFor(ctx context.Context, filter string) (RuntimeInstanceList, error) {
	if s == nil || s.runtime == nil {
		return RuntimeInstanceList{}, pluginerr.New(CodeRuntimeUnavailable, "插件运行环境不可用")
	}
	lease, empty := s.runtime.acquireCurrent()
	if empty {
		return RuntimeInstanceList{Instances: []RuntimeInstance{}, Actions: []RuntimeInstanceAction{}, Warnings: []string{}}, nil
	}
	if lease == nil {
		return RuntimeInstanceList{}, pluginerr.New("plugin_runtime_inactive", "当前没有已发布的插件代次")
	}
	defer lease.Release()
	chain := lease.Snapshot.Projection.ByCapability(AppInstancesCapability)
	parts := make([]RuntimeInstanceList, len(chain))
	var wg sync.WaitGroup
	slots := make(chan struct{}, 4)
	for i, item := range chain {
		if filter != "" && item.InstanceID != filter {
			continue
		}
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
			wg.Wait()
			return RuntimeInstanceList{}, ctx.Err()
		}
		wg.Go(func() {
			defer func() { <-slots }()
			parts[i] = s.readRuntimeContribution(ctx, lease.Generation, item.ID, item.InstanceID)
		})
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return RuntimeInstanceList{}, err
	}
	result := RuntimeInstanceList{}
	for _, part := range parts {
		result.Instances = append(result.Instances, part.Instances...)
		result.Actions = append(result.Actions, part.Actions...)
		result.Warnings = append(result.Warnings, part.Warnings...)
	}
	for index := range result.Instances {
		for actionIndex := range result.Instances[index].Actions {
			if result.Instances[index].Actions[actionIndex].PluginID == "" {
				result.Instances[index].Actions[actionIndex].PluginID = result.Instances[index].PluginID
			}
			if result.Instances[index].Actions[actionIndex].ContributionID == "" {
				result.Instances[index].Actions[actionIndex].ContributionID = result.Instances[index].ContributionID
			}
		}
	}
	sort.SliceStable(result.Instances, func(left, right int) bool {
		if result.Instances[left].PluginID != result.Instances[right].PluginID {
			return result.Instances[left].PluginID < result.Instances[right].PluginID
		}
		return result.Instances[left].InstanceID < result.Instances[right].InstanceID
	})
	return result, nil
}

func (s *Service) readRuntimeContribution(ctx context.Context, generation int64, id, plugin string) (result RuntimeInstanceList) {
	defer func() {
		if recover() != nil {
			result = RuntimeInstanceList{Warnings: []string{"插件 " + id + " 运行态读取异常"}}
		}
	}()
	// A list is a point-in-time inventory, not an interval CPU measurement.
	// Match the tree viewer's sampleMs=0 hint; detailed sampling stays opt-in.
	raw, err := s.runtime.Invoke(ctx, generation, id, map[string]any{"schemaVersion": 1, "kind": "list", "sampleMs": 0}, appInstancesListTimeout)
	if err != nil {
		return RuntimeInstanceList{Warnings: []string{"插件 " + id + " 运行态读取失败"}}
	}
	instances, actions, warnings, err := parseRuntimeInstances(raw)
	if err != nil {
		return RuntimeInstanceList{Warnings: []string{"插件 " + id + " 返回的运行态不合法"}}
	}
	for i := range instances {
		instances[i].PluginID, instances[i].ContributionID = plugin, id
	}
	for i := range actions {
		actions[i].PluginID, actions[i].ContributionID = plugin, id
	}
	return RuntimeInstanceList{Instances: instances, Actions: actions, Warnings: warnings}
}

func parseRuntimeInstances(raw json.RawMessage) ([]RuntimeInstance, []RuntimeInstanceAction, []string, error) {
	var payload rawRuntimeInstanceList
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, nil, nil, err
	}
	if len(payload.Instances) > maxAppInstances {
		payload.Instances = payload.Instances[:maxAppInstances]
	}
	instances := make([]RuntimeInstance, 0, len(payload.Instances))
	for _, item := range payload.Instances {
		id := sanitizeRuntimeText(item.InstanceID)
		if id == "" || len(id) > 128 {
			continue
		}
		state := strings.ToLower(strings.TrimSpace(item.State))
		if !appInstanceStatePattern.MatchString(state) {
			state = "unknown"
		}
		actions := make([]RuntimeInstanceAction, 0, len(item.Actions))
		for _, action := range item.Actions {
			parsed, ok := parseRuntimeAction(action)
			if !ok || len(actions) >= maxAppInstanceActions {
				continue
			}
			actions = append(actions, parsed)
		}
		instances = append(instances, RuntimeInstance{
			InstanceID: id,
			Label:      sanitizeRuntimeText(item.Label),
			State:      state,
			Online:     item.Online,
			Identity:   runtimeIdentity(item.Identity),
			Actions:    actions,
			UpdatedAt:  sanitizeRuntimeText(item.UpdatedAt),
		})
	}
	actions := make([]RuntimeInstanceAction, 0, len(payload.Actions))
	for _, action := range payload.Actions {
		parsed, ok := parseRuntimeAction(action)
		if !ok || len(actions) >= maxAppInstanceActions {
			continue
		}
		actions = append(actions, parsed)
	}
	return instances, actions, sanitizeRuntimeList(payload.Warnings), nil
}

// Routing fields must not compete with up to eight display values in random
// map order. Only these three exact keys have a reserved slot; the rest keep
// the existing limit. A sanitized alias cannot replace an explicit view.
func runtimeIdentity(raw map[string]string) map[string]string {
	identity := make(map[string]string)
	for _, key := range []string{"kind", "view", "contributionId"} {
		if value, ok := raw[key]; ok {
			identity[key] = sanitizeRuntimeText(value)
		}
	}
	limit := len(identity) + maxIdentityFields
	keys := make([]string, 0, len(raw))
	for key := range raw {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if len(identity) >= limit {
			break
		}
		clean := sanitizeRuntimeText(key)
		if clean == "" || clean == "kind" || clean == "view" || clean == "contributionId" {
			continue
		}
		if _, exists := identity[clean]; !exists {
			identity[clean] = sanitizeRuntimeText(raw[key])
		}
	}
	return identity
}

func parseRuntimeAction(action rawRuntimeAction) (RuntimeInstanceAction, bool) {
	actionID := strings.ToLower(strings.TrimSpace(action.ID))
	if !appInstanceActionPattern.MatchString(actionID) {
		return RuntimeInstanceAction{}, false
	}
	label := sanitizeRuntimeText(action.Label)
	if label == "" {
		label = actionID
	}
	kind := strings.ToLower(strings.TrimSpace(action.Kind))
	if kind != "primary" && kind != "danger" {
		kind = "default"
	}
	return RuntimeInstanceAction{ID: actionID, Label: label, Kind: kind, Confirm: action.Confirm}, true
}

// OperateRuntimeInstance 调用指定贡献项的运行态动作。
func (s *Service) OperateRuntimeInstance(
	ctx context.Context,
	contributionID, instanceID, action string,
	confirmed bool,
	values map[string]any,
) (RuntimeOperationResult, error) {
	contributionID = strings.TrimSpace(contributionID)
	instanceID = strings.TrimSpace(instanceID)
	action = strings.ToLower(strings.TrimSpace(action))
	// 全局动作（例如“添加账号”）没有 instanceId；插件负责判断动作是否需要实例。
	if contributionID == "" || !appInstanceActionPattern.MatchString(action) {
		return RuntimeOperationResult{}, pluginerr.New("app_instance_action_invalid", "contributionId 与 action 必填")
	}
	payload := map[string]any{
		"schemaVersion": 1,
		"kind":          "operate",
		"action":        action,
		"confirmed":     confirmed,
	}
	if instanceID != "" {
		payload["instanceId"] = instanceID
	}
	for key, value := range values {
		if key == "schemaVersion" || key == "kind" || key == "instanceId" || key == "action" || key == "confirmed" {
			continue
		}
		payload[key] = value
	}
	raw, err := s.invokeCapability(ctx, contributionID, AppInstancesCapability, payload, appInstancesOperateTimeout)
	if err != nil {
		return RuntimeOperationResult{}, err
	}
	var decoded struct {
		OK              bool                `json:"ok"`
		Changed         bool                `json:"changed"`
		Message         string              `json:"message"`
		VerificationURI string              `json:"verificationUri"`
		UserCode        string              `json:"userCode"`
		Output          []string            `json:"output"`
		Warnings        []string            `json:"warnings"`
		Instance        *rawRuntimeInstance `json:"instance"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return RuntimeOperationResult{}, pluginerr.New("app_instance_result_invalid", "插件返回的运行态动作结果不合法")
	}
	result := RuntimeOperationResult{
		OK: decoded.OK, Changed: decoded.Changed,
		Message:         sanitizeRuntimeText(decoded.Message),
		VerificationURI: sanitizeRuntimeText(decoded.VerificationURI),
		UserCode:        sanitizeRuntimeText(decoded.UserCode),
		Warnings:        sanitizeRuntimeList(decoded.Warnings),
	}
	if len(decoded.Output) > 0 {
		result.Output = sanitizeRuntimeList(decoded.Output)
	}
	if decoded.Instance != nil {
		instances, _, _, parseErr := parseRuntimeInstances(json.RawMessage(`{"instances":[` + mustJSON(decoded.Instance) + `]}`))
		if parseErr == nil && len(instances) == 1 {
			instances[0].ContributionID = contributionID
			result.Instance = &instances[0]
		}
	}
	return result, nil
}

// RuntimeInstanceLogs 读取插件运行态日志。
func (s *Service) RuntimeInstanceLogs(ctx context.Context, contributionID, instanceID string, lines int) (RuntimeLogs, error) {
	if lines <= 0 {
		lines = 100
	}
	if lines > 500 {
		lines = 500
	}
	raw, err := s.invokeCapability(ctx, contributionID, AppInstancesCapability, map[string]any{
		"schemaVersion": 1,
		"kind":          "logs",
		"instanceId":    instanceID,
		"lines":         lines,
	}, appInstancesLogsTimeout)
	if err != nil {
		return RuntimeLogs{}, err
	}
	var decoded RuntimeLogs
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return RuntimeLogs{}, pluginerr.New("app_instance_logs_invalid", "插件返回的日志不合法")
	}
	decoded.Lines = sanitizeRuntimeList(decoded.Lines)
	if len(decoded.Lines) > lines {
		decoded.Lines = decoded.Lines[len(decoded.Lines)-lines:]
	}
	decoded.LogPath = sanitizeRuntimeText(decoded.LogPath)
	return decoded, nil
}

func (s *Service) invokeCapability(ctx context.Context, contributionID, capability string, value any, timeout time.Duration) (json.RawMessage, error) {
	if s == nil || s.runtime == nil {
		return nil, pluginerr.New(CodeRuntimeUnavailable, "插件运行环境不可用")
	}
	lease := s.runtime.Acquire()
	if lease == nil {
		return nil, pluginerr.New("plugin_runtime_inactive", "当前没有已发布的插件代次")
	}
	defer lease.Release()
	found := false
	for _, item := range lease.Snapshot.Projection.ByCapability(capability) {
		if item.ID == contributionID {
			found = true
			break
		}
	}
	if !found {
		return nil, pluginerr.New("app_instance_contribution_unknown", "贡献项不存在或未声明 app.instances")
	}
	return s.runtime.Invoke(ctx, lease.Generation, contributionID, value, timeout)
}

func sanitizeRuntimeText(value string) string {
	text := strings.TrimSpace(value)
	if len(text) > maxAppInstanceText {
		text = text[:maxAppInstanceText]
	}
	return runtimeSecretPattern.ReplaceAllString(text, "<redacted>")
}

func sanitizeRuntimeList(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	if len(values) > 200 {
		values = values[:200]
	}
	result := make([]string, 0, len(values))
	for _, value := range values {
		result = append(result, sanitizeRuntimeText(value))
	}
	return result
}

func mustJSON(value any) string {
	encoded, _ := json.Marshal(value)
	return string(encoded)
}
