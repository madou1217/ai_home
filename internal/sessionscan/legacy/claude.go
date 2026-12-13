package legacy

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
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
	read := claudeProjectReader(ctx, hostHome, knownPaths)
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
	return claudeProjectReader(context.Background(), hostHome, knownPaths)
}

func claudeProjectReader(ctx context.Context, hostHome string, knownPaths []string) func(string) (Project, bool) {
	history := sync.OnceValue(func() map[string]claudeHistoryEntry { return readClaudeHistory(ctx, hostHome) })
	return func(name string) (Project, bool) {
		return readClaudeProject(ctx, hostHome, name, knownPaths, history())
	}
}

// ReadClaudeProject 读取单个项目目录；目录不存在或无展示会话时 ok=false。
func ReadClaudeProject(hostHome, projectDirName string, knownPaths []string) (Project, bool) {
	return ClaudeProjectReader(hostHome, knownPaths)(projectDirName)
}

func readClaudeProject(ctx context.Context, hostHome, projectDirName string, knownPaths []string, history map[string]claudeHistoryEntry) (Project, bool) {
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
		title, cwd, sawMainThread := scanClaudeSession(sessionPath)
		// Claude Code 自己维护的 session name（ai-title）优先于首条用户消息；
		// 它通常写在文件尾部，读最后 64KB 足够，不能为了它重扫 24MB transcript。
		if aiTitle := readClaudeAITitle(sessionPath); aiTitle != "" {
			title = aiTitle
		}
		if resolvedCwd == "" && cwd != "" {
			resolvedCwd = cwd
		}

		entry, hasHistory := history[sessionID]
		if title == UnnamedTitle && sawMainThread && hasHistory && entry.title != "" {
			title = entry.title
		}
		if hasHistory && resolvedCwd == "" && entry.projectPath != "" && isDirectory(entry.projectPath) {
			resolvedCwd = entry.projectPath
		}
		if title == warmupTitle || title == UnnamedTitle {
			continue
		}

		sessions = append(sessions, Session{
			ID:             sessionID,
			Title:          title,
			UpdatedAt:      fileModifiedMillis(sessionPath),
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

// scanClaudeSession 复刻 Node：16KB 头内逐行解析，取第一条主线程 user 文本作为标题。
// cwd 优先取真实存在的目录；全都已删除时保留第一个绝对 cwd，作为精确历史路径。
func scanClaudeSession(filePath string) (title, cwd string, sawMainThread bool) {
	file, err := regularnativefile.OpenReader(filePath)
	if err != nil {
		return UnnamedTitle, "", false
	}
	defer file.Close()

	var existingCwd, fallbackCwd string
	reader := bufio.NewReaderSize(io.LimitReader(file, claudeMetaMaxBytes), 32*1024)
	for {
		line, readErr := reader.ReadString('\n')
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			var record claudeRecord
			if json.Unmarshal([]byte(trimmed), &record) == nil {
				// 先找存在的目录；找不到时再退回第一个绝对 cwd。后者可能已删除，
				// 但仍是当时的事实，比按 sanitized 目录名猜测准确。
				if record.Cwd != "" && filepath.IsAbs(record.Cwd) {
					cleaned := filepath.Clean(record.Cwd)
					if isDirectory(cleaned) {
						if existingCwd == "" {
							existingCwd = cleaned
						}
					} else if fallbackCwd == "" {
						fallbackCwd = cleaned
					}
				}
				if !record.IsSidechain {
					sawMainThread = true
					// isMeta 是 CLI 自己写入的恢复/上下文记录，不是用户输入；
					// 把它当标题会让一批会话共用同一句合成文本。
					if record.Type == "user" && !record.IsMeta && record.Message != nil {
						if text := contentText(record.Message.Content); text != "" && !skipClaudeTitle(text) {
							title = truncateTitle(text)
						}
					}
				}
			}
		}
		// 标题已拿到时仍要继续找存在的 cwd；只有两者都拿到才提前结束。
		if (title != "" && existingCwd != "") || readErr != nil {
			break
		}
	}
	if title == "" {
		title = UnnamedTitle
	}
	if existingCwd != "" {
		cwd = existingCwd
	} else {
		cwd = fallbackCwd
	}
	return title, cwd, sawMainThread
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

// readClaudeAITitle 读取 Claude 自己生成的 session name。
// ai-title 记录写在 transcript 尾部（通常最后几十 KB），只读尾窗口并取最后一条。
func readClaudeAITitle(filePath string) string {
	file, err := regularnativefile.OpenReader(filePath)
	if err != nil {
		return ""
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return ""
	}
	const tailBytes = 64 * 1024
	start := info.Size() - tailBytes
	if start < 0 {
		start = 0
	}
	if _, err := file.Seek(start, io.SeekStart); err != nil {
		return ""
	}
	raw, err := io.ReadAll(io.LimitReader(file, tailBytes))
	if err != nil {
		return ""
	}
	lines := bytes.Split(raw, []byte("\n"))
	if start > 0 && len(lines) > 1 {
		lines = lines[1:]
	}
	const marker = `"type":"ai-title"`
	title := ""
	for _, line := range lines {
		if !bytes.Contains(line, []byte(marker)) {
			continue
		}
		var record struct {
			AITitle string `json:"aiTitle"`
		}
		if json.Unmarshal(line, &record) == nil {
			if value := strings.TrimSpace(record.AITitle); value != "" {
				title = value
			}
		}
	}
	return truncateTitle(title)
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
