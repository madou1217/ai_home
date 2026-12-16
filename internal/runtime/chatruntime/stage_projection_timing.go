package chatruntime

import (
	"fmt"
	"time"
)

// Owned by one synchronous projection, never the session or a reusable
// ownership cache. Only call-site labels and monotonic durations survive.
type stageProjectionTiming struct {
	started, since, failedAt time.Time
	step, slowest            string
	longest                  time.Duration
	busy                     int
}

func newStageProjectionTiming() stageProjectionTiming {
	now := time.Now()
	return stageProjectionTiming{started: now, since: now, step: "session"}
}

func (t *stageProjectionTiming) enter(step string) {
	if t == nil {
		return
	}
	now := time.Now()
	if elapsed := now.Sub(t.since); elapsed > t.longest {
		t.longest, t.slowest = elapsed, t.step
	}
	t.since, t.step = now, step
}

func (t stageProjectionTiming) summary() string {
	now := time.Now()
	if t.failedAt.IsZero() {
		t.failedAt = now
	}
	previous := ""
	if t.slowest != "" {
		previous = fmt.Sprintf("，此前最长 %s %d ms", t.slowest, t.longest.Milliseconds())
	}
	if t.busy > 0 {
		previous += fmt.Sprintf("，BEGIN 忙退避 %d 次", t.busy)
	}
	return fmt.Sprintf("%s %d ms%s，总计 %d ms", t.step, t.failedAt.Sub(t.since).Milliseconds(), previous, now.Sub(t.started).Milliseconds())
}
