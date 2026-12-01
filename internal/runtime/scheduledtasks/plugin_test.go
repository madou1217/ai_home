package scheduledtasks

import (
	"context"
	"strings"
	"testing"
	"time"
)

type testPluginPort struct {
	event   EventDescriptor
	calls   chan PluginTaskRequest
	release chan struct{}
}

func (p *testPluginPort) ListPluginTasks() []EventDescriptor { return []EventDescriptor{p.event} }
func (p *testPluginPort) RunPluginTask(ctx context.Context, _ string, r PluginTaskRequest) EventResult {
	p.calls <- r
	if p.release != nil {
		select {
		case <-p.release:
		case <-ctx.Done():
			return EventResult{Status: "error", Error: "cancelled"}
		}
	}
	return EventResult{Status: "ok", Summary: "done"}
}

func TestScheduledPluginRunIdentityAndGuard(t *testing.T) {
	now := time.Now()
	port := &testPluginPort{event: EventDescriptor{ID: "plugin:" + strings.Repeat("a", 64), Kind: "plugin", Label: "test", Available: true, Params: []ParamFieldView{{Key: "name", Label: "name", Type: "string", Required: true}}}, calls: make(chan PluginTaskRequest, 2), release: make(chan struct{})}
	svc, err := NewService(ServiceDependencies{AIHomeDir: t.TempDir(), PluginTasks: port, Now: func() time.Time { return now }, Location: time.UTC})
	if err != nil {
		t.Fatal(err)
	}
	input := UpsertInput{EventID: port.event.ID, EventParams: map[string]any{"name": "same"}, Schedule: &ScheduleInput{Kind: "daily", At: "00:00"}}
	a, code := svc.Upsert(input)
	if code != "" {
		t.Fatal(code)
	}
	b, code := svc.Upsert(input)
	if code != "" {
		t.Fatal(code)
	}
	result := make(chan RunTaskResult, 1)
	go func() { result <- svc.RunTask(context.Background(), a.ID, TriggerManual) }()
	defer func() {
		select {
		case <-port.release:
		default:
			close(port.release)
		}
	}()
	var req PluginTaskRequest
	select {
	case req = <-port.calls:
	case <-time.After(5 * time.Second):
		t.Fatal("missing invocation")
	}
	if req.Kind != "run" || req.SchemaVersion != 1 || req.TaskID != a.ID || req.Trigger != TriggerManual || req.ScheduledAt != 0 {
		t.Fatalf("bad request: %+v", req)
	}
	if r := svc.RunTask(context.Background(), a.ID, TriggerManual); r.Error != "task_running" {
		t.Fatalf("same task reentry: %+v", r)
	}
	if r := svc.RunTask(context.Background(), b.ID, TriggerManual); !r.Skipped {
		t.Fatalf("same event and params reentry: %+v", r)
	}
	close(port.release)
	select {
	case r := <-result:
		if r.Record == nil || r.Record.ID != req.RunID || r.Record.Status != "ok" {
			t.Fatalf("run identity mismatch: %+v", r)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("missing result")
	}
	if svc.IsRunning(a.ID) {
		t.Fatal("running flag not cleared")
	}
	if got := svc.Records(RecordsQuery{TaskID: a.ID}); got.Total != 1 || got.Records[0].ID != req.RunID {
		t.Fatal("persisted ID mismatch")
	}
}
