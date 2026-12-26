package terminaltitle

import (
	"strings"
	"time"
)

// DefaultRotateInterval matches the historical 4s carousel pace. The title is
// event-driven elsewhere; this timer only advances the frame index.
const DefaultRotateInterval = 4 * time.Second

// NoticeTTL is how long an event announcement (for example an account switch)
// keeps the title before normal frames resume.
const NoticeTTL = 12 * time.Second

// Rotator owns the frame index, attention selection and event notices.
type Rotator struct {
	interval time.Duration
	index    int

	notice      string
	noticeUntil time.Time
}

// NewRotator builds a rotator with the default 4s interval.
func NewRotator() *Rotator { return &Rotator{interval: DefaultRotateInterval} }

// WithInterval overrides the rotation interval (tests or callers with a
// different cadence). Zero or negative keeps the default.
func (r *Rotator) WithInterval(interval time.Duration) *Rotator {
	if interval > 0 {
		r.interval = interval
	}
	return r
}

// Interval reports the configured rotation interval.
func (r *Rotator) Interval() time.Duration {
	if r == nil || r.interval <= 0 {
		return DefaultRotateInterval
	}
	return r.interval
}

// Notify announces a transient event. While the notice is active it outranks
// every frame; after the TTL normal rotation resumes.
func (r *Rotator) Notify(text string, ttl time.Duration, now time.Time) {
	if r == nil {
		return
	}
	cleaned := Clean(text, MaxFrameRunes)
	if cleaned == "" {
		return
	}
	if ttl <= 0 {
		ttl = NoticeTTL
	}
	r.notice = cleaned
	r.noticeUntil = now.Add(ttl)
}

// ClearNotice drops an active event announcement so normal frames resume
// immediately (a new turn or a resolved question supersedes the old warning).
func (r *Rotator) ClearNotice() {
	if r == nil {
		return
	}
	r.notice = ""
	r.noticeUntil = time.Time{}
}

// Next returns the next title text, or "" when there is nothing to show.
func (r *Rotator) Next(frames []Frame, now time.Time) string {
	if r == nil {
		return ""
	}
	if strings.TrimSpace(r.notice) != "" {
		if now.Before(r.noticeUntil) {
			return r.notice
		}
		r.notice = ""
	}
	eligible := Select(frames)
	if len(eligible) == 0 {
		return ""
	}
	index := r.index % len(eligible)
	r.index++
	return eligible[index]
}
