package terminaltitle

import "time"

type announcement struct {
	key       string
	text      string
	remaining int
	showNext  bool
	showing   bool
	nextAt    time.Time
	expiresAt time.Time
}

// Announce interleaves a bounded number of event frames with normal titles.
// Re-reading the same event cannot restart it; a new event resets the policy.
// Event-driven renders within one slot do not consume additional repetitions.
func (r *Rotator) Announce(key, text string, repeats int, now time.Time) {
	if r == nil || key == "" || key == r.announcement.key || repeats <= 0 {
		return
	}
	text = Clean(text, MaxFrameRunes)
	if text == "" {
		return
	}
	repeats = min(repeats, 10)
	r.announcement = announcement{
		key: key, text: text, remaining: repeats, showNext: true,
		nextAt:    now,
		expiresAt: now.Add(time.Duration(2*repeats+1) * r.Interval()),
	}
}

func (r *Rotator) announcementFrame(now time.Time) string {
	a := &r.announcement
	if a.text == "" || !now.Before(a.expiresAt) {
		return ""
	}
	if now.Before(a.nextAt) {
		if a.showing {
			return a.text
		}
		return ""
	}
	if a.remaining <= 0 {
		return ""
	}
	// Stay anchored to the event's cadence. A ticker a few milliseconds early
	// must not extend every alternating slot by another full interval.
	steps := now.Sub(a.nextAt)/r.Interval() + 1
	a.nextAt = a.nextAt.Add(steps * r.Interval())
	a.showing = a.showNext
	a.showNext = !a.showNext
	if a.showing {
		a.remaining--
		return a.text
	}
	return ""
}
