package main

import (
	"math"
	"time"
)

// terminalScrollMotion is bounded, interruption-safe navigation, not an idle
// animation. Large jumps are shortened so Home/End never fly through a report.
type terminalScrollMotion struct {
	from, to float64
	started  time.Time
}

func (m *terminalScrollMotion) position(now time.Time) (int, bool) {
	if !terminalMotionEnabled() || m.started.IsZero() {
		return int(m.to), false
	}
	t := float64(now.Sub(m.started)) / float64(130*time.Millisecond)
	if t >= 1 {
		return int(m.to), false
	}
	t = math.Max(0, t)
	ease := 1 - math.Pow(1-t, 3)
	return int(math.Round(m.from + (m.to-m.from)*ease)), true
}

func (m *terminalScrollMotion) move(target, room int, now time.Time) {
	at, _ := m.position(now)
	delta := target - at
	limit := maxInt(1, minInt(6, room/3))
	if delta > limit {
		at = target - limit
	} else if delta < -limit {
		at = target + limit
	}
	m.from, m.to, m.started = float64(at), float64(target), now
}

func (m *terminalScrollMotion) snap(target int) {
	m.from, m.to, m.started = float64(target), float64(target), time.Time{}
}
