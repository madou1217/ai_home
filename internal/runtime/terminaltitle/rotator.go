package terminaltitle

import (
	"strings"
	"time"
)

// DefaultRotateInterval matches the historical 4s carousel pace. The title is
// event-driven elsewhere; this timer only advances the frame index.
const DefaultRotateInterval = 4 * time.Second

// NoticeTTL is the default lifetime of a transient status notice.
const NoticeTTL = 12 * time.Second

// Rotator owns the frame index, attention selection and event notices.
type Rotator struct {
	interval time.Duration
	index    int

	working bool
	spinner int

	notice           string
	noticeUntil      time.Time
	noticeAttention  bool
	announcement     announcement
	subagentsRunning int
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

// Notify announces a transient status. Persistent attention and bounded route
// announcements take precedence; normal rotation resumes after the TTL.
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
	// Re-delivering the same active notice (e.g. via two SSE streams) must not
	// extend its lifetime or re-arm it after expiry.
	if r.notice == cleaned && now.Before(r.noticeUntil) {
		return
	}
	r.notice = cleaned
	r.noticeUntil = now.Add(ttl)
	r.noticeAttention = false
}

// NotifyAttention keeps hook-only questions/failures above route announcements
// until their state snapshot catches up, or their bounded TTL expires.
func (r *Rotator) NotifyAttention(text string, ttl time.Duration, now time.Time) {
	r.Notify(text, ttl, now)
	if r != nil {
		r.noticeAttention = true
	}
}

// ClearNotice drops an active event announcement so normal frames resume
// immediately (a new turn or a resolved question supersedes the old warning).
func (r *Rotator) ClearNotice() {
	if r == nil {
		return
	}
	r.notice = ""
	r.noticeUntil = time.Time{}
	r.noticeAttention = false
}

const subagentNoticePrefix = "↳ 子任务运行中"

// SyncSubagents reconciles subagent progress on every render: it replaces a
// stale completion notice when subagents are still active and clears only its
// own subagent notice once none remain, leaving question/failure notices intact.
func (r *Rotator) SyncSubagents(count int, now time.Time) {
	if r == nil {
		return
	}
	changed := count != r.subagentsRunning
	r.subagentsRunning = count
	isSubagentNotice := strings.HasPrefix(r.notice, subagentNoticePrefix)
	if count <= 0 {
		if isSubagentNotice {
			r.ClearNotice()
		}
		return
	}
	if r.noticeAttention && now.Before(r.noticeUntil) {
		return
	}
	label := SubagentRunningLabel(count)
	if isSubagentNotice {
		r.notice = label
		if now.After(r.noticeUntil) {
			r.noticeUntil = now.Add(DefaultRotateInterval)
		}
		return
	}
	if changed {
		r.Notify(label, 2*DefaultRotateInterval, now)
	}
}

// SetWorking toggles the busy spinner prefix. Starting a working turn resets
// the spinner to its first frame; leaving the working state clears it.
func (r *Rotator) SetWorking(working bool) {
	if r == nil || working == r.working {
		return
	}
	r.working = working
	r.spinner = 0
}

// Spin advances the working animation one frame and returns the current title
// without moving the carousel. Callers tick at SpinnerInterval while working.
func (r *Rotator) Spin(frames []Frame, now time.Time) string {
	if r == nil {
		return ""
	}
	if r.working {
		r.spinner++
	}
	return r.step(frames, now, false)
}

func (r *Rotator) decorateFrame(frame Frame) string {
	text := frame.Text
	if !r.working || text == "" {
		return text
	}
	switch frame.ActivityKind {
	case "thinking":
		if glyph := ThinkingFrame(r.spinner); glyph != "" {
			return glyph + " " + text
		}
	case "waiting":
		if glyph := WaitingFrame(r.spinner); glyph != "" {
			return glyph + " " + text
		}
	case "streaming":
		if glyph := StreamingFrame(r.spinner); glyph != "" {
			return glyph + " " + text
		}
	case "compacting":
		if glyph := CompactingFrame(r.spinner); glyph != "" {
			return glyph + " " + text
		}
	case "shell":
		if glyph := ShellFrame(r.spinner); glyph != "" {
			return glyph + " " + text
		}
	case "tool":
		// Tool frames already carry their semantic icon from Build.
		return text
	}
	if glyph := SpinnerFrame(r.spinner); glyph != "" {
		return glyph + " " + text
	}
	return text
}

// Next advances to the next rotation slot and returns its title text (or "").
// Callers should call Next on the rotation tick, not on every hook event.
func (r *Rotator) Next(frames []Frame, now time.Time) string {
	return r.step(frames, now, true)
}

// Peek renders the current slot (or an active notice/announcement) without
// advancing the rotation index. Event-driven refreshes use Peek so a burst of
// hook events cannot skip frames or flash multiple frames within milliseconds.
func (r *Rotator) Peek(frames []Frame, now time.Time) string {
	return r.step(frames, now, false)
}

func (r *Rotator) step(frames []Frame, now time.Time, advance bool) string {
	if r == nil {
		return ""
	}
	// Persistent questions/failures outrank transient route announcements.
	attention := false
	for _, frame := range frames {
		attention = attention || (frame.Attention && strings.TrimSpace(frame.Text) != "")
	}
	if attention {
		eligible := selectFrames(frames)
		if len(eligible) == 0 {
			return ""
		}
		index := r.index % len(eligible)
		if advance {
			r.index++
		}
		return r.decorateFrame(eligible[index])
	}
	if r.noticeAttention && r.notice != "" && now.Before(r.noticeUntil) {
		return r.notice
	}
	if !advance {
		// Pure view for event refreshes: never advance announcement counters,
		// never clear expired notices in place, never touch the carousel index.
		if title := r.announcementPeek(now); title != "" {
			return title
		}
		if strings.TrimSpace(r.notice) != "" && now.Before(r.noticeUntil) {
			return r.notice
		}
		eligiblePure := selectFrames(frames)
		if len(eligiblePure) == 0 {
			return ""
		}
		return r.decorateFrame(eligiblePure[r.index%len(eligiblePure)])
	}
	if title := r.announcementFrame(now); title != "" {
		return title
	}
	if strings.TrimSpace(r.notice) != "" {
		if now.Before(r.noticeUntil) {
			return r.notice
		}
		r.notice = ""
	}
	eligible := selectFrames(frames)
	if len(eligible) == 0 {
		return ""
	}
	index := r.index % len(eligible)
	if advance {
		r.index++
	}
	return r.decorateFrame(eligible[index])
}
