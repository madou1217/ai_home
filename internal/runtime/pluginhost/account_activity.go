package pluginhost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	appplugins "github.com/madou1217/ai_home/application/pluginruntime"
	"github.com/madou1217/ai_home/internal/adapters/accountactivity"
)

const AccountActivityCapability = "account.activity"

var activityAccountRefPattern = regexp.MustCompile(`^acct_[a-f0-9]{20}$`)

var activityIDPattern = regexp.MustCompile(`^[a-z][a-z0-9_.-]{0,63}$`)

type accountActivityDescriptor struct {
	SchemaVersion      int                                `json:"schemaVersion"`
	Provider           string                             `json:"provider"`
	ActionID           string                             `json:"actionId"`
	Label              string                             `json:"label"`
	Description        string                             `json:"description"`
	Schedulable        bool                               `json:"schedulable"`
	SupportsProbe      bool                               `json:"supportsProbe"`
	ReadOnly           bool                               `json:"readOnly"`
	ScheduleDebounceMS int64                              `json:"scheduleDebounceMs"`
	TimeoutMS          int64                              `json:"timeoutMs"`
	Params             []accountactivity.ParamField       `json:"params"`
	Requests           []accountactivity.AccountOperation `json:"requests"`
}

type accountActivityBinding struct {
	Action               accountactivity.Action
	Provider, InstanceID string
	Timeout              time.Duration
	Requests             map[string]accountactivity.AccountOperation
}

func activityKey(provider, action string) string { return provider + ":" + action }

func collectAccountActivityBindings(ctx context.Context, projection appplugins.Projection, specs []PluginSpec, invoke func(context.Context, int64, string, any, time.Duration) (json.RawMessage, error)) (map[string]accountActivityBinding, error) {
	owners := map[string]PluginSpec{}
	for _, s := range specs {
		owners[s.InstanceID] = s
	}
	out := map[string]accountActivityBinding{}
	builtins := accountactivity.BuiltinCatalog()
	for _, item := range projection.ByCapability(AccountActivityCapability) {
		spec, ok := owners[item.InstanceID]
		if !ok || item.Scope == nil || len(item.Scope.Providers) == 0 || item.FailurePolicy != "deny" {
			return nil, fmt.Errorf("activity requires explicit provider scope and deny policy: %s", item.ID)
		}
		raw, err := invoke(ctx, projection.Generation, item.ID, map[string]any{"schemaVersion": 1, "kind": "describe"}, 3*time.Second)
		var d accountActivityDescriptor
		if err != nil || len(raw) > 48*1024 || json.Unmarshal(raw, &d) != nil || d.SchemaVersion != 1 || !activityIDPattern.MatchString(d.Provider) || !activityIDPattern.MatchString(d.ActionID) || strings.TrimSpace(d.Label) == "" || len(d.Label) > 256 || len(d.Description) > 2048 {
			return nil, fmt.Errorf("invalid activity descriptor: %s", item.ID)
		}
		scoped := false
		for _, p := range item.Scope.Providers {
			if p == d.Provider {
				scoped = true
			}
		}
		if !scoped {
			return nil, fmt.Errorf("activity scope mismatch: %s", item.ID)
		}
		key := activityKey(d.Provider, d.ActionID)
		if _, exists := out[key]; exists {
			return nil, fmt.Errorf("duplicate activity: %s", key)
		}
		if _, exists := builtins.Find(d.Provider, d.ActionID); exists {
			return nil, fmt.Errorf("activity collides with builtin: %s", key)
		}
		if d.TimeoutMS == 0 {
			d.TimeoutMS = 60000
		}
		if d.TimeoutMS < 1000 || d.TimeoutMS > accountactivity.JobExecutionTimeout.Milliseconds() || d.ScheduleDebounceMS < 0 || d.ScheduleDebounceMS > 86400000 || len(d.Params) > 32 || len(d.Requests) > 16 {
			return nil, fmt.Errorf("activity limits invalid: %s", key)
		}
		seen := map[string]bool{}
		for _, f := range d.Params {
			if !activityIDPattern.MatchString(strings.ToLower(f.Key)) || seen[f.Key] || strings.TrimSpace(f.Label) == "" || len(f.Label) > 256 || len(f.Description) > 1024 || f.OptionsFrom != "" {
				return nil, fmt.Errorf("invalid activity parameter: %s", key)
			}
			if f.Key == "accountRefs" && f.Type != "account-refs" {
				return nil, fmt.Errorf("reserved account selector: %s", key)
			}
			seen[f.Key] = true
			switch f.Type {
			case "account-refs":
				if f.Key != "accountRefs" || f.Required || (f.EmptyMeans != "" && f.EmptyMeans != "all") || f.MaxItems < 1 || f.MaxItems > 200 || len(f.Options) != 0 {
					return nil, fmt.Errorf("invalid account selector: %s", key)
				}
			case "string", "boolean":
				if len(f.Options) != 0 {
					return nil, fmt.Errorf("unexpected parameter options: %s", key)
				}
			case "enum":
				if len(f.Options) == 0 || len(f.Options) > 64 {
					return nil, fmt.Errorf("invalid enum: %s", key)
				}
				values := map[string]bool{}
				for _, o := range f.Options {
					if o.Value == "" || len(o.Value) > 128 || strings.TrimSpace(o.Label) == "" || values[o.Value] {
						return nil, fmt.Errorf("invalid enum option: %s", key)
					}
					values[o.Value] = true
				}
			default:
				return nil, fmt.Errorf("unsupported activity parameter: %s", key)
			}
		}
		// Account selection is a host concern; plugins always get a single account.
		if !seen["accountRefs"] {
			d.Params = append([]accountactivity.ParamField{{Key: "accountRefs", Label: "账号", Type: "account-refs", EmptyMeans: "all", MaxItems: 200}}, d.Params...)
		}
		var permissions struct {
			Network        []string `json:"network"`
			AccountRequest bool     `json:"accountRequest"`
		}
		permRaw, _ := json.Marshal(spec.Manifest["permissions"])
		_ = json.Unmarshal(permRaw, &permissions)
		if len(d.Requests) > 0 && !permissions.AccountRequest {
			return nil, fmt.Errorf("activity requires explicit accountRequest permission: %s", key)
		}
		ops := map[string]accountactivity.AccountOperation{}
		for _, op := range d.Requests {
			target, err := url.Parse(op.URL)
			if err != nil || target.Scheme != "https" || target.User != nil || target.Fragment != "" || target.Host == "" || target.Path == "" || target.RawQuery != "" || !activityIDPattern.MatchString(op.ID) || ops[op.ID].ID != "" {
				return nil, fmt.Errorf("invalid activity request: %s", key)
			}
			switch op.Method {
			case "GET", "POST", "PUT", "PATCH", "DELETE", "HEAD":
			default:
				return nil, fmt.Errorf("unsupported activity method: %s", key)
			}
			origin := target.Scheme + "://" + target.Host
			permitted := false
			for _, p := range permissions.Network {
				if strings.TrimSuffix(p, "/") == origin {
					permitted = true
				}
			}
			if !permitted || origin != accountactivity.AccountRequestOrigin(d.Provider) || (d.ReadOnly && !op.ReadOnly) || ((op.Method == "GET" || op.Method == "HEAD") && !op.ReadOnly) {
				return nil, fmt.Errorf("activity request outside account scope: %s", key)
			}
			ops[op.ID] = op
		}
		owner := spec.PluginID
		if owner == "" {
			owner = stringField(spec.Manifest, "pluginId")
		}
		if owner == "" {
			return nil, fmt.Errorf("activity owner missing: %s", key)
		}
		out[key] = accountActivityBinding{Provider: d.Provider, InstanceID: item.InstanceID, Timeout: time.Duration(d.TimeoutMS) * time.Millisecond, Requests: ops, Action: accountactivity.Action{ID: d.ActionID, Label: d.Label, Description: d.Description, PluginID: owner, ContributionID: item.ID, ReadOnly: d.ReadOnly, Schedulable: d.Schedulable, SupportsProbe: d.SupportsProbe, ScheduleDebounce: time.Duration(d.ScheduleDebounceMS) * time.Millisecond, Params: d.Params}}
	}
	return out, nil
}

func (s *Service) ListAccountActivities() map[string][]accountactivity.Action {
	out := map[string][]accountactivity.Action{}
	if s == nil || s.runtime == nil {
		return out
	}
	lease := s.runtime.Acquire()
	if lease == nil {
		return out
	}
	defer lease.Release()
	for _, b := range lease.Snapshot.AccountActivityBindings {
		out[b.Provider] = append(out[b.Provider], b.Action)
	}
	for provider, actions := range out {
		sort.Slice(actions, func(i, j int) bool { return actions[i].ID < actions[j].ID })
		out[provider] = actions
	}
	return out
}

func (s *Service) RunAccountActivity(ctx context.Context, req accountactivity.ExecutionRequest, broker accountactivity.AccountRequester) (map[string]any, error) {
	failed := func(code string) (map[string]any, error) {
		return map[string]any{"status": "error", "error": code}, nil
	}
	if s == nil || s.runtime == nil {
		return failed("activity_plugin_unavailable")
	}
	lease := s.runtime.Acquire()
	if lease == nil {
		return failed("activity_plugin_unavailable")
	}
	defer lease.Release()
	b, ok := lease.Snapshot.AccountActivityBindings[activityKey(req.Provider, req.ActionID)]
	if !ok {
		return failed("activity_plugin_unavailable")
	}
	if !activityAccountRefPattern.MatchString(req.AccountRef) {
		return failed("activity_account_scope_invalid")
	}
	if req.DryRun && !b.Action.SupportsProbe {
		return failed("activity_probe_unsupported")
	}
	params, code := accountactivity.NormalizeParams(b.Action, req.Params)
	if code != "" {
		return failed(code)
	}
	if selected, ok := params["accountRefs"].([]string); ok && len(selected) > 0 {
		allowed := false
		for _, ref := range selected {
			if ref == req.AccountRef {
				allowed = true
			}
		}
		if !allowed {
			return failed("activity_account_scope_invalid")
		}
	}
	delete(params, "accountRefs")
	kind := "execute"
	if req.DryRun {
		kind = "probe"
	}
	runCtx, cancel := context.WithTimeout(ctx, b.Timeout)
	defer cancel()
	var mu sync.Mutex
	calls := 0
	raw, err := s.runtime.InvokeEmbeddedReverse(runCtx, lease.Generation, b.Action.ContributionID, map[string]any{"schemaVersion": 1, "kind": kind, "provider": req.Provider, "accountRef": req.AccountRef, "actionId": req.ActionID, "params": params}, b.Timeout, func(callCtx context.Context, method string, value json.RawMessage) (any, error) {
		mu.Lock()
		defer mu.Unlock()
		calls++
		if method != "account.activity.request" || broker == nil || calls > 16 {
			return nil, errors.New("account_request_denied")
		}
		var request struct {
			Operation string          `json:"operation"`
			Body      json.RawMessage `json:"body"`
		}
		dec := json.NewDecoder(strings.NewReader(string(value)))
		dec.DisallowUnknownFields()
		var extra any
		if dec.Decode(&request) != nil || dec.Decode(&extra) != io.EOF {
			return nil, errors.New("account_request_invalid")
		}
		op, ok := b.Requests[request.Operation]
		if !ok || ((req.DryRun || b.Action.ReadOnly) && !op.ReadOnly) {
			return nil, errors.New("account_request_operation_denied")
		}
		return broker.Request(callCtx, req, op, request.Body)
	})
	if runCtx.Err() == context.DeadlineExceeded || errorCode(err) == "plugin_rpc_timeout" {
		return failed("activity_plugin_timeout")
	}
	if err != nil {
		return failed("activity_plugin_execution_failed")
	}
	var result map[string]any
	if len(raw) > 32*1024 || json.Unmarshal(raw, &result) != nil || result["schemaVersion"] != float64(1) {
		return failed("activity_plugin_result_invalid")
	}
	status, _ := result["status"].(string)
	switch status {
	case "completed", "claimed", "already_claimed", "nothing_claimable", "not_applicable", "dry_run", "skipped", "error":
	default:
		return failed("activity_plugin_result_invalid")
	}
	if (req.DryRun || b.Action.ReadOnly) && status == "claimed" {
		return failed("activity_plugin_result_invalid")
	}
	// Never trust result identity or arbitrary top-level fields.
	out := map[string]any{"status": status, "provider": req.Provider, "accountRef": req.AccountRef, "actionId": req.ActionID}
	for _, key := range []string{"message", "error", "auth", "credits", "streakDays", "isStreakDay", "activity", "claimable", "metadata"} {
		if v, ok := result[key]; ok {
			out[key] = v
		}
	}
	if msg, ok := out["message"].(string); ok {
		out["message"] = boundedTaskText(msg, 1024)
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
	if status == "error" && (out["error"] == nil || out["error"] == "") {
		out["error"] = "activity_plugin_failed"
	}
	return out, nil
}
