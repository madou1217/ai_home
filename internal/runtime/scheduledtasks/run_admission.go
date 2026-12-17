package scheduledtasks

import (
	"context"
	"strings"
)

// Reserve synchronously, before returning HTTP 202. Delete, edit and both
// triggers take stateMu before runMu; no locks are held while running a job.
func (s *Service) reserveRun(id, trigger string) (Task, int64, string) {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	now := s.now().UnixMilli()
	state := readStateFile(s.aiHomeDir, now)
	idx := findTaskIndex(state.Tasks, strings.TrimSpace(id))
	if idx < 0 {
		return Task{}, 0, "task_not_found"
	}
	target := state.Tasks[idx]
	if trigger == TriggerSchedule && (!target.Enabled || target.NextRunAt <= 0 || target.NextRunAt > now) {
		return Task{}, 0, "task_not_due"
	}
	s.runMu.Lock()
	defer s.runMu.Unlock()
	if s.paused {
		return Task{}, 0, "task_service_paused"
	}
	if _, busy := s.running[target.ID]; busy {
		return Task{}, 0, "task_running"
	}
	s.running[target.ID] = now
	return target, now, ""
}

func (s *Service) StartManual(id string) string {
	task, start, code := s.reserveRun(id, TriggerManual)
	if code == "" {
		go s.executeReserved(context.Background(), task, TriggerManual, start)
	}
	return code
}

func (s *Service) RunTask(ctx context.Context, id, trigger string) RunTaskResult {
	if trigger != TriggerSchedule {
		trigger = TriggerManual
	}
	task, start, code := s.reserveRun(id, trigger)
	if code == "task_not_due" {
		return RunTaskResult{OK: true, Skipped: true, Reason: code}
	}
	if code != "" {
		return RunTaskResult{Error: code}
	}
	return s.executeReserved(ctx, task, trigger, start)
}

// TryPause closes both ticker and manual admission, without holding runMu
// while the service manager shuts down or an operator reads task status.
func (s *Service) TryPause() (resume func(), ok bool) {
	s.runMu.Lock()
	defer s.runMu.Unlock()
	if s.paused || s.ticking || len(s.running) != 0 {
		return nil, false
	}
	s.paused = true
	return func() { s.runMu.Lock(); s.paused = false; s.runMu.Unlock() }, true
}

func (s *Service) Busy() bool {
	s.runMu.Lock()
	defer s.runMu.Unlock()
	return s.paused || s.ticking || len(s.running) > 0
}
