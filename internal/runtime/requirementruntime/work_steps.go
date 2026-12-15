package requirementruntime

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/madou1217/ai_home/application/requirements"
	"github.com/madou1217/ai_home/internal/runtime/chatruntime"
)

// Only assistant reports and unambiguous native plan entries can bind work to a card step.
type workSteps struct {
	stageDo       bool
	steps         []requirements.Step
	active        int
	currentAction string
	nextAction    string
	seenReports   map[[32]byte]bool
}

func newWorkSteps(steps []requirements.Step) workSteps {
	work := workSteps{steps: append([]requirements.Step(nil), steps...), active: -1, seenReports: make(map[[32]byte]bool)}
	for i, step := range steps {
		if step.Status == "running" {
			work.active = i
			break
		}
	}
	return work
}

func stepStatus(s string) string {
	switch s {
	case "in_progress", "inProgress", "running":
		return "running"
	case "completed", "done":
		return "done"
	case "blocked", "pending":
		return s
	}
	return ""
}

func (w *workSteps) bind(update requirements.ProgressUpdate) requirements.ProgressUpdate {
	i := update.StepIndex
	update.Actor = "worker"
	w.steps[i].Status = update.StepStatus
	if update.StepStatus == "running" {
		w.active = i
	} else if w.active == i {
		w.active = -1
	}
	if update.CurrentAction == "" {
		update.CurrentAction = w.steps[i].Text
	}
	if update.Note == "" {
		update.Note = update.CurrentAction
	}
	if update.NextAction == "" && i+1 < len(w.steps) {
		update.NextAction = w.steps[i+1].Text
	}
	if update.StepStatus == "running" {
		w.currentAction = update.CurrentAction
		w.nextAction = update.NextAction
	}
	done := 0
	for _, step := range w.steps {
		if step.Status == "done" {
			done++
		}
	}
	// Keep the remaining review/submission milestones separate from worker progress.
	update.Progress = done * 90 / len(w.steps)
	return update
}

func (w *workSteps) namedStep(name string) int {
	found := -1
	for i, step := range w.steps {
		if strings.TrimSpace(step.Text) == name {
			if found != -1 {
				return -1
			}
			found = i
		}
	}
	return found
}

func (w *workSteps) reports(content string) []requirements.ProgressUpdate {
	var updates []requirements.ProgressUpdate
	for _, line := range strings.Split(content, "\n") {
		record, ok := strings.CutPrefix(strings.TrimSpace(line), "AIH_STEP ")
		if !ok || len(record) > 16384 {
			continue
		}
		var report struct {
			StepIndex                                                                         *int
			StepStatus, CurrentAction, NextAction, InputSummary, OutputSummary, BlockedReason string
		}
		if json.Unmarshal([]byte(record), &report) != nil || report.StepIndex == nil {
			continue
		}
		i, status := *report.StepIndex, stepStatus(report.StepStatus)
		if i < 0 || i >= len(w.steps) || status == "" {
			continue
		}
		// Stage replay already deduplicates by the durable cursor, not the
		// wording. A worker can legitimately report A -> B -> A on one page.
		if !w.stageDo {
			key := sha256.Sum256([]byte(record))
			if w.seenReports[key] {
				continue
			}
			w.seenReports[key] = true
		} else if w.steps[i].Status == "done" && status != "done" {
			continue
		} else if status == "done" && strings.TrimSpace(report.OutputSummary) == "" {
			updates = append(updates, requirements.ProgressUpdate{Kind: "plan.updated", Actor: "worker", StepIndex: -1,
				Note: fmt.Sprintf("步骤 %d · 未收到完成产出，等待 AIH_STEP 报告", i+1)})
			continue
		}
		update := requirements.ProgressUpdate{
			StepIndex: i, StepStatus: status,
			CurrentAction: summaryText(report.CurrentAction), NextAction: summaryText(report.NextAction),
			InputSummary: summaryText(report.InputSummary), OutputSummary: stepOutputText(report.OutputSummary, status),
			BlockedReason: requirements.BlockerSummary(report.BlockedReason),
		}
		if status == "blocked" {
			update.Note = update.BlockedReason
		} else if status == "done" {
			update.Note = summaryText(update.OutputSummary)
		}
		updates = append(updates, w.bind(update))
	}
	return updates
}

func (w *workSteps) plan(item, detail map[string]any) []requirements.ProgressUpdate {
	var entries []struct{ Step, Status string }
	raw, err := json.Marshal(detail["steps"])
	if err != nil || json.Unmarshal(raw, &entries) != nil {
		return nil
	}
	var updates []requirements.ProgressUpdate
	for _, entry := range entries {
		name, status := strings.TrimSpace(entry.Step), stepStatus(entry.Status)
		if name == "" || status == "" || status == "pending" {
			continue
		}
		i := w.namedStep(name)
		// Only AIH_STEP can take ownership of a Do step or unblock it.
		if w.stageDo || i == -1 {
			if status == "running" {
				updates = append(updates, requirements.ProgressUpdate{Kind: "plan.updated", Actor: "worker", StepIndex: -1, CurrentAction: name, Note: "执行计划 · " + name})
			}
			continue
		}
		if w.steps[i].Status == status {
			continue
		}
		updates = append(updates, w.bind(requirements.ProgressUpdate{StepIndex: i, StepStatus: status, CurrentAction: name}))
	}
	if len(entries) == 0 {
		if content := str(item["content"]); content != "" {
			updates = append(updates, requirements.ProgressUpdate{Kind: "plan.updated", Actor: "worker", StepIndex: -1, Note: "执行计划 · " + content})
		}
	}
	return updates
}

func str(v any) string { s, _ := v.(string); return strings.TrimSpace(s) }

var (
	// Persist only recognized test commands and numeric results, never shell arguments or raw tool output.
	testCommand = regexp.MustCompile(`(?i)(?:^|[^a-z0-9_.-])(go test|npm (?:run )?test|pnpm (?:run )?test|yarn test|cargo test|python(?:[0-9]+(?:\.[0-9]+)*)?\s+-m\s+unittest|pytest|vitest|jest|xcodebuild test|swift test|mvn test|gradle test)\b`)
	testCount   = regexp.MustCompile(`(?i)\b(?:[0-9]+ (?:passed|failed|skipped|errors?)|Ran [0-9]+ tests?|(?:failures|errors|skipped)=[0-9]+)\b`)
	toolID      = regexp.MustCompile(`^[A-Za-z0-9_.:/-]{1,100}$`)
)

func summaryText(value string) string {
	return boundedSummary(value, requirements.ProgressSummaryLimit)
}

// Completed AIH_STEP output is the evidence handed to Review. Keep its own
// budget through both live and replay projections, without widening activity.
func stepOutputText(value, status string) string {
	if status == "done" {
		return boundedSummary(value, 768)
	}
	return summaryText(value)
}

func boundedSummary(value string, limit int) string {
	value = strings.TrimSpace(value)
	if requirements.SensitiveSummary(value) {
		return "摘要包含敏感信息，已隐藏"
	}
	return clip(value, limit)
}

func sanitizeProgress(u *requirements.ProgressUpdate) {
	u.Note = summaryText(u.Note)
	u.CurrentAction = summaryText(u.CurrentAction)
	u.NextAction = summaryText(u.NextAction)
	u.InputSummary = summaryText(u.InputSummary)
	u.OutputSummary = stepOutputText(u.OutputSummary, u.StepStatus)
	u.BlockedReason = requirements.BlockerSummary(u.BlockedReason)
	u.LastError = summaryText(u.LastError)
}

var shellWrapper = regexp.MustCompile(`^(?:/[^ ]*/)?(?:sh|bash|zsh|dash)\s+-[A-Za-z]*c[A-Za-z]*\s+`)
var safeCommandWord = regexp.MustCompile(`^[a-zA-Z0-9_./*?@{},:+-]+$`)
var unittestOutcome = regexp.MustCompile(`(?m)^(?:OK|FAILED)(?: \((?:(?:failures|errors|skipped|expected failures|unexpected successes)=[0-9]+(?:, )?)+\))?\r?$`)

// Preview common project commands from canonical shell items. Code literals, authentication
// options and arbitrary positional values are never copied from a command into the card.
func shellPreview(raw string) string {
	raw = strings.TrimSpace(shellWrapper.ReplaceAllString(strings.TrimSpace(raw), ""))
	if len(raw) > 1 && (raw[0] == '\'' || raw[0] == '"') && raw[len(raw)-1] == raw[0] {
		raw = raw[1 : len(raw)-1]
	}
	line, _, multiline := strings.Cut(raw, "\n")
	line, _, heredoc := strings.Cut(line, "<<")
	fields := strings.Fields(line)
	if len(fields) == 0 {
		return "终端命令"
	}
	name := strings.Trim(fields[0], "'\"")
	if !toolID.MatchString(name) {
		return "终端命令（参数已隐藏）"
	}
	base := name
	if cut := strings.LastIndexByte(base, '/'); cut >= 0 {
		base = base[cut+1:]
	}
	if base == "" || len(base) > 32 {
		return "终端命令（参数已隐藏）"
	}
	if heredoc {
		return base + "（内联脚本）"
	}
	if requirements.SensitiveArgument(line) {
		return base + "（参数已隐藏）"
	}
	parts := []string{base}
	showArgs := false
	switch base {
	case "ls", "pwd", "cat", "head", "tail", "git", "go", "cargo", "make", "npm", "pnpm", "yarn", "pytest", "vitest", "jest", "rg", "sed", "wc", "find", "python", "python3", "swift", "mvn", "gradle", "xcodebuild":
		showArgs = true
	}
	if !showArgs {
		return base
	}
	for _, field := range fields[1:] {
		field = strings.Trim(field, "'\"")
		if field == "-c" || field == "-e" || field == "" || !safeCommandWord.MatchString(field) {
			parts = append(parts, "…")
			break
		}
		if base == "git" && len(parts) == 1 && (field == "config" || field == "credential" || field == "remote") {
			parts = append(parts, field, "…")
			break
		}
		if len(parts) >= 10 {
			parts = append(parts, "…")
			break
		}
		parts = append(parts, field)
	}
	if multiline {
		parts = append(parts, "…")
	}
	return clip(strings.Join(parts, " "), 150)
}

// The envelope only says that an item closed. A failed or cancelled
// attempt is activity, not success; unknown effects are neither.
func toolResult(status string) (string, string) {
	switch status {
	case "completed":
		return "tool.completed", "执行结束"
	case "failed":
		return "tool.failed", "执行失败"
	case "cancelled", "canceled":
		return "tool.cancelled", "已取消"
	default:
		return "tool.outcome_unknown", "工具执行结果待核对"
	}
}

func (w *workSteps) tool(event chatruntime.EventEnvelope, item, detail map[string]any) requirements.ProgressUpdate {
	status, _ := item["status"].(string)
	outcome, result := toolResult(status)
	if event.Type == "timeline.item.completed" && outcome == "tool.outcome_unknown" {
		return requirements.ProgressUpdate{Kind: outcome, StepIndex: w.active, Note: result}
	}
	kind := str(item["kind"])
	label := map[string]string{"tool": "工具", "shell": "终端命令", "command": "终端命令", "terminal": "终端命令", "file_change": "文件变更"}[kind]
	if name := str(detail["name"]); kind == "tool" && toolID.MatchString(name) {
		label = name
	}
	command := str(detail["command"])
	if input, ok := detail["input"].(map[string]any); command == "" && ok {
		command = str(input["cmd"])
		if command == "" {
			command = str(input["command"])
		}
	}
	if command != "" {
		label = shellPreview(command)
	}
	if cwd := str(detail["cwd"]); cwd != "" && command != "" {
		label += " · cwd " + clip(summaryText(cwd), 120)
	}
	update := requirements.ProgressUpdate{StepIndex: w.active}
	// Tool activity belongs in the timeline. A generic completion (or failure)
	// is not a step deliverable and must not replace the worker's report.
	if w.active >= 0 && w.currentAction != "" {
		if !w.stageDo {
			update.StepStatus = "running"
		}
		update.CurrentAction = w.currentAction
		update.NextAction = w.nextAction
	}
	if event.Type == "timeline.item.started" {
		update.Kind = "tool.started"
		update.Note = "开始执行 · " + label
		return update
	}
	update.Kind = outcome
	parts := []string{label + " · " + result}
	if code := detail["exitCode"]; code != nil {
		if n, err := strconv.Atoi(fmt.Sprint(code)); err == nil {
			parts = append(parts, fmt.Sprintf("退出码 %d", n))
		}
	}
	if testCommand.MatchString(command) {
		output := str(detail["output"])
		if output == "" {
			output = str(item["content"])
		}
		if len(output) > 32768 {
			output = output[len(output)-32768:]
		}
		parts = append(parts, testCount.FindAllString(output, 4)...)
		if strings.Contains(strings.ToLower(command), "unittest") {
			if result := unittestOutcome.FindString(output); result != "" {
				parts = append(parts, strings.TrimSpace(result))
			}
		}
	}
	update.Note = strings.Join(parts, "，")
	return update
}

func (w *workSteps) timeline(event chatruntime.EventEnvelope) ([]requirements.ProgressUpdate, bool) {
	item, _ := event.Payload["item"].(map[string]any)
	detail, _ := item["detail"].(map[string]any)
	switch str(item["kind"]) {
	case "message":
		// Terminal settlement also emits item.completed for failed and cancelled messages.
		if event.Type == "timeline.item.completed" && str(item["status"]) == "completed" && str(detail["role"]) == "assistant" {
			return w.reports(str(item["content"])), false
		}
	case "plan":
		if event.Type != "timeline.item.started" {
			return w.plan(item, detail), false
		}
	case "tool", "shell", "command", "terminal", "file_change":
		if event.Type == "timeline.item.started" || event.Type == "timeline.item.completed" {
			update := w.tool(event, item, detail)
			return []requirements.ProgressUpdate{update}, event.Type == "timeline.item.completed" && update.Kind != "tool.outcome_unknown"
		}
	}
	return nil, false
}
