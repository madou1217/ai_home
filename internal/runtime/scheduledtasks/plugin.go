package scheduledtasks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/accountactivity"
)

// PluginTaskPort is the scheduler's only dependency on external task execution.
// The host resolves the active capability again for every run.
type PluginTaskPort interface {
	ListPluginTasks() []EventDescriptor
	RunPluginTask(context.Context, string, PluginTaskRequest) EventResult
}

type PluginTaskRequest struct {
	SchemaVersion int            `json:"schemaVersion"`
	Kind          string         `json:"kind"`
	TaskID        string         `json:"taskId"`
	RunID         string         `json:"runId"`
	Trigger       string         `json:"trigger"`
	ScheduledAt   int64          `json:"scheduledAt,omitempty"`
	StartedAt     int64          `json:"startedAt"`
	Params        map[string]any `json:"params"`
}

// PluginTaskDescriptor is the v1 describe response. One contribution is one task.
type PluginTaskDescriptor struct {
	SchemaVersion int              `json:"schemaVersion"`
	Label         string           `json:"label"`
	Description   string           `json:"description"`
	TimeoutMS     int64            `json:"timeoutMs,omitempty"`
	Params        []ParamFieldView `json:"params,omitempty"`
}

var pluginEventPattern = regexp.MustCompile(`^plugin:[a-f0-9]{64}$`)
var pluginParamPattern = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_.-]{0,63}$`)

func IsPluginEventID(id string) bool { return pluginEventPattern.MatchString(id) }

func ValidatePluginDescriptor(d *PluginTaskDescriptor) error {
	d.Label = strings.TrimSpace(d.Label)
	if d.SchemaVersion != 1 || d.Label == "" || len(d.Label) > 256 || len(d.Description) > 2048 || len(d.Params) > 32 {
		return errors.New("invalid descriptor")
	}
	if d.TimeoutMS == 0 {
		d.TimeoutMS = int64((10 * time.Minute) / time.Millisecond)
	}
	if d.TimeoutMS < 1000 || d.TimeoutMS > MaxRunDuration.Milliseconds() {
		return errors.New("invalid timeout")
	}
	seen := map[string]bool{}
	for _, f := range d.Params {
		if !pluginParamPattern.MatchString(f.Key) || seen[f.Key] || strings.TrimSpace(f.Label) == "" || len(f.Label) > 256 || len(f.Description) > 1024 || f.OptionsFrom != "" || f.MaxItems != 0 || f.EmptyMeans != "" {
			return errors.New("invalid parameter declaration")
		}
		seen[f.Key] = true
		switch f.Type {
		case "string", "boolean":
			if len(f.Options) != 0 {
				return errors.New("unexpected options")
			}
		case "enum":
			if len(f.Options) == 0 || len(f.Options) > 64 {
				return errors.New("invalid enum")
			}
			options := map[string]bool{}
			for _, o := range f.Options {
				if o.Value == "" || len(o.Value) > 256 || options[o.Value] || strings.TrimSpace(o.Label) == "" || len(o.Label) > 256 || len(o.Description) > 1024 {
					return errors.New("invalid enum option")
				}
				options[o.Value] = true
			}
		default:
			return errors.New("unsupported parameter type")
		}
	}
	return nil
}

func ValidatePluginParams(fields []ParamFieldView, params map[string]any) error {
	encoded, err := json.Marshal(params)
	if err != nil || len(encoded) > 48*1024 {
		return errors.New("parameters_too_large")
	}
	declared := map[string]bool{}
	for _, field := range fields {
		declared[field.Key] = true
		value, ok := params[field.Key]
		if !ok {
			if field.Required {
				return fmt.Errorf("%s_required", field.Key)
			}
			continue
		}
		valid := false
		switch field.Type {
		case "string":
			v, ok := value.(string)
			valid = ok && len(v) <= 8192 && (!field.Required || strings.TrimSpace(v) != "")
		case "boolean":
			_, valid = value.(bool)
		case "enum":
			if v, ok := value.(string); ok {
				for _, o := range field.Options {
					if o.Value == v {
						valid = true
						break
					}
				}
			}
		}
		if !valid {
			return fmt.Errorf("%s_invalid", field.Key)
		}
	}
	for key := range params {
		if !declared[key] {
			return errors.New("unknown_parameter")
		}
	}
	return nil
}

func (s *Service) listEvents() []EventDescriptor {
	events := ListScheduledEvents(s.catalog)
	if s.pluginTasks != nil {
		events = append(events, s.pluginTasks.ListPluginTasks()...)
	}
	return events
}

func (s *Service) runPluginTask(ctx context.Context, task Task, trigger string, startedAt int64) RunTaskResult {
	if s.pluginTasks == nil {
		rec := s.finalizeTaskExecution(task, trigger, startedAt, EventResult{Status: "error", Error: "plugin_task_unavailable"})
		return RunTaskResult{OK: true, Record: &rec}
	}
	release, denied := s.guard.Acquire(accountactivity.RunKey(task.EventID, task.EventParams), 0)
	if denied != nil {
		return s.recordSkippedByGuard(task.ID, trigger, string(denied.Reason))
	}
	defer release()
	s.setTaskRunningFlag(task.ID, true, startedAt)
	runCtx, cancel := context.WithTimeout(ctx, MaxRunDuration)
	defer cancel()
	request := PluginTaskRequest{SchemaVersion: 1, Kind: "run", TaskID: task.ID, RunID: "srec-" + newUUID(), Trigger: trigger, StartedAt: startedAt, Params: task.EventParams}
	if trigger == TriggerSchedule {
		request.ScheduledAt = task.NextRunAt
	}
	outcome := s.pluginTasks.RunPluginTask(runCtx, task.EventID, request)
	outcome.RunID = request.RunID
	rec := s.finalizeTaskExecution(task, trigger, startedAt, outcome)
	return RunTaskResult{OK: true, Record: &rec}
}
