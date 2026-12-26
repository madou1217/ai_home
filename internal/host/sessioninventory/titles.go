package sessioninventory

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/madou1217/ai_home/internal/runtime/persistent"
	"github.com/madou1217/ai_home/internal/runtime/terminaltitle"
	"github.com/madou1217/ai_home/internal/sessionscan/codexindex"
	"github.com/madou1217/ai_home/internal/sessionscan/sessionread"
)

// resolvedCandidate 是原生会话库提供给持久会话行的候选（标题/ID/更新时间）。
type resolvedCandidate struct {
	ID          string
	Title       string
	UpdatedAtMS int64
	ParentID    string
	Subagent    bool
	AgentName   string
	Exec        bool
	Model       string
	Effort      string
}

// resolveSessionTitles 用 Provider 原生会话库补标题与原生会话 id（aih ss --refresh）。
//
// 与 Node session-title-resolver 同思路：按项目路径 + 最近活动时间匹配，每个原生
// 会话只认领一行；标题不可用时保留 pane 标题。Codex 没有项目库，单独扫描 rollout。
func resolveSessionTitles(
	ctx context.Context,
	aiHomeDir, hostHomeDir string,
	rows []persistent.SessionRow,
) {
	if len(rows) == 0 {
		return
	}
	byProvider := make(map[string][]int)
	for index := range rows {
		byProvider[rows[index].Provider] = append(byProvider[rows[index].Provider], index)
	}
	for providerID, indexes := range byProvider {
		candidatesByPath := sessionCandidates(ctx, providerID, aiHomeDir, hostHomeDir)
		if len(candidatesByPath) == 0 {
			continue
		}
		claimed := make(map[string]bool)
		// 先按活动时间排序，让最活跃的行先认领最近的会话。
		sort.SliceStable(indexes, func(left, right int) bool {
			return ActivityMillis(rows[indexes[left]]) > ActivityMillis(rows[indexes[right]])
		})
		for _, index := range indexes {
			projectKey := NormalizeProjectPath(rows[index].Path)
			candidates := candidatesByPath[projectKey]
			if projectKey == "" || len(candidates) == 0 {
				continue
			}
			best := -1
			bestDelta := int64(1<<62 - 1)
			for candidateIndex, candidate := range candidates {
				if claimed[candidate.ID] {
					continue
				}
				delta := absInt64(candidate.UpdatedAtMS - ActivityMillis(rows[index]))
				if delta < bestDelta {
					bestDelta = delta
					best = candidateIndex
				}
			}
			if best < 0 {
				continue
			}
			candidate := candidates[best]
			claimed[candidate.ID] = true
			if strings.TrimSpace(rows[index].NativeID) == "" {
				rows[index].NativeID = strings.TrimSpace(candidate.ID)
			}
			if title := UsableTitle(candidate.Title); title != "" {
				current := strings.TrimSpace(rows[index].Label)
				if current == "" || len([]rune(current)) > 60 || current == strings.TrimSpace(rows[index].Name) {
					rows[index].Label = title
				}
			}
		}
	}
}

// sessionCandidates 按项目路径组织某个 Provider 的原生会话；不支持读取时返回空。
func sessionCandidates(
	ctx context.Context,
	providerID string,
	aiHomeDir string,
	hostHomeDir string,
) map[string][]resolvedCandidate {
	byPath := make(map[string][]resolvedCandidate)
	if providerID == "codex" {
		for _, session := range codexindex.List(hostHomeDir) {
			key := NormalizeProjectPath(session.CWD)
			if key == "" {
				continue
			}
			byPath[key] = append(byPath[key], resolvedCandidate{
				ID:          session.ID,
				Title:       session.Title,
				UpdatedAtMS: session.UpdatedAtMS,
			})
		}
		return byPath
	}
	projects, err := sessionread.ListProjects(ctx, sessionread.Options{
		AIHomeDir:   aiHomeDir,
		HostHomeDir: hostHomeDir,
	}, providerID)
	if err != nil {
		return byPath
	}
	for _, project := range projects {
		// An empty key is intentional: bound native ids are matched by id, not
		// by path, so a provider whose transcripts do not record a cwd must
		// still contribute its titles.
		key := NormalizeProjectPath(project.Path)
		for _, session := range project.Sessions {
			byPath[key] = append(byPath[key], resolvedCandidate{
				ID:          session.ID,
				Title:       session.Title,
				UpdatedAtMS: UpdatedMillis(session),
			})
		}
	}
	return byPath
}

// NormalizeProjectPath 统一路径分隔符与尾斜杠。
func NormalizeProjectPath(value string) string {
	text := strings.TrimSpace(value)
	if text == "" {
		return ""
	}
	return filepath.Clean(text)
}

// UpdatedMillis 把会话更新时间归一成毫秒（不同 Provider 可能给秒）。
func UpdatedMillis(session sessionread.Session) int64 {
	value := session.UpdatedAt
	if value > 0 && value < 1_000_000_000_000 {
		return value * 1000
	}
	return value
}

// UsableTitle 过滤合成上下文与占位标题（与 Node isUsableTitle 的核心规则一致）。
func UsableTitle(value string) string {
	title := compactSessionTitle(value)
	if title == "" || title == "Warmup" || title == "未命名会话" {
		return ""
	}
	for _, prefix := range []string{
		"A session-scoped Stop hook is now active",
		"Briefly acknowledge the goal",
		"<goal_context", "<environment_context", "<user_instructions",
		"<session_context", "# AGENTS.md instructions", "Caveat:", "<command-name>",
		"<command-args>", "<local-command-stdout", "<local-command-stderr",
		"<system-reminder", "<codex_internal_context", "<turn_aborted", "<user_shell_command",
	} {
		if strings.HasPrefix(title, prefix) {
			return ""
		}
	}
	return title
}

// compactSessionTitle 把标题压成一行并限制显示长度。会话标题来自用户首条
// 消息时常常是一大段粘贴内容；直接放进选择器会把整屏撑乱。
func compactSessionTitle(value string) string {
	text := strings.TrimSpace(sanitizeTerminalText(value))
	if index := strings.IndexAny(text, "\r\n"); index >= 0 {
		text = strings.TrimSpace(text[:index])
	}
	text = strings.Join(strings.Fields(text), " ")
	if text == "" {
		return ""
	}
	const maxRunes = 72
	runes := []rune(text)
	if len(runes) > maxRunes {
		return string(runes[:maxRunes-1]) + "…"
	}
	return text
}

var displayHostname = sync.OnceValue(func() string {
	name, err := os.Hostname()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(name)
})

// DisplayTitle 返回列表/选择器里真正展示的标题。
//
// 活跃 tmux 窗口优先采用 Provider 自己写的 pane 标题：它是用户此刻在终端里
// 看到的会话主题，且比首条消息更**新鲜**（用户换话题后 Provider 会立刻改写）。
// 通用品牌名（Claude Code / Codex …）与主机名不是主题，会被归一化层丢掉。
func DisplayTitle(row persistent.SessionRow) string {
	if strings.TrimSpace(row.Socket) != "" && !strings.HasPrefix(strings.TrimSpace(row.Name), "s-") {
		if title := paneSessionTitle(row); title != "" {
			return title
		}
	}
	providerID := strings.ToLower(strings.TrimSpace(row.Provider))
	hostname := displayHostname()
	candidates := []string{row.Label}
	// The raw pane title was already normalized above; on a live window a failed
	// normalization means it is noise (hostname / shell name), so do not fall
	// back to the unnormalized value.
	if strings.TrimSpace(row.Socket) == "" {
		candidates = append(candidates, row.Title)
	}
	for _, candidate := range candidates {
		text := strings.TrimSpace(candidate)
		// A bare provider name, a machine session name and the host name are
		// addressing facts, not titles: keep looking so the id suffix can
		// distinguish sessions.
		if text != "" && (strings.EqualFold(text, providerID) || text == strings.TrimSpace(row.Name) ||
			(hostname != "" && strings.EqualFold(text, hostname))) {
			continue
		}
		if title := UsableTitle(candidate); title != "" {
			return title
		}
	}
	if id := strings.TrimSpace(row.NativeID); id != "" {
		return row.Provider + "-" + ShortID(id)
	}
	if name := strings.TrimSpace(row.Name); name != "" {
		return name
	}
	return "-"
}

func paneSessionTitle(row persistent.SessionRow) string {
	project := ""
	for _, candidate := range []string{row.Path, row.StartPath} {
		if strings.TrimSpace(candidate) == "" {
			continue
		}
		project = filepath.Base(filepath.Clean(candidate))
		break
	}
	return terminaltitle.NormalizeObservedTitle(row.Title, displayHostname(), project)
}

// EnsureUniqueTitles 给同项目下标题相同的行补一个会话身份后缀。
// Provider 的自动标题可能重复（例如同一批 goal 文本），没有后缀时用户
// 无法在列表里区分到底哪一行是哪个会话。
func EnsureUniqueTitles(rows []persistent.SessionRow) {
	if len(rows) < 2 {
		return
	}
	titles := make([]string, len(rows))
	counts := make(map[string]int, len(rows))
	for index := range rows {
		titles[index] = DisplayTitle(rows[index])
		counts[sessionTitleKey(rows[index], titles[index])]++
	}
	seen := make(map[string]int, len(rows))
	for index := range rows {
		key := sessionTitleKey(rows[index], titles[index])
		rows[index].Label = titles[index]
		if counts[key] <= 1 {
			continue
		}
		seen[key]++
		if seen[key] == 1 {
			continue
		}
		rows[index].Label = titles[index] + " · " + sessionTitleSuffix(rows[index], seen[key])
	}
}

func sessionTitleKey(row persistent.SessionRow, title string) string {
	project := strings.TrimSpace(row.Path)
	if project == "" {
		project = strings.TrimSpace(row.StartPath)
	}
	return strings.ToLower(strings.TrimSpace(row.Provider)) + "\x00" + project + "\x00" + strings.ToLower(strings.TrimSpace(title))
}

func sessionTitleSuffix(row persistent.SessionRow, duplicateIndex int) string {
	if id := strings.TrimSpace(row.NativeID); id != "" {
		return ShortID(id)
	}
	if name := strings.TrimSpace(row.Name); name != "" {
		return name
	}
	return strconv.Itoa(duplicateIndex)
}

// sanitizeTerminalText 去掉用户消息里的控制字符，避免 transcript 内容
// 把 ANSI/光标控制序列注入到列表里。
func sanitizeTerminalText(value string) string {
	return strings.Map(func(char rune) rune {
		switch char {
		case '\t', '\n', '\r':
			return ' '
		}
		if char < 0x20 || char == 0x7f {
			return -1
		}
		return char
	}, value)
}

func FilterExternal(rows []persistent.SessionRow) []persistent.SessionRow {
	selected := make([]persistent.SessionRow, 0, len(rows))
	for _, row := range rows {
		if row.Origin == persistent.SessionOriginExternalCodex {
			continue
		}
		selected = append(selected, row)
	}
	return selected
}

func ShortID(id string) string {
	text := strings.TrimSpace(id)
	if len(text) <= 8 {
		return text
	}
	return text[len(text)-8:]
}

func absInt64(value int64) int64 {
	if value < 0 {
		return -value
	}
	return value
}

var (
	commandNamePattern = regexp.MustCompile("(?s)<command-name>(.*?)</command-name>")
	commandArgsPattern = regexp.MustCompile("(?s)<command-args>(.*?)</command-args>")
)

func CleanTitle(title string, fallback string) string {
	text := strings.TrimSpace(title)
	if match := commandArgsPattern.FindStringSubmatch(text); len(match) == 2 {
		if args := strings.TrimSpace(match[1]); args != "" {
			return truncateTitle(args)
		}
	}
	if commandNamePattern.MatchString(text) {
		return fallback
	}
	return text
}

func truncateTitle(value string) string {
	runes := []rune(value)
	if len(runes) > 120 {
		runes = runes[:120]
	}
	return strings.TrimSpace(string(runes))
}
