package tmuxstatus

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/terminaltitle"
)

// Data carries the read-only facts available to one statusline tick.
type Data struct {
	Provider         string // launch provider or harness id
	ProviderLabel    string // human-readable label
	Harness          string // external harness id when launched as a harness
	AccountProvider  string // owning provider of the bound/routed account
	CLIID            string // pinned numeric account id ("" when pool/unresolved)
	RouteCLIID       string // gateway routed numeric account id when observed
	AccountRef       string
	Gateway          bool
	NativeID         string
	SessionTitle     string
	Project          string
	CWD              string
	Model            string
	TurnState        string
	Activity         string
	ActivityKind     string
	Frame            int // 120ms animation frame index shared with the title glyph families
	SubagentsRunning int
	Question         string
	ErrorMessage     string
	RetryAttempt     int
	RetryMax         int
	ContextPct       *float64
	Tokens           int64
	UsageLabel       string
	UsageRemain      *float64
	Plan             string
	CreatedAt        time.Time
	Now              time.Time
	TmuxSession      string
	TmuxSocket       string
	AttachedClients  int
}

func (d Data) now() time.Time {
	if !d.Now.IsZero() {
		return d.Now
	}
	return time.Now()
}

// EffectiveCLIID resolves the numeric account id for provider#cliID display.
func (d Data) EffectiveCLIID() string {
	if id := strings.TrimSpace(d.CLIID); id != "" {
		return id
	}
	if id := strings.TrimSpace(d.RouteCLIID); id != "" {
		return id
	}
	return "pool"
}

// ShortSessionID returns 8 discriminating trailing alphanumerics of the native
// session id. UUIDv7's leading 8 hex digits are the high bits of the millisecond
// timestamp and stay identical for IDs minted within ~65s (e.g. /clear or /new),
// so the random tail identifies the session visibly on screen.
func (d Data) ShortSessionID() string {
	chars := make([]rune, 0, len(d.NativeID))
	for _, r := range d.NativeID {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			chars = append(chars, r)
		}
	}
	if len(chars) == 0 {
		return "…"
	}
	if len(chars) <= 8 {
		return string(chars)
	}
	return string(chars[len(chars)-8:])
}

// DisplayTitle prefers a real session title and falls back to the project name.
func (d Data) DisplayTitle() string {
	if t := strings.TrimSpace(d.SessionTitle); t != "" {
		return TruncateWidth(t, 56)
	}
	project := strings.TrimSpace(d.Project)
	if project == "" && strings.TrimSpace(d.CWD) != "" {
		project = filepath.Base(filepath.Clean(d.CWD))
	}
	if project != "" {
		return TruncateWidth(project, 56)
	}
	return "session"
}

// visibleActivity returns the activity text only when the title contract lets
// it replace attention frames.
func (d Data) visibleActivity() string {
	text := strings.TrimSpace(d.Activity)
	if !terminaltitle.ActivityVisible(d.Question, d.TurnState, text) {
		return ""
	}
	return text
}

// ActivityDisplay renders the shared animated activity segment for this frame.
func (d Data) ActivityDisplay() string {
	activity := d.visibleActivity()
	if activity == "" {
		return ""
	}
	return terminaltitle.ActivityFrame(d.ActivityKind, activity, d.Frame)
}

// DonePrefix mirrors the persistent completion checkmark used by title frames.
func (d Data) DonePrefix() string {
	return terminaltitle.DonePrefix(d.Question, d.TurnState, strings.TrimSpace(d.Activity), d.SubagentsRunning, d.RetryAttempt)
}

// Working reports whether the session should animate a busy spinner, matching
// terminaltitle.Working.
func (d Data) Working() bool {
	return terminaltitle.WorkingFields(d.Question, d.TurnState, strings.TrimSpace(d.Activity), d.SubagentsRunning)
}

// Animating reports whether re-rendering at the 120ms animation cadence can
// change the statusline (activity glyph or the default busy spinner).
func (d Data) Animating() bool {
	if activity := d.visibleActivity(); activity != "" {
		return terminaltitle.ActivityAnimates(d.ActivityKind, activity)
	}
	return d.Working()
}

// StatusTitle decorates the session title with the same completion checkmark
// or default busy spinner the terminal title adds to its frames.
func (d Data) StatusTitle() string {
	title := d.DisplayTitle()
	if prefix := d.DonePrefix(); prefix != "" {
		return prefix + title
	}
	if d.visibleActivity() == "" && d.Working() {
		if glyph := terminaltitle.SpinnerFrame(d.Frame); glyph != "" {
			return glyph + " " + title
		}
	}
	return title
}

// Badge returns an attention banner when the session needs the user.
// kind: "ask" | "error" | "closed" | "".
func (d Data) Badge() (string, string) {
	if q := strings.TrimSpace(d.Question); q != "" {
		return "? " + TruncateWidth(q, 28), "ask"
	}
	switch strings.ToLower(strings.TrimSpace(d.TurnState)) {
	case "waiting":
		return "? 等待回答", "ask"
	case "failed":
		if msg := strings.TrimSpace(d.ErrorMessage); msg != "" {
			return "⚠ " + TruncateWidth(msg, 28), "error"
		}
		return "⚠ 失败", "error"
	case "interrupted":
		return "⚠ 已中断", "error"
	case "closed":
		return "■ 会话已结束", "closed"
	}
	if d.RetryAttempt > 0 {
		if d.RetryMax >= d.RetryAttempt {
			return fmt.Sprintf("↻ retry %d/%d", d.RetryAttempt, d.RetryMax), "ask"
		}
		return fmt.Sprintf("↻ retry %d", d.RetryAttempt), "ask"
	}
	return "", ""
}

func (d Data) contextPctText() string {
	if d.ContextPct == nil {
		return ""
	}
	return fmt.Sprintf("%.0f%%", *d.ContextPct)
}

func (d Data) tokensText() string {
	if d.Tokens <= 0 {
		return ""
	}
	if d.Tokens >= 1000000 {
		return fmt.Sprintf("%.1fM", float64(d.Tokens)/1000000)
	}
	if d.Tokens >= 1000 {
		return fmt.Sprintf("%.1fk", float64(d.Tokens)/1000)
	}
	return fmt.Sprintf("%d", d.Tokens)
}

func (d Data) usageText() string {
	if d.UsageRemain == nil {
		return ""
	}
	pct := *d.UsageRemain
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	val := fmt.Sprintf("%.0f%%", pct)
	label := strings.TrimSpace(d.UsageLabel)
	if label == "" {
		return val
	}
	return label + " " + val
}

func (d Data) durationText() string {
	if d.CreatedAt.IsZero() {
		return ""
	}
	elapsed := d.now().Sub(d.CreatedAt)
	if elapsed < 0 {
		elapsed = 0
	}
	mins := int(elapsed.Minutes())
	if mins < 1 {
		return "<1m"
	}
	if mins < 60 {
		return fmt.Sprintf("%dm", mins)
	}
	return fmt.Sprintf("%dh%02dm", mins/60, mins%60)
}

func (d Data) timeText() string {
	return d.now().Format("15:04")
}

// StatusStyle is the session-local tmux status-style option value.
func StatusStyle(cfg Config) string {
	if cfg.Theme == ThemePlain {
		return "bg=default,fg=default"
	}
	return "bg=#181825,fg=#cdd6f4"
}

func paint(cfg Config, color string, bold bool, text string) string {
	if text == "" {
		return ""
	}
	escaped := escapeTmuxText(text)
	if cfg.Theme == ThemePlain || color == "" {
		return escaped
	}
	if bold {
		return "#[default]#[fg=" + color + ",bold]" + escaped
	}
	return "#[default]#[fg=" + color + "]" + escaped
}

func sepSpan(cfg Config) string {
	if cfg.Theme == ThemePlain {
		return " │ "
	}
	return "#[default]#[fg=#45475a] │ "
}

func joinSegments(cfg Config, segments []string) string {
	nonEmpty := make([]string, 0, len(segments))
	for _, seg := range segments {
		if seg != "" {
			nonEmpty = append(nonEmpty, seg)
		}
	}
	return strings.Join(nonEmpty, sepSpan(cfg))
}

func renderDefaultLeft(cfg Config, d Data) string {
	parts := make([]string, 0, 4)
	hasPill := false
	if badge, kind := d.Badge(); badge != "" {
		hasPill = true
		if cfg.Theme == ThemePlain {
			parts = append(parts, "["+EscapeValue(badge)+"]")
		} else {
			bg := "#f9e2af"
			if kind == "error" {
				bg = "#f38ba8"
			} else if kind == "closed" {
				bg = "#a6adc8"
			}
			parts = append(parts, "#[fg=#1e1e2e,bg="+bg+",bold] "+EscapeValue(badge)+" #[default]")
		}
	}
	provider := strings.TrimSpace(d.Provider)
	if strings.TrimSpace(d.Harness) == "" {
		if ap := strings.TrimSpace(d.AccountProvider); ap != "" {
			provider = ap
		}
	}
	if provider == "" {
		provider = "aih"
	}
	providerSeg := paint(cfg, "#89b4fa", true, provider) + paint(cfg, "#f9e2af", true, "#"+d.EffectiveCLIID())
	parts = append(parts, providerSeg)
	parts = append(parts, paint(cfg, "#7f849c", false, "sid ")+paint(cfg, "#cdd6f4", false, d.ShortSessionID()))
	if activity := d.ActivityDisplay(); activity != "" {
		parts = append(parts, paint(cfg, "#fab387", false, TruncateWidth(activity, 50)))
	}
	if d.SubagentsRunning > 0 {
		label := TruncateWidth(terminaltitle.SubagentRunningLabel(d.SubagentsRunning), 30)
		parts = append(parts, paint(cfg, "#f9e2af", false, label))
	}
	parts = append(parts, paint(cfg, "#a6e3a1", false, d.StatusTitle()))

	out := joinSegments(cfg, parts)
	if cfg.Theme != ThemePlain {
		if hasPill {
			return "#[default]" + out + "#[default]"
		}
		out = "#[default] " + out + "#[default]"
	}
	return out
}

func renderDefaultRight(cfg Config, d Data) string {
	parts := make([]string, 0, 4)
	if model := TruncateWidth(strings.TrimSpace(d.Model), 28); model != "" {
		parts = append(parts, paint(cfg, "#cba6f7", false, model))
	}
	if d.ContextPct != nil {
		pct := *d.ContextPct
		colour := "#89dceb"
		if pct >= 95 {
			colour = "#f38ba8"
		} else if pct >= 80 {
			colour = "#fab387"
		}
		parts = append(parts, paint(cfg, colour, false, "ctx "+d.contextPctText()))
	} else if tk := d.tokensText(); tk != "" {
		parts = append(parts, paint(cfg, "#89dceb", false, tk+" tok"))
	}
	if u := d.usageText(); u != "" {
		colour := "#a6e3a1"
		if d.UsageRemain != nil {
			if *d.UsageRemain <= 20 {
				colour = "#f38ba8"
			} else if *d.UsageRemain <= 50 {
				colour = "#fab387"
			}
		}
		parts = append(parts, paint(cfg, colour, false, u))
	}
	parts = append(parts, paint(cfg, "#a6adc8", false, d.timeText()))

	out := joinSegments(cfg, parts)
	if cfg.Theme != ThemePlain {
		out = "#[default] " + out + " #[default]"
	}
	return out
}

var templateFieldPattern = regexp.MustCompile("\\{([a-z0-9_]+)\\}")

func templateValues(d Data) map[string]string {
	providerLabel := strings.TrimSpace(d.ProviderLabel)
	if providerLabel == "" {
		providerLabel = d.Provider
	}
	badge, _ := d.Badge()
	gateway := "false"
	if d.Gateway {
		gateway = "true"
	}
	return map[string]string{
		"provider":         d.Provider,
		"provider_label":   providerLabel,
		"cli_id":           d.EffectiveCLIID(),
		"account_id":       d.EffectiveCLIID(),
		"account_ref":      d.AccountRef,
		"account_provider": d.AccountProvider,
		"plan":             d.Plan,
		"session_id":       d.NativeID,
		"native_id":        d.NativeID,
		"session_id_short": d.ShortSessionID(),
		"session_title":    d.DisplayTitle(),
		"title":            d.StatusTitle(),
		"project":          d.Project,
		"cwd":              d.CWD,
		"model":            d.Model,
		"context_pct":      d.contextPctText(),
		"tokens":           d.tokensText(),
		"usage":            d.usageText(),
		"state":            d.TurnState,
		"turn_state":       d.TurnState,
		"activity":         d.ActivityDisplay(),
		"state_badge":      badge,
		"question":         d.Question,
		"duration":         d.durationText(),
		"time":             d.timeText(),
		"gateway":          gateway,
		"tmux_session":     d.TmuxSession,
		"tmux_socket":      d.TmuxSocket,
	}
}

func renderTemplate(cfg Config, tmpl string, d Data) string {
	// Convert template's own ANSI/styles and escape its literal '#' first.
	base := ToTmux(tmpl)
	values := templateValues(d)
	return templateFieldPattern.ReplaceAllStringFunc(base, func(match string) string {
		name := match[1 : len(match)-1]
		if val, ok := values[name]; ok {
			// Values are escaped AFTER template formatting and never re-expanded.
			return EscapeValue(val)
		}
		return match
	})
}

// Render produces final tmux-safe strings for status-left and status-right.
// In command mode pass commandLeft/commandRight from RunCommand (empty values
// fall back to template/default).
func Render(cfg Config, d Data, commandLeft, commandRight string, commandFailed bool) (string, string) {
	defLeft := renderDefaultLeft(cfg, d)
	defRight := renderDefaultRight(cfg, d)

	resolveDefaultOrTemplate := func(custom, fallback string) string {
		if strings.TrimSpace(custom) != "" {
			return renderTemplate(cfg, custom, d)
		}
		return fallback
	}

	if cfg.Type == TypeCommand && strings.TrimSpace(cfg.Command) != "" {
		left := commandLeft
		if strings.TrimSpace(left) == "" {
			left = resolveDefaultOrTemplate(cfg.Left, defLeft)
		}
		right := commandRight
		if strings.TrimSpace(right) == "" {
			right = resolveDefaultOrTemplate(cfg.Right, defRight)
		}
		if commandFailed {
			right = joinSegments(cfg, []string{right, paint(cfg, "#f38ba8", true, "statusline ⚠")})
		}
		return left, right
	}

	return resolveDefaultOrTemplate(cfg.Left, defLeft), resolveDefaultOrTemplate(cfg.Right, defRight)
}
