package sessionread

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"
)

// Activity describes what a provider CLI session is doing right now, derived
// from the tail of its native transcript. Codex publishes reasoning summaries
// ("**Awaiting check results**") plus task_started/task_complete; Claude
// publishes call-started/api-request/tool_result records. This is read-only
// presentation data for terminal titles and statuslines.
type Activity struct {
	Active bool
	Kind   string // "tool" | "reasoning" | "thinking" | "waiting" | "streaming" | "compacting"
	Text   string
	Since  time.Time

	// TerminalState/TerminalAt capture an explicit transcript turn boundary
	// (Codex task_complete / turn_aborted). When a hook misses the matching
	// Stop/StopFailure event the state snapshot can stay "working" forever;
	// callers reconcile it only if this boundary is newer than the snapshot.
	TerminalState string // "completed" | "failed" | "interrupted"
	TerminalAt    time.Time
	TerminalError string
}

const (
	activityTailBytes      = 512 << 10
	activityTailRetryBytes = 2 << 20
	activityTextLimit      = 96
)

// ReadActivity reads the current in-turn activity for one native session.
// Providers with a known transcript tail format (Claude, Codex, AGY and the
// CodeBuddy family) return a value; everything else stays empty.
func ReadActivity(ctx context.Context, opts Options, provider, sessionID, projectDirName string) Activity {
	norm := NormalizeProvider(provider)
	if norm != "claude" && norm != "codex" && norm != "agy" && !IsCodebuddyFamilyProvider(norm) {
		return Activity{}
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" || ValidateSessionRef(norm, sid, projectDirName) != nil {
		return Activity{}
	}
	if norm == "agy" {
		if activity := readAgyLiveActivity(ctx, opts, sid); activity.Active {
			return activity
		}
	}
	path := ResolveSessionFilePath(ctx, opts, norm, sid, projectDirName)
	if path == "" {
		return Activity{}
	}
	activity := readActivityFile(norm, path)
	if IsCodebuddyFamilyProvider(norm) {
		return mergeCodebuddyLiveState(ctx, opts, norm, sid, activity)
	}
	return activity
}

// WorkingFallbackActivity fills the gap for transcripts that only record
// completed steps (CodeBuddy before its first record lands): while the
// provider hook state reports a working turn there is no transcript activity
// to show yet, so surface a generic thinking frame anchored at since. AGY is
// deliberately excluded: its live step text comes from the conversation DB,
// and a generic placeholder must not replace it.
// TerminalTurnState applies an explicit transcript turn boundary to a hook
// turn state. It only overrides a stale "working" snapshot and only when the
// terminal record is at least as new as the current turn's start, so a freshly
// started turn cannot be cleared by an older task_complete in the transcript
// while late render-only hook traffic (tool ticks, subagent activity) cannot
// keep an ended turn spinning. The returned error message is non-empty for
// failed/interrupted turns.
func TerminalTurnState(turnState string, turnStartedAt int64, activity Activity) (string, string) {
	if !strings.EqualFold(strings.TrimSpace(turnState), "working") {
		return turnState, ""
	}
	terminal := strings.ToLower(strings.TrimSpace(activity.TerminalState))
	if terminal == "" || activity.TerminalAt.IsZero() {
		return turnState, ""
	}
	if turnStartedAt > 0 && activity.TerminalAt.UnixMilli() < turnStartedAt {
		return turnState, ""
	}
	switch terminal {
	case "completed":
		return "completed", ""
	case "failed":
		return "failed", strings.TrimSpace(activity.TerminalError)
	case "interrupted":
		return "interrupted", "interrupted"
	default:
		return turnState, ""
	}
}

// StaleWorkingTTL 是 hook 快照没有任何后续事件且没有任何 transcript 活动时，
// 仍允许其被视为 working 的最长时间。Codex 的内部记忆/辅助线程失败退出时不会发
// Stop hook，也不落普通 rollout 文件，若不设上限会让 ⠋ 永久留在状态栏。
const StaleWorkingTTL = 30 * time.Minute

// ReconcileStaleWorking 把超过 StaleWorkingTTL 完全无活动证据的 working 快照收敛为 interrupted。
// 有活跃 transcript 活动（activity.Active 或 TerminalState）或最近仍有 hook 事件的会话不受影响。
func ReconcileStaleWorking(turnState string, lastEventAt int64, activity Activity, now time.Time) string {
	if !strings.EqualFold(strings.TrimSpace(turnState), "working") {
		return turnState
	}
	if activity.Active || strings.TrimSpace(activity.TerminalState) != "" || lastEventAt <= 0 {
		return turnState
	}
	if now.Sub(time.UnixMilli(lastEventAt)) > StaleWorkingTTL {
		return "interrupted"
	}
	return turnState
}

func WorkingFallbackActivity(provider, turnState string, since time.Time) Activity {
	if !strings.EqualFold(strings.TrimSpace(turnState), "working") {
		return Activity{}
	}
	if !IsCodebuddyFamilyProvider(NormalizeProvider(provider)) {
		return Activity{}
	}
	return Activity{Active: true, Kind: "thinking", Text: "思考中", Since: since}
}

func readActivityFile(provider, path string) Activity {
	for _, window := range []int64{activityTailBytes, activityTailRetryBytes} {
		lines, err := activityTailLines(path, window)
		if err != nil || len(lines) == 0 {
			return Activity{}
		}
		if activity, decided := scanActivityLines(provider, lines); decided {
			return activity
		}
	}
	return Activity{}
}

func activityTailLines(path string, maxBytes int64) ([][]byte, error) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 {
		return nil, err
	}
	raw, err := readFileTail(path, maxBytes)
	if err != nil {
		return nil, err
	}
	lines := bytes.Split(raw, []byte{'\n'})
	if info.Size() > maxBytes && len(lines) > 1 {
		// Drop the partial first line when the window starts mid-record.
		lines = lines[1:]
	}
	out := make([][]byte, 0, len(lines))
	for _, line := range lines {
		if trimmed := bytes.TrimSpace(line); len(trimmed) > 0 {
			out = append(out, trimmed)
		}
	}
	return out, nil
}

type activityRecord struct {
	Type        string          `json:"type"`
	Subtype     string          `json:"subtype"`
	Timestamp   string          `json:"timestamp"`
	IsMeta      bool            `json:"isMeta"`
	IsSidechain bool            `json:"isSidechain"`
	ToolUseID   string          `json:"toolUseId"`
	Name        string          `json:"name"`
	Input       json.RawMessage `json:"input"`
	Message     json.RawMessage `json:"message"`
	Payload     json.RawMessage `json:"payload"`
}

type activityClaudeBlock struct {
	Type      string          `json:"type"`
	ID        string          `json:"id"`
	ToolUseID string          `json:"tool_use_id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	Text      string          `json:"text"`
}

func scanActivityLines(provider string, lines [][]byte) (Activity, bool) {
	switch {
	case provider == "claude":
		return scanClaudeActivity(lines)
	case provider == "agy":
		return scanAgyActivity(lines)
	case IsCodebuddyFamilyProvider(provider):
		return scanCodebuddyActivity(lines)
	default:
		return scanCodexActivity(lines)
	}
}

func scanClaudeActivity(lines [][]byte) (Activity, bool) {
	completedTools := map[string]bool{}
	seenAssistantAfter := false
	sawAssistant := false
	for i := len(lines) - 1; i >= 0; i-- {
		var record activityRecord
		if json.Unmarshal(lines[i], &record) != nil {
			continue
		}
		switch record.Type {
		case "system":
			switch record.Subtype {
			case "turn_duration", "stop_hook_summary":
				return Activity{}, true
			}
		case "call-started":
			id := strings.TrimSpace(record.ToolUseID)
			if id == "" || completedTools[id] {
				continue
			}
			return claudeToolActivity(record.Name, record.Input, activityTimestamp(record.Timestamp)), true
		case "user":
			if record.IsMeta || record.IsSidechain {
				continue
			}
			ids, isPrompt := claudeUserRecord(record.Message)
			for _, id := range ids {
				completedTools[id] = true
			}
			if len(ids) > 0 || !isPrompt {
				continue
			}
			if sawAssistant {
				// The assistant already replied after this prompt: the turn is over.
				return Activity{}, true
			}
			return Activity{Active: true, Kind: "thinking", Text: "思考中", Since: activityTimestamp(record.Timestamp)}, true
		case "api-request":
			if !seenAssistantAfter {
				return Activity{Active: true, Kind: "thinking", Text: "思考中", Since: activityTimestamp(record.Timestamp)}, true
			}
			seenAssistantAfter = false
		case "assistant":
			seenAssistantAfter = true
			sawAssistant = true
			for _, block := range claudeBlocks(record.Message) {
				if block.Type != "tool_use" {
					continue
				}
				id := strings.TrimSpace(block.ID)
				if id != "" && completedTools[id] {
					continue
				}
				return claudeToolActivity(block.Name, block.Input, activityTimestamp(record.Timestamp)), true
			}
		}
	}
	return Activity{}, false
}

func claudeUserRecord(message json.RawMessage) ([]string, bool) {
	content, ok := claudeMessageContent(message)
	if !ok || len(content) == 0 {
		return nil, false
	}
	var text string
	if json.Unmarshal(content, &text) == nil {
		return nil, strings.TrimSpace(text) != ""
	}
	var blocks []activityClaudeBlock
	if json.Unmarshal(content, &blocks) != nil {
		return nil, false
	}
	ids := make([]string, 0, 2)
	isPrompt := false
	for _, block := range blocks {
		switch block.Type {
		case "tool_result":
			if id := strings.TrimSpace(block.ToolUseID); id != "" {
				ids = append(ids, id)
			}
		case "text":
			if strings.TrimSpace(block.Text) != "" {
				isPrompt = true
			}
		}
	}
	return ids, isPrompt
}

func claudeBlocks(message json.RawMessage) []activityClaudeBlock {
	content, ok := claudeMessageContent(message)
	if !ok || len(content) == 0 {
		return nil
	}
	var blocks []activityClaudeBlock
	if json.Unmarshal(content, &blocks) != nil {
		return nil
	}
	return blocks
}

func claudeMessageContent(message json.RawMessage) (json.RawMessage, bool) {
	if len(message) == 0 {
		return nil, false
	}
	var envelope struct {
		Content json.RawMessage `json:"content"`
	}
	if json.Unmarshal(message, &envelope) != nil || len(envelope.Content) == 0 {
		return nil, false
	}
	return envelope.Content, true
}

func claudeToolActivity(name string, input json.RawMessage, since time.Time) Activity {
	return Activity{
		Active: true,
		Kind:   "tool",
		Text:   formatActivityTool(name, input, true),
		Since:  since,
	}
}

type agyActivityRecord struct {
	Type      string `json:"type"`
	Status    string `json:"status"`
	CreatedAt string `json:"created_at"`
	Content   string `json:"content"`
}

// scanAgyActivity inspects only the newest transcript record: AGY writes a
// record when a step finishes, so an earlier RUNNING entry (a background task
// that was later awaited) stays in the file forever and must not be mistaken
// for current work. While a model step is streaming there is no new record at
// all; callers cover that case with the hook-state fallback.
func scanAgyActivity(lines [][]byte) (Activity, bool) {
	for i := len(lines) - 1; i >= 0; i-- {
		var record agyActivityRecord
		if json.Unmarshal(lines[i], &record) != nil {
			continue
		}
		if !strings.EqualFold(strings.TrimSpace(record.Status), "RUNNING") {
			return Activity{}, true
		}
		return Activity{
			Active: true,
			Kind:   "tool",
			Text:   agyRunningTaskText(record.Content),
			Since:  activityTimestamp(record.CreatedAt),
		}, true
	}
	return Activity{}, false
}

func agyRunningTaskText(content string) string {
	text := "后台任务"
	for _, line := range strings.Split(content, "\n") {
		desc, ok := strings.CutPrefix(strings.TrimSpace(line), "Task Description:")
		if !ok {
			continue
		}
		if desc = strings.Join(strings.Fields(desc), " "); desc != "" {
			text = "后台任务 · " + desc
		}
		break
	}
	return truncateActivityText(text)
}

type codebuddyActivityRecord struct {
	Type         string          `json:"type"`
	Role         string          `json:"role"`
	Timestamp    json.RawMessage `json:"timestamp"`
	CallID       string          `json:"callId"`
	Name         string          `json:"name"`
	Arguments    json.RawMessage `json:"arguments"`
	RawContent   json.RawMessage `json:"rawContent"`
	Content      json.RawMessage `json:"content"`
	ProviderData json.RawMessage `json:"providerData"`
}

type codebuddyReasoningBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// codebuddyReasoningText extracts the model's thinking summary. CodeBuddy
// writes the reasoning text under rawContent[].type="reasoning_text" and
// leaves content empty, so the generic placeholder hides the real summary.
func codebuddyReasoningText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var blocks []codebuddyReasoningBlock
	if json.Unmarshal(raw, &blocks) != nil {
		return ""
	}
	for _, block := range blocks {
		if strings.TrimSpace(block.Type) != "reasoning_text" {
			continue
		}
		if text := collapseActivityText(block.Text); text != "" {
			return text
		}
	}
	return ""
}

func codebuddyMessageText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return strings.TrimSpace(text)
	}
	var blocks []struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &blocks) != nil {
		return ""
	}
	parts := make([]string, 0, len(blocks))
	for _, block := range blocks {
		if value := strings.TrimSpace(block.Text); value != "" {
			parts = append(parts, value)
		}
	}
	return strings.Join(parts, "\n")
}

// codebuddyLocalCommandUser reports whether a user message was generated by a
// local slash command (for example /resume or /model) rather than submitted to
// the model. CodeBuddy stores these in their own session transcript with
// providerData.skipRun=true and protocol wrapper text; they must not start a
// thinking activity.
func codebuddyLocalCommandUser(record codebuddyActivityRecord) bool {
	if len(record.ProviderData) > 0 {
		var providerData struct {
			SkipRun bool `json:"skipRun"`
		}
		if json.Unmarshal(record.ProviderData, &providerData) == nil && providerData.SkipRun {
			return true
		}
	}
	text := codebuddyMessageText(record.Content)
	if text == "" {
		return false
	}
	for _, prefix := range []string{"<local-command-stdout", "<local-command-stderr", "<local-command-caveat"} {
		if strings.HasPrefix(text, prefix) {
			return true
		}
	}
	return strings.HasPrefix(text, "<system-reminder") && strings.Contains(text, "command-caveat")
}

// scanCodebuddyActivity derives the in-turn activity from the CodeBuddy family
// JSONL: an unmatched function_call is a running tool, otherwise a turn that
// has not reached its turn-metrics/assistant message is waiting on the model.
func scanCodebuddyActivity(lines [][]byte) (Activity, bool) {
	completedCalls := map[string]bool{}
	latestAt := time.Time{}
	for i := len(lines) - 1; i >= 0; i-- {
		var record codebuddyActivityRecord
		if json.Unmarshal(lines[i], &record) != nil {
			continue
		}
		at := activityEpoch(record.Timestamp)
		if latestAt.IsZero() && !at.IsZero() {
			latestAt = at
		}
		switch record.Type {
		case "turn-metrics":
			return Activity{}, true
		case "message":
			switch strings.ToLower(strings.TrimSpace(record.Role)) {
			case "assistant":
				return Activity{}, true
			case "user":
				if codebuddyLocalCommandUser(record) {
					continue
				}
				return codebuddyThinkingActivity(latestAt, at), true
			}
		case "function_call":
			callID := strings.TrimSpace(record.CallID)
			if callID == "" || completedCalls[callID] {
				continue
			}
			name := strings.TrimSpace(record.Name)
			if name == "" {
				continue
			}
			return Activity{
				Active: true,
				Kind:   "tool",
				Text:   formatActivityTool(name, record.Arguments, true),
				Since:  at,
			}, true
		case "function_call_result":
			if callID := strings.TrimSpace(record.CallID); callID != "" {
				completedCalls[callID] = true
			}
		case "reasoning":
			if text := codebuddyReasoningText(record.RawContent); text != "" {
				activity := codebuddyThinkingActivity(latestAt, at)
				activity.Kind = "reasoning"
				activity.Text = text
				return activity, true
			}
			return codebuddyThinkingActivity(latestAt, at), true
		}
	}
	return Activity{}, false
}

func codebuddyThinkingActivity(latestAt, fallback time.Time) Activity {
	since := latestAt
	if since.IsZero() {
		since = fallback
	}
	return Activity{Active: true, Kind: "thinking", Text: "思考中", Since: since}
}

type codexActivityPayload struct {
	Type      string          `json:"type"`
	StartedAt json.RawMessage `json:"started_at"`
	Error     struct {
		Message string `json:"message"`
	} `json:"error"`
	Item struct {
		Type        string   `json:"type"`
		SummaryText []string `json:"summary_text"`
	} `json:"item"`
	Summary []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"summary"`
	Name      string          `json:"name"`
	CallID    string          `json:"call_id"`
	Arguments json.RawMessage `json:"arguments"`
	Input     json.RawMessage `json:"input"`
}

func scanCodexActivity(lines [][]byte) (Activity, bool) {
	completedCalls := map[string]bool{}
	summaryText := ""
	summaryKind := ""
	summarySince := time.Time{}
	toolName := ""
	toolDetail := ""
	toolSince := time.Time{}
	for i := len(lines) - 1; i >= 0; i-- {
		var record activityRecord
		if json.Unmarshal(lines[i], &record) != nil {
			continue
		}
		switch record.Type {
		case "event_msg":
			var payload codexActivityPayload
			if json.Unmarshal(record.Payload, &payload) != nil {
				continue
			}
			switch payload.Type {
			case "task_complete":
				terminal := Activity{
					TerminalState: "completed",
					TerminalAt:    activityTimestamp(record.Timestamp),
				}
				if message := strings.TrimSpace(payload.Error.Message); message != "" {
					terminal.TerminalState = "failed"
					terminal.TerminalError = message
				}
				return terminal, true
			case "turn_aborted":
				return Activity{
					TerminalState: "interrupted",
					TerminalAt:    activityTimestamp(record.Timestamp),
					TerminalError: "interrupted",
				}, true
			case "task_started":
				since := activityEpoch(payload.StartedAt)
				if since.IsZero() {
					since = activityTimestamp(record.Timestamp)
				}
				switch {
				case summaryText != "":
					return Activity{Active: true, Kind: summaryKind, Text: summaryText, Since: since}, true
				case toolName != "":
					text := toolName
					if toolDetail != "" {
						text = toolName + " · " + toolDetail
					}
					return Activity{Active: true, Kind: "tool", Text: truncateActivityText(text), Since: since}, true
				default:
					return Activity{Active: true, Kind: "thinking", Text: "思考中", Since: since}, true
				}
			case "item_completed":
				if strings.EqualFold(strings.TrimSpace(payload.Item.Type), "Reasoning") && summaryText == "" {
					if text := codexSummaryText(payload.Item.SummaryText); text != "" {
						summaryText, summaryKind = text, "reasoning"
						summarySince = activityTimestamp(record.Timestamp)
					}
				}
			}
		case "response_item":
			var payload codexActivityPayload
			if json.Unmarshal(record.Payload, &payload) != nil {
				continue
			}
			switch payload.Type {
			case "reasoning":
				if summaryText == "" {
					texts := make([]string, 0, len(payload.Summary))
					for _, item := range payload.Summary {
						texts = append(texts, item.Text)
					}
					if text := codexSummaryText(texts); text != "" {
						summaryText, summaryKind = text, "reasoning"
						summarySince = activityTimestamp(record.Timestamp)
					}
				}
			case "function_call", "custom_tool_call":
				callID := strings.TrimSpace(payload.CallID)
				if callID == "" || completedCalls[callID] || toolName != "" {
					continue
				}
				name := strings.TrimSpace(payload.Name)
				if name == "" {
					continue
				}
				raw := payload.Arguments
				if len(raw) == 0 || string(raw) == "null" {
					raw = payload.Input
				}
				toolName = name
				toolDetail = toolActivityDetail(name, raw, false)
				toolSince = activityTimestamp(record.Timestamp)
			case "function_call_output", "custom_tool_call_output":
				if callID := strings.TrimSpace(payload.CallID); callID != "" {
					completedCalls[callID] = true
				}
			}
		}
	}
	// The tail window may start mid-turn (long turns with large outputs): a
	// reasoning summary or running tool without a newer terminal marker means
	// the turn is still active.
	if summaryText != "" {
		return Activity{Active: true, Kind: summaryKind, Text: summaryText, Since: summarySince}, true
	}
	if toolName != "" {
		text := toolName
		if toolDetail != "" {
			text = toolName + " · " + toolDetail
		}
		return Activity{Active: true, Kind: "tool", Text: truncateActivityText(text), Since: toolSince}, true
	}
	return Activity{}, false
}

func codexSummaryText(items []string) string {
	for i := len(items) - 1; i >= 0; i-- {
		text := strings.TrimSpace(strings.ReplaceAll(items[i], "**", ""))
		text = strings.Join(strings.Fields(text), " ")
		if text != "" {
			return truncateActivityText(text)
		}
	}
	return ""
}

func formatActivityTool(name string, raw json.RawMessage, preferDescription bool) string {
	name = strings.TrimSpace(name)
	if name == "" {
		name = "tool"
	}
	detail := toolActivityDetail(name, raw, preferDescription)
	text := name
	if detail != "" {
		text = name + " · " + detail
	}
	return truncateActivityText(text)
}

func toolActivityDetail(name string, raw json.RawMessage, preferDescription bool) string {
	if isQuestionActivityTool(name) {
		return questionActivityDetail(raw)
	}
	return activityToolDetail(raw, preferDescription)
}

func isQuestionActivityTool(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "askuserquestion", "ask_user_question", "request_user_input", "requestuserinput",
		"ask_followup_question", "askfollowupquestion", "askquestion", "ask_question":
		return true
	}
	return false
}

type activityQuestion struct {
	Question string `json:"question"`
	Header   string `json:"header"`
	Label    string `json:"label"`
	Title    string `json:"title"`
	Text     string `json:"text"`
}

// questionActivityDetail extracts the user-facing prompt from
// AskUserQuestion/request_user_input style arguments. The payload can be a
// JSON object or a JSON-encoded string (Claude permission tool wrappers), and
// must never leak as raw JSON into the title.
func questionActivityDetail(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		trimmed := strings.TrimSpace(text)
		if !strings.HasPrefix(trimmed, "{") && !strings.HasPrefix(trimmed, "[") {
			return ""
		}
		raw = []byte(trimmed)
	}
	var payload struct {
		Question  string             `json:"question"`
		Header    string             `json:"header"`
		Questions []activityQuestion `json:"questions"`
	}
	prompts := make([]string, 0, 2)
	if json.Unmarshal(raw, &payload) == nil {
		for _, question := range payload.Questions {
			if prompt := firstActivityQuestionText(question.Question, question.Header, question.Label, question.Title, question.Text); prompt != "" {
				prompts = append(prompts, prompt)
			}
		}
		if len(prompts) == 0 {
			if prompt := firstActivityQuestionText(payload.Question, payload.Header); prompt != "" {
				prompts = append(prompts, prompt)
			}
		}
	} else {
		var questions []activityQuestion
		if json.Unmarshal(raw, &questions) == nil {
			for _, question := range questions {
				if prompt := firstActivityQuestionText(question.Question, question.Header, question.Label, question.Title, question.Text); prompt != "" {
					prompts = append(prompts, prompt)
				}
			}
		}
	}
	if len(prompts) == 0 {
		return ""
	}
	detail := prompts[0]
	if len(prompts) > 1 {
		detail += fmt.Sprintf(" (+%d)", len(prompts)-1)
	}
	return detail
}

func firstActivityQuestionText(values ...string) string {
	for _, value := range values {
		if text := strings.Join(strings.Fields(value), " "); text != "" {
			return text
		}
	}
	return ""
}

func activityToolDetail(raw json.RawMessage, preferDescription bool) string {
	if len(raw) == 0 {
		return ""
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		trimmed := strings.TrimSpace(text)
		if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
			if strings.HasPrefix(trimmed, "{") {
				if detail := activityToolDetail([]byte(trimmed), preferDescription); detail != "" {
					return detail
				}
			}
			// Structured arguments without a known display field must not dump
			// raw JSON into the activity label.
			return ""
		}
		return collapseActivityText(trimmed)
	}
	var input map[string]json.RawMessage
	if json.Unmarshal(raw, &input) != nil {
		return ""
	}
	keys := []string{"file_path", "filePath", "path", "notebook_path", "pattern", "query", "url", "cmd", "command", "description"}
	if preferDescription {
		keys = []string{"description", "file_path", "filePath", "path", "notebook_path", "pattern", "query", "url", "command", "cmd"}
	}
	for _, key := range keys {
		if value := activityDetailValue(input[key]); value != "" {
			return collapseActivityText(value)
		}
	}
	return ""
}

func activityDetailValue(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	var parts []string
	if json.Unmarshal(raw, &parts) == nil {
		return strings.Join(parts, " ")
	}
	return ""
}

func collapseActivityText(value string) string {
	return truncateActivityText(strings.Join(strings.Fields(value), " "))
}

func truncateActivityText(value string) string {
	value = strings.TrimSpace(value)
	runes := []rune(value)
	if len(runes) <= activityTextLimit {
		return value
	}
	return string(runes[:activityTextLimit]) + "…"
}

func activityTimestamp(raw string) time.Time {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}
	}
	if parsed, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return parsed
	}
	return time.Time{}
}

func activityEpoch(raw json.RawMessage) time.Time {
	if len(raw) == 0 {
		return time.Time{}
	}
	var number float64
	if json.Unmarshal(raw, &number) == nil && number > 0 {
		return epochToTime(number)
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		if parsed, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(text)); err == nil {
			return parsed
		}
		var parsedNumber float64
		if json.Unmarshal([]byte(strings.TrimSpace(text)), &parsedNumber) == nil && parsedNumber > 0 {
			return epochToTime(parsedNumber)
		}
	}
	return time.Time{}
}

func epochToTime(value float64) time.Time {
	if value > 1e12 {
		return time.UnixMilli(int64(value))
	}
	return time.Unix(int64(value), 0)
}
