package pluginhost

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	appplugins "github.com/madou1217/ai_home/application/pluginruntime"
	"github.com/madou1217/ai_home/internal/runtime/scheduledtasks"
	"github.com/madou1217/ai_home/internal/transport/http/webuischeduledtasksapi"
)

type scheduledTestAuth bool

func (a scheduledTestAuth) Authorized(*http.Request) bool { return bool(a) }

// TestScheduledTaskPluginNative uses the real Node plugin host, real IPC
// (Windows named pipe or Unix socket), child process and scheduler state.
func TestScheduledTaskPluginNative(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node executable not found; skipping scheduled task integration test")
	}
	repo := locateRepoRoot(t)
	dir := filepath.Join(repo, "examples", "plugins", "scheduled-task")
	raw, err := os.ReadFile(filepath.Join(dir, "plugin.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest map[string]any
	if err = json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	spec := NewPluginSpec(dir, "example.scheduled-task", "example.scheduled-task", "1.0.0", manifest, nil)
	makeRuntime := func() *Runtime {
		t.Helper()
		sock := ""
		if runtime.GOOS != "windows" {
			sock = filepath.Join(os.TempDir(), "aih-st-"+newTicketID()[:12]+".sock")
			t.Cleanup(func() { _ = os.Remove(sock) })
		}
		rt, err := NewRuntime(RuntimeOptions{AIHomeDir: home, RepoRoot: repo, NodePath: node, HostVersion: "1.0.0", SocketPath: sock})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c, cc := context.WithTimeout(context.Background(), 5*time.Second); defer cc(); _ = rt.Stop(c) })
		return rt
	}
	rt := makeRuntime()
	host := &Service{runtime: rt}
	now := time.Now()
	newScheduler := func() *scheduledtasks.Service {
		s, err := scheduledtasks.NewService(scheduledtasks.ServiceDependencies{AIHomeDir: home, PluginTasks: host, Now: func() time.Time { return now }, Location: time.UTC})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	scheduler := newScheduler()
	if len(host.ListPluginTasks()) != 0 {
		t.Fatal("inactive plugin discovered")
	}
	if _, err := rt.Publish(ctx, []PluginSpec{spec}, nil); err != nil {
		t.Fatal(err)
	}
	events := host.ListPluginTasks()
	if len(events) != 1 || !events[0].Available || events[0].PluginID != spec.PluginID || events[0].ContributionID != "example.scheduled-task.echo" {
		t.Fatalf("bad discovery: %+v", events)
	}
	event := events[0]
	if !scheduledtasks.IsPluginEventID(event.ID) {
		t.Fatal("bad id")
	}
	h, err := webuischeduledtasksapi.NewHandler(webuischeduledtasksapi.Dependencies{Authorizer: scheduledTestAuth(true), Service: scheduler})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, webuischeduledtasksapi.TasksPath, nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), event.ID) {
		t.Fatal("HTTP discovery failed")
	}
	hDenied, _ := webuischeduledtasksapi.NewHandler(webuischeduledtasksapi.Dependencies{Authorizer: scheduledTestAuth(false), Service: scheduler})
	rec = httptest.NewRecorder()
	hDenied.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, webuischeduledtasksapi.TasksPath, nil))
	if rec.Code != 401 {
		t.Fatal("authorization failed")
	}
	enabled := false
	schedule := &scheduledtasks.ScheduleInput{Kind: "daily", At: "01:00"}
	for _, params := range []map[string]any{{}, {"message": "ok", "uppercase": "yes"}, {"message": "ok", "unknown": "no"}} {
		_, code := scheduler.Upsert(scheduledtasks.UpsertInput{EventID: event.ID, EventParams: params, Schedule: schedule, Enabled: &enabled})
		if !strings.HasPrefix(code, "event_params_invalid:") {
			t.Fatalf("invalid params accepted: %v %s", params, code)
		}
	}
	params := map[string]any{"message": "native platform test", "uppercase": true}
	task, code := scheduler.Upsert(scheduledtasks.UpsertInput{EventID: event.ID, EventParams: params, Schedule: schedule, Enabled: &enabled})
	if code != "" {
		t.Fatal(code)
	}
	verifyRun := func(trigger string) {
		t.Helper()
		r := scheduler.RunTask(ctx, task.ID, trigger)
		if !r.OK || r.Record == nil || r.Record.Status != "ok" || r.Record.Summary != "NATIVE PLATFORM TEST" || r.Record.Trigger != trigger {
			t.Fatalf("bad run: %+v record=%+v", r, r.Record)
		}
		if !strings.HasPrefix(r.Record.ID, "srec-") {
			t.Fatal("bad run id")
		}
	}
	verifyRun(scheduledtasks.TriggerManual)
	t.Log("PASS real child process, result persistence and HTTP discovery")
	// Disabling the plugin removes its capability without removing its schedule.
	if _, err := rt.Publish(ctx, nil, nil); err != nil {
		t.Fatal(err)
	}
	if len(host.ListPluginTasks()) != 0 {
		t.Fatal("disabled plugin still discoverable")
	}
	found := false
	for _, e := range scheduler.List().Events {
		if e.ID == event.ID && !e.Available {
			found = true
		}
	}
	if !found {
		t.Fatal("missing unavailable placeholder")
	}
	result := scheduler.RunTask(ctx, task.ID, scheduledtasks.TriggerManual)
	if result.Record == nil || result.Record.Error != "plugin_task_unavailable" {
		t.Fatalf("unavailable task executed: %+v", result)
	}
	if _, err := rt.Publish(ctx, []PluginSpec{spec}, nil); err != nil {
		t.Fatal(err)
	}
	if e := host.ListPluginTasks(); len(e) != 1 || e[0].ID != event.ID {
		t.Fatal("identity not stable on re-enable")
	}
	verifyRun(scheduledtasks.TriggerManual)
	// Reject a malformed candidate; healthy live generation remains intact.
	badDir := t.TempDir()
	badEntry := filepath.Join(badDir, "bad.cjs")
	if err := os.WriteFile(badEntry, []byte("module.exports={apply(ctx){ctx.aih.register('example.scheduled-task.echo',()=>({schemaVersion:999,label:'bad'}))}}"), 0600); err != nil {
		t.Fatal(err)
	}
	bad := spec
	bad.EntryPath = badEntry
	bad.Directory = badDir
	bad.Version = "1.1.0"
	if _, err := rt.Publish(ctx, []PluginSpec{bad}, nil); err == nil {
		t.Fatal("malformed candidate published")
	}
	verifyRun(scheduledtasks.TriggerManual)
	t.Log("PASS deactivate/reactivate and reject invalid generation")
	if err := rt.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	rt = makeRuntime()
	host.runtime = rt
	if _, err := rt.Publish(ctx, []PluginSpec{spec}, nil); err != nil {
		t.Fatal(err)
	}
	scheduler = newScheduler()
	if !scheduler.TaskExists(task.ID) || scheduler.Records(scheduledtasks.RecordsQuery{TaskID: task.ID}).Total != 4 {
		t.Fatal("persisted history missing")
	}
	if _, code := scheduler.SetEnabled(task.ID, true); code != "" {
		t.Fatal(code)
	}
	now = now.Add(25 * time.Hour)
	scheduler.Tick(ctx)
	records := scheduler.Records(scheduledtasks.RecordsQuery{TaskID: task.ID})
	if records.Total != 5 || records.Records[0].Status != "ok" || records.Records[0].Trigger != scheduledtasks.TriggerSchedule || records.Records[0].Summary != "NATIVE PLATFORM TEST" {
		t.Fatalf("tick did not execute: %+v", records)
	}
	if _, code := scheduler.SetEnabled(task.ID, false); code != "" {
		t.Fatal(code)
	}
	now = now.Add(24 * time.Hour)
	scheduler.Tick(ctx)
	if scheduler.Records(scheduledtasks.RecordsQuery{TaskID: task.ID}).Total != 5 {
		t.Fatal("paused task auto-ran")
	}
	t.Logf("PASS restart, persisted schedules, tick and pause on %s/%s", runtime.GOOS, runtime.GOARCH)
}

func TestScheduledTaskDescriptorRejectsInvalid(t *testing.T) {
	spec := PluginSpec{InstanceID: "instance", PluginID: "owner"}
	projection := appplugins.Projection{Generation: 1, Contributions: []appplugins.Contribution{{ID: "owner.run", Capability: ScheduledTaskCapability, InstanceID: "instance"}}}
	cases := []string{
		`{"schemaVersion":2,"label":"bad"}`,
		`{"schemaVersion":1,"label":"bad","timeoutMs":999}`,
		`{"schemaVersion":1,"label":"bad","params":[{"key":"x","label":"X","type":"account-refs"}]}`,
		`{"schemaVersion":1,"label":"bad","params":[{"key":"x","label":"X","type":"boolean"},{"key":"x","label":"X","type":"boolean"}]}`,
	}
	for _, raw := range cases {
		_, err := collectScheduledTaskBindings(context.Background(), projection, []PluginSpec{spec}, func(context.Context, int64, string, any, time.Duration) (json.RawMessage, error) {
			return json.RawMessage(raw), nil
		})
		if err == nil {
			t.Fatalf("bad descriptor accepted: %s", raw)
		}
	}
}

func TestScheduledTaskPluginFailureSemantics(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node executable not found; skipping scheduled task integration test")
	}
	repo := locateRepoRoot(t)
	home := t.TempDir()
	dir := t.TempDir()
	entry := filepath.Join(dir, "index.cjs")
	const id = "example.scheduled-faults.run"
	src := `module.exports={apply(ctx){ctx.aih.register('example.scheduled-faults.run',async(v,c)=>{
 if(v.kind==='describe')return {schemaVersion:1,label:'fault fixture',timeoutMs:1000,params:[{key:'mode',label:'mode',type:'enum',required:true,options:['ok','error','skipped','invalid','slow','throw'].map(value=>({value,label:value}))}]};
 if(v.params.mode==='slow'){await new Promise((resolve)=>{const timer=setTimeout(resolve,5000);c.signal.addEventListener('abort',()=>{clearTimeout(timer);resolve()},{once:true})});}
 if(v.params.mode==='throw')throw new Error('fixture failure');
 if(v.params.mode==='invalid')return {schemaVersion:2,status:'ok'};
 if(v.params.mode==='error')return {schemaVersion:1,status:'error',error:'fixture_error'};
 if(v.params.mode==='skipped')return {schemaVersion:1,status:'skipped',summary:'no work'};
 return {schemaVersion:1,status:'ok',summary:'done'};
 })}}`
	if err := os.WriteFile(entry, []byte(src), 0600); err != nil {
		t.Fatal(err)
	}
	manifest := makeValidTestManifest("example.scheduled-faults", "1.0.0", "index.cjs", id, ScheduledTaskCapability)
	spec := NewPluginSpec(dir, "example.scheduled-faults", "example.scheduled-faults", "1.0.0", manifest, nil)
	sock := ""
	if runtime.GOOS != "windows" {
		sock = filepath.Join(os.TempDir(), "aih-st-"+newTicketID()[:12]+".sock")
		t.Cleanup(func() { _ = os.Remove(sock) })
	}
	rt, err := NewRuntime(RuntimeOptions{AIHomeDir: home, RepoRoot: repo, NodePath: node, HostVersion: "1.0.0", SocketPath: sock})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c, cc := context.WithTimeout(context.Background(), 5*time.Second); defer cc(); _ = rt.Stop(c) })
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := rt.Publish(ctx, []PluginSpec{spec}, nil); err != nil {
		t.Fatal(err)
	}
	host := &Service{runtime: rt}
	events := host.ListPluginTasks()
	if len(events) != 1 {
		t.Fatal("missing fixture")
	}
	for _, tc := range []struct{ mode, status, code string }{
		{"ok", "ok", ""}, {"error", "error", "fixture_error"}, {"skipped", "skipped", ""}, {"invalid", "error", "plugin_task_result_invalid"}, {"throw", "error", "plugin_task_execution_failed"}, {"slow", "error", "plugin_task_timeout"}, {"unknown", "error", "plugin_task_params_invalid"},
	} {
		req := scheduledtasks.PluginTaskRequest{SchemaVersion: 1, Kind: "run", TaskID: "task", RunID: "run", Trigger: "manual", StartedAt: time.Now().UnixMilli(), Params: map[string]any{"mode": tc.mode}}
		r := host.RunPluginTask(ctx, events[0].ID, req)
		if r.Status != tc.status || r.Error != tc.code {
			t.Fatalf("%s: got %+v want %s/%s", tc.mode, r, tc.status, tc.code)
		}
	}
	// A timeout must not poison the host or affect the next invocation.
	req := scheduledtasks.PluginTaskRequest{SchemaVersion: 1, Kind: "run", TaskID: "task", RunID: "run", Trigger: "manual", Params: map[string]any{"mode": "ok"}}
	if r := host.RunPluginTask(ctx, events[0].ID, req); r.Status != "ok" {
		t.Fatalf("post-timeout recovery: %+v", r)
	}
	if r := host.RunPluginTask(ctx, id, req); r.Error != "plugin_task_unavailable" {
		t.Fatal("unbound raw contribution was invokable")
	}
	t.Logf("PASS result validation, plugin failures, timeout, recovery and identity binding on %s/%s", runtime.GOOS, runtime.GOARCH)
}
