package pluginhost

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode"

	appplugins "github.com/madou1217/ai_home/application/pluginruntime"
	"github.com/madou1217/ai_home/internal/runtime/scheduledtasks"
)

const ScheduledTaskCapability = "scheduled.task"

type scheduledTaskBinding struct {
	Event scheduledtasks.EventDescriptor
}

func collectScheduledTaskBindings(ctx context.Context, projection appplugins.Projection, specs []PluginSpec, invoke func(context.Context, int64, string, any, time.Duration) (json.RawMessage, error)) (map[string]scheduledTaskBinding, error) {
	owners := map[string]string{}
	for _, spec := range specs {
		pluginID := spec.PluginID
		if pluginID == "" {
			pluginID = stringField(spec.Manifest, "pluginId")
		}
		owners[spec.InstanceID] = pluginID
	}
	result := map[string]scheduledTaskBinding{}
	seen := map[string]bool{}
	for _, item := range projection.ByCapability(ScheduledTaskCapability) {
		owner := owners[item.InstanceID]
		if owner == "" || seen[item.ID] {
			return nil, fmt.Errorf("invalid scheduled task owner or duplicate contribution: %s", item.ID)
		}
		seen[item.ID] = true
		raw, err := invoke(ctx, projection.Generation, item.ID, map[string]any{"schemaVersion": 1, "kind": "describe"}, 3*time.Second)
		var d scheduledtasks.PluginTaskDescriptor
		if err != nil || len(raw) > 65536 || json.Unmarshal(raw, &d) != nil || scheduledtasks.ValidatePluginDescriptor(&d) != nil {
			return nil, fmt.Errorf("invalid scheduled task descriptor: %s", item.ID)
		}
		identity, _ := json.Marshal([]string{owner, item.InstanceID, item.ID})
		digest := sha256.Sum256(identity)
		id := "plugin:" + hex.EncodeToString(digest[:])
		result[id] = scheduledTaskBinding{Event: scheduledtasks.EventDescriptor{ID: id, Kind: "plugin", PluginID: owner, InstanceID: item.InstanceID, ContributionID: item.ID, Label: d.Label, Description: d.Description, TimeoutMS: d.TimeoutMS, Params: d.Params, Available: true}}
	}
	return result, nil
}

func (s *Service) ListPluginTasks() []scheduledtasks.EventDescriptor {
	if s == nil || s.runtime == nil {
		return nil
	}
	lease := s.runtime.Acquire()
	if lease == nil {
		return nil
	}
	defer lease.Release()
	events := make([]scheduledtasks.EventDescriptor, 0, len(lease.Snapshot.ScheduledTaskBindings))
	for _, b := range lease.Snapshot.ScheduledTaskBindings {
		events = append(events, b.Event)
	}
	sort.Slice(events, func(i, j int) bool { return events[i].ID < events[j].ID })
	return events
}

func (s *Service) RunPluginTask(ctx context.Context, id string, req scheduledtasks.PluginTaskRequest) scheduledtasks.EventResult {
	failure := func(code string) scheduledtasks.EventResult {
		return scheduledtasks.EventResult{Status: "error", Error: code}
	}
	if s == nil || s.runtime == nil {
		return failure("plugin_task_unavailable")
	}
	lease := s.runtime.Acquire()
	if lease == nil {
		return failure("plugin_task_unavailable")
	}
	defer lease.Release()
	binding, ok := lease.Snapshot.ScheduledTaskBindings[id]
	if !ok {
		return failure("plugin_task_unavailable")
	}
	if err := scheduledtasks.ValidatePluginParams(binding.Event.Params, req.Params); err != nil {
		return failure("plugin_task_params_invalid")
	}
	timeout := time.Duration(binding.Event.TimeoutMS) * time.Millisecond
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	raw, err := s.runtime.Invoke(runCtx, lease.Generation, binding.Event.ContributionID, req, timeout)
	if runCtx.Err() == context.DeadlineExceeded || errorCode(err) == "plugin_rpc_timeout" {
		return failure("plugin_task_timeout")
	}
	if runCtx.Err() != nil {
		return failure("plugin_task_cancelled")
	}
	if err != nil {
		return failure("plugin_task_execution_failed")
	}
	var outcome struct {
		SchemaVersion int    `json:"schemaVersion"`
		Status        string `json:"status"`
		Summary       string `json:"summary,omitempty"`
		Error         string `json:"error,omitempty"`
	}
	if len(raw) > 16384 || json.Unmarshal(raw, &outcome) != nil || outcome.SchemaVersion != 1 {
		return failure("plugin_task_result_invalid")
	}
	switch outcome.Status {
	case "ok", "skipped":
		if outcome.Error != "" {
			return failure("plugin_task_result_invalid")
		}
	case "error":
		if outcome.Error == "" {
			outcome.Error = "plugin_task_failed"
		}
	default:
		return failure("plugin_task_result_invalid")
	}
	return scheduledtasks.EventResult{Status: outcome.Status, Summary: boundedTaskText(outcome.Summary, 400), Error: boundedTaskText(outcome.Error, 128)}
}

func boundedTaskText(value string, limit int) string {
	value = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, strings.TrimSpace(value))
	runes := []rune(value)
	if len(runes) > limit {
		return string(runes[:limit])
	}
	return value
}
