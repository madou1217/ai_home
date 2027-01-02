// Package terminaltitle composes the terminal title frames used by both the
// WebUI native terminal and foreground provider CLI sessions.
//
// The frame order is also the rotation order. Sources stay provider-agnostic:
// callers supply facts (label, identity, usage, route, session state) and this
// package only decides how a fact becomes a title frame.
package terminaltitle

import (
	"fmt"
	"strings"
	"unicode"
)

const (
	// MaxFrameRunes keeps one frame readable in a tab title.
	MaxFrameRunes = 140
	// SessionLabelRunes is the older session-name budget: a name is a segment,
	// not the whole sentence.
	SessionLabelRunes = 60
)

// UsageFrame is one quota window (for example 5h / 7days).
type UsageFrame struct {
	Label        string
	RemainingPct *float64
	ResetIn      string
}

// Context carries every fact a frame may use. Empty fields simply produce no
// frame; no caller branch is needed per provider.
type Context struct {
	Provider      string
	ProviderLabel string
	AccountID     string
	Model         string
	SessionLabel  string

	Usage []UsageFrame

	AccountEmail        string
	AccountPlan         string
	ShowAccountIdentity bool

	RouteAccountID string
	RouteModel     string

	// Session state facts written by provider hooks.
	SubagentsRunning int
	Question         string
	TurnState        string
	ErrorMessage     string
	RetryAttempt     int
	RetryMax         int
	ContextPct       *float64
	Tokens           int64

	// Activity is the provider's current in-turn activity derived from the
	// transcript tail (for example a Codex reasoning summary or the Claude
	// tool call in flight).
	Activity     string
	ActivityKind string
}

// Frame is one complete title text. Attention frames pin the title instead of
// waiting for a rotation slot (a pending question or a failure must stay
// visible).
type Frame struct {
	Text         string
	Attention    bool
	ActivityKind string
}

// Build returns frames in rotation order. The order mirrors the historical
// contract: session → identity → route → usage → account → interaction.
func Build(ctx Context) []Frame {
	frames := make([]Frame, 0, 10)
	question := strings.TrimSpace(ctx.Question)
	turnState := strings.ToLower(strings.TrimSpace(ctx.TurnState))
	activity := strings.TrimSpace(ctx.Activity)
	// A completed turn keeps a success checkmark in front of every regular
	// frame while the carousel keeps rotating, until the next trigger.
	donePrefix := DonePrefix(question, turnState, activity, ctx.SubagentsRunning, ctx.RetryAttempt)
	addWithKind := func(text string, attention bool, activityKind string) {
		text = Clean(text, MaxFrameRunes)
		if text == "" {
			return
		}
		if donePrefix != "" {
			text = Clean(donePrefix+text, MaxFrameRunes)
		}
		frames = append(frames, Frame{Text: text, Attention: attention, ActivityKind: activityKind})
	}
	add := func(text string, attention bool) {
		addWithKind(text, attention, "")
	}

	add(Clean(ctx.SessionLabel, SessionLabelRunes), false)
	if ctx.SubagentsRunning > 0 {
		add(SubagentRunningLabel(ctx.SubagentsRunning), false)
	}
	// While the provider is working, pin the current activity in the title so
	// it stays visible instead of waiting for a rotation slot. Pending
	// questions and failures keep priority and suppress it.
	if ActivityVisible(question, turnState, activity) {
		visualKind := ActivityVisualKind(ctx.ActivityKind, activity)
		text := ActivityText(visualKind, activity)
		addWithKind(text, true, visualKind)
	}

	provider := strings.TrimSpace(ctx.ProviderLabel)
	if provider == "" {
		provider = strings.TrimSpace(ctx.Provider)
	}
	accountID := strings.TrimSpace(ctx.AccountID)
	model := strings.TrimSpace(ctx.Model)
	head := provider
	if accountID != "" {
		head = strings.TrimSpace(head + ":" + accountID)
	}
	body := head
	if model != "" {
		body = strings.TrimSpace(body + ":" + model)
	}
	add(body, false)

	if routeAccount := strings.TrimSpace(ctx.RouteAccountID); routeAccount != "" || strings.TrimSpace(ctx.RouteModel) != "" {
		route := ""
		if routeAccount != "" {
			route = "→" + routeAccount
		}
		if routeModel := strings.TrimSpace(ctx.RouteModel); routeModel != "" {
			route = strings.TrimSpace(route + ":" + routeModel)
		}
		add(route, false)
	}

	for _, entry := range ctx.Usage {
		add(formatUsageFrame(entry), false)
	}

	if ctx.ShowAccountIdentity {
		email := strings.TrimSpace(ctx.AccountEmail)
		plan := strings.TrimSpace(ctx.AccountPlan)
		add(strings.TrimSpace(email+" "+plan), false)
	}

	if question != "" {
		add("? "+question, true)
	} else if turnState == "waiting" {
		// The provider is blocked on the user but the hook did not carry the
		// question text: keep the attention signal instead of rotating away.
		add("? 等待回答", true)
	}
	if ctx.RetryAttempt > 0 {
		retry := fmt.Sprintf("↻ retry %d", ctx.RetryAttempt)
		if ctx.RetryMax >= ctx.RetryAttempt {
			retry = fmt.Sprintf("↻ retry %d/%d", ctx.RetryAttempt, ctx.RetryMax)
		}
		add(retry, false)
	}
	switch turnState {
	case "interrupted":
		add("⚠ interrupted", true)
	case "failed":
		message := strings.TrimSpace(ctx.ErrorMessage)
		if message == "" {
			add("⚠ error", true)
		} else {
			add("⚠ "+message, true)
		}
	case "closed":
		add("■ 会话已结束", true)
	}
	if ctx.ContextPct != nil {
		add(fmt.Sprintf("context %.0f%%", *ctx.ContextPct), false)
	}
	if ctx.Tokens > 0 {
		add(fmt.Sprintf("%d tokens", ctx.Tokens), false)
	}
	return frames
}

// ActivityVisible reports whether an in-flight activity replaces regular frames
// instead of an attention state (question, waiting, failure, interruption or a
// closed session) taking priority.
func ActivityVisible(question, turnState, activity string) bool {
	if strings.TrimSpace(activity) == "" || strings.TrimSpace(question) != "" {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(turnState)) {
	case "waiting", "failed", "interrupted", "closed":
		return false
	}
	return true
}

// DonePrefix returns the persistent completion checkmark prefix for a turn that
// finished with no pending question, activity, subagent or retry signal.
func DonePrefix(question, turnState, activity string, subagentsRunning, retryAttempt int) string {
	if strings.ToLower(strings.TrimSpace(turnState)) == "completed" &&
		strings.TrimSpace(question) == "" && strings.TrimSpace(activity) == "" &&
		subagentsRunning == 0 && retryAttempt == 0 {
		return "✓ "
	}
	return ""
}

// SubagentRunningLabel is the shared label used for both the carousel frame
// and the immediate hook notice while child agents are still running.
func SubagentRunningLabel(count int) string {
	if count <= 1 {
		return subagentNoticePrefix + " ×1"
	}
	return fmt.Sprintf("%s ×%d", subagentNoticePrefix, count)
}

func formatUsageFrame(entry UsageFrame) string {
	label := strings.TrimSpace(entry.Label)
	head := label
	if entry.RemainingPct != nil {
		pct := *entry.RemainingPct
		if pct < 0 {
			pct = 0
		}
		if pct > 100 {
			pct = 100
		}
		value := fmt.Sprintf("%.0f%%", pct)
		if label == "" {
			head = value
		} else {
			head = label + ":" + value
		}
	}
	reset := strings.TrimSpace(entry.ResetIn)
	if reset != "" {
		head = strings.TrimSpace(head + " 重置 " + reset)
	}
	return head
}

// Select applies the attention contract: when any attention frame exists, only
// those frames are eligible for display.
func Select(frames []Frame) []string {
	selected := selectFrames(frames)
	out := make([]string, 0, len(selected))
	for _, frame := range selected {
		out = append(out, frame.Text)
	}
	return out
}

func selectFrames(frames []Frame) []Frame {
	if len(frames) == 0 {
		return nil
	}
	attention := make([]Frame, 0, len(frames))
	all := make([]Frame, 0, len(frames))
	for _, frame := range frames {
		frame.Text = strings.TrimSpace(frame.Text)
		if frame.Text == "" {
			continue
		}
		all = append(all, frame)
		if frame.Attention {
			attention = append(attention, frame)
		}
	}
	if len(attention) > 0 {
		return attention
	}
	return all
}

// Clean removes control characters (including ESC) and bounds the text. A
// title is written with an OSC sequence, so an embedded BEL/ESC must never
// survive.
func Clean(value string, maxRunes int) string {
	out := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == 0x1b {
			return -1
		}
		return r
	}, value)
	text := strings.Join(strings.Fields(out), " ")
	if text == "" {
		return ""
	}
	if maxRunes <= 0 {
		maxRunes = MaxFrameRunes
	}
	runes := []rune(text)
	if len(runes) > maxRunes {
		runes = runes[:maxRunes]
	}
	return string(runes)
}
