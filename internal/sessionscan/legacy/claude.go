package legacy

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"unicode/utf16"

	"github.com/madou1217/ai_home/internal/adapters/providerstorage/providerroot"
	"github.com/madou1217/ai_home/internal/runtime/regularnativefile"
)

const (
	claudeProvider = "claude"
	// claudeMetaMaxBytes 与 Node 的 CLAUDE_SESSION_META_MAX_BYTES 一致：只读文件头。
	claudeMetaMaxBytes = 16 * 1024
	warmupTitle        = "Warmup"
)

type claudeRecord struct {
	Type        string `json:"type"`
	Cwd         string `json:"cwd"`
	IsSidechain bool   `json:"isSidechain"`
	IsMeta      bool   `json:"isMeta"`
	Message     *struct {
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

type claudeHistoryEntry struct {
	projectPath string
	title       string
}

// ReadClaudeProjects 扫描 <hostHome>/.claude/projects 下的全部项目。
// knownPaths 用于把 sanitized 目录名反解成真实路径（Codex/Gemini 已知 cwd）。
func ReadClaudeProjects(hostHome string, knownPaths []string) []Project {
	return ReadClaudeProjectsContext(context.Background(), hostHome, knownPaths)
}

func ReadClaudeProjectsContext(ctx context.Context, hostHome string, knownPaths []string) []Project {
	projectsRoot := filepath.Join(hostHome, providerroot.ConfigDir("claude"), "projects")
	read := ClaudeProjectReaderContext(ctx, hostHome, knownPaths, nil)
	projects := make([]Project, 0)
	for _, name := range directoryNames(projectsRoot) {
		if ctx.Err() != nil {
			return nil
		}
		if project, ok := read(name); ok {
			projects = append(projects, project)
		}
	}
	return projects
}

// ClaudeProjectReader shares a single history snapshot across the validated
// directories of one scan. Do not retain it across requests or hosts.
func ClaudeProjectReader(hostHome string, knownPaths []string) func(string) (Project, bool) {
	return ClaudeProjectReaderContext(context.Background(), hostHome, knownPaths, nil)
}

// ClaudeProjectReaderContext shares only unchanged transcript metadata between project scans.
// A nil cache always reads live data, including for root authorization.
func ClaudeProjectReaderContext(ctx context.Context, hostHome string, knownPaths []string, cache *ClaudeTranscriptCache) func(string) (Project, bool) {
	history := sync.OnceValue(func() map[string]claudeHistoryEntry { return readClaudeHistory(ctx, hostHome) })
	return func(name string) (Project, bool) {
		return cache.readClaudeProject(ctx, hostHome, name, knownPaths, history())
	}
}

// ReadClaudeProject 读取单个项目目录；目录不存在或无展示会话时 ok=false。
func ReadClaudeProject(hostHome, projectDirName string, knownPaths []string) (Project, bool) {
	return ClaudeProjectReader(hostHome, knownPaths)(projectDirName)
}

func (cache *ClaudeTranscriptCache) readClaudeProject(ctx context.Context, hostHome, projectDirName string, knownPaths []string, history map[string]claudeHistoryEntry) (Project, bool) {
	projectDirName = strings.TrimSpace(projectDirName)
	if projectDirName == "" {
		return Project{}, false
	}
	projectDir := filepath.Join(hostHome, providerroot.ConfigDir("claude"), "projects", projectDirName)
	if !isDirectory(projectDir) {
		return Project{}, false
	}

	sessions := make([]Session, 0)
	resolvedCwd := ""
	for _, fileName := range fileNames(projectDir, ".jsonl") {
		if ctx.Err() != nil {
			return Project{}, false
		}
		sessionPath := filepath.Join(projectDir, fileName)
		sessionID := strings.TrimSuffix(fileName, ".jsonl")
		facts := cache.read(sessionPath)
		title, cwd := facts.title, facts.cwd
		if resolvedCwd == "" && cwd != "" {
			resolvedCwd = cwd
		}

		entry, hasHistory := history[sessionID]
		if title == UnnamedTitle && facts.sawMainThread && hasHistory && entry.title != "" {
			title = entry.title
		}
		if hasHistory && resolvedCwd == "" && entry.projectPath != "" && isDirectory(entry.projectPath) {
			resolvedCwd = entry.projectPath
		}
		if facts.info == nil || title == warmupTitle || title == UnnamedTitle {
			continue
		}

		sessions = append(sessions, Session{
			ID:             sessionID,
			Title:          title,
			UpdatedAt:      facts.info.ModTime().UnixMilli(),
			Provider:       claudeProvider,
			ProjectDirName: projectDirName,
		})
	}
	if len(sessions) == 0 {
		return Project{}, false
	}
	sort.SliceStable(sessions, func(left, right int) bool {
		return sessions[left].UpdatedAt > sessions[right].UpdatedAt
	})

	realPath := resolvedCwd
	if realPath == "" {
		realPath = resolveClaudeProjectPath(projectDirName, knownPaths)
	}
	return Project{
		ID:       projectDirName,
		Name:     filepath.Base(realPath),
		Path:     realPath,
		Sessions: sessions,
		Provider: claudeProvider,
	}, true
}

// skipClaudeTitle 过滤 CLI 注入的伪用户消息。这些文本不是用户输入，也不能
// 作为会话标题；漏掉任意一种都会让多个会话显示成同一行。
func skipClaudeTitle(text string) bool {
	trimmed := strings.TrimSpace(text)
	for _, prefix := range []string{
		"A session-scoped Stop hook is now active",
		"Briefly acknowledge the goal",
		"Caveat:",
		"<command-name>",
		"<command-args>",
		"<local-command",
		"<ide_opened_file>",
		"<system-reminder",
		"<goal_context",
		"<environment_context",
		"<user_instructions",
		"<session_context",
		"<codex_internal_context",
		"<turn_aborted",
		"<user_shell_command",
		"# AGENTS.md instructions",
	} {
		if strings.HasPrefix(trimmed, prefix) {
			return true
		}
	}
	return false
}

func readClaudeHistory(ctx context.Context, hostHome string) map[string]claudeHistoryEntry {
	entries := make(map[string]claudeHistoryEntry)
	path := filepath.Join(hostHome, providerroot.ConfigDir("claude"), "history.jsonl")
	regularnativefile.ScanMetadataLines(ctx, path, 64<<20, func(line []byte) bool {
		var record struct {
			SessionID    string `json:"sessionId"`
			SessionIDAlt string `json:"session_id"`
			Project      string `json:"project"`
			Display      string `json:"display"`
		}
		if json.Unmarshal(line, &record) != nil {
			return true
		}
		sessionID := strings.TrimSpace(record.SessionID)
		if sessionID == "" {
			sessionID = strings.TrimSpace(record.SessionIDAlt)
		}
		if sessionID == "" {
			return true
		}
		entry := entries[sessionID]
		if entry.projectPath == "" {
			entry.projectPath = strings.TrimSpace(record.Project)
		}
		if entry.title == "" {
			entry.title = normalizeClaudeHistoryTitle(record.Display)
		}
		entries[sessionID] = entry
		return true
	})
	return entries
}

func normalizeClaudeHistoryTitle(value string) string {
	title := strings.TrimSpace(value)
	if title == "" || strings.HasPrefix(title, "/") || skipClaudeTitle(title) {
		return ""
	}
	return truncateTitle(title)
}

// sanitizePath 与 Claude CLI 一致：把每个非 [a-zA-Z0-9] 的 UTF-16 单元替换成 '-'。
func sanitizePath(name string) string {
	units := utf16.Encode([]rune(name))
	var builder strings.Builder
	builder.Grow(len(units))
	for _, unit := range units {
		if (unit >= 'a' && unit <= 'z') || (unit >= 'A' && unit <= 'Z') || (unit >= '0' && unit <= '9') {
			builder.WriteRune(rune(unit))
			continue
		}
		builder.WriteByte('-')
	}
	return builder.String()
}

// resolveClaudePathFromRoot 从绝对路径根开始反查 sanitized 路径。
//
// sanitized 的 '-' 同时代表 '/'、'.'、'_' 和原本的 '-'，单靠字符串无法
// 区分；这里逐级读取真实目录，用 sanitizePath(entry.Name()) 去消费编码串。
// 找不到时由调用方回退到旧算法。
func resolveClaudePathFromRoot(remaining string) (string, bool) {
	return resolveClaudePathFromDir("/", remaining)
}

func resolveClaudePathFromDir(dir, remaining string) (string, bool) {
	if remaining == "" {
		return dir, true
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", false
	}
	for _, entry := range entries {
		name := entry.Name()
		// os.ReadDir 不会返回 "."/".."；保留这个防御分支，避免以后换成
		// 其它目录枚举实现时把相对路径带进递归。覆盖率上这一行不可达。
		if name == "." || name == ".." {
			continue
		}
		candidate := filepath.Join(dir, name)
		if !isDirectory(candidate) {
			continue
		}
		encoded := sanitizePath(name)
		if encoded == "" || !strings.HasPrefix(remaining, encoded) {
			continue
		}
		rest := remaining[len(encoded):]
		if rest == "" {
			return candidate, true
		}
		if !strings.HasPrefix(rest, "-") {
			continue
		}
		if resolved, ok := resolveClaudePathFromDir(candidate, rest[1:]); ok {
			return resolved, true
		}
	}
	return "", false
}

// resolveClaudeProjectPath 复刻 Node 的三级回退：
// 已知路径正向匹配 → 按真实目录树反查 → 逐段贪心尝试 / . - _ → sanitized 名字按 '-' 摊平成 '/'。
func resolveClaudeProjectPath(dirName string, knownPaths []string) string {
	for _, knownPath := range knownPaths {
		if knownPath != "" && sanitizePath(knownPath) == dirName {
			return knownPath
		}
	}

	// sanitized 名字把所有非字母数字都压成 '-'，无法直接还原；按真实目录树
	// 反查（目录名本身也走 sanitizePath 比较），可以正确处理 aih-path-probe...
	// 这类带连字符的目录名和 .claude 这类带点的目录名。
	if strings.HasPrefix(dirName, "-") {
		if resolved, ok := resolveClaudePathFromRoot(dirName[1:]); ok {
			return resolved
		}
	}

	parts := make([]string, 0)
	for _, part := range strings.Split(dirName, "-") {
		if part != "" {
			parts = append(parts, part)
		}
	}
	current := ""
	for _, part := range parts {
		candidates := []string{current + "/" + part}
		if current == "" {
			candidates = append(candidates, "/."+part)
		} else {
			candidates = append(candidates,
				current+"-"+part,
				current+"."+part,
				current+"_"+part,
			)
		}
		next := ""
		for _, candidate := range candidates {
			if isDirectory(candidate) {
				next = candidate
				break
			}
		}
		if next == "" {
			next = current + "/" + part
		}
		current = next
	}

	if current != "" && isDirectory(current) {
		return current
	}
	return strings.ReplaceAll(dirName, "-", "/")
}
