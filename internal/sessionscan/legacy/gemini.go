package legacy

import (
	"context"
	"encoding/json"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/providerstorage/providerroot"
	"github.com/madou1217/ai_home/internal/runtime/regularnativefile"
	"github.com/madou1217/ai_home/internal/sessionscan/titlenorm"
)

const (
	geminiProvider = "gemini"
	// geminiHeadBytes 与 Node 一致：先从 2KB 头里抓 sessionId/summary/lastUpdated。
	geminiHeadBytes = 2048
)

var (
	geminiSessionIDPattern  = regexp.MustCompile(`"sessionId"\s*:\s*"([^"]+)"`)
	geminiSummaryPattern    = regexp.MustCompile(`"summary"\s*:\s*"([^"]+)"`)
	geminiLastUpdatePattern = regexp.MustCompile(`"lastUpdated"\s*:\s*"([^"]+)"`)
)

// ReadGeminiProjects 扫描 <hostHome>/.gemini/tmp 下的全部项目。
func ReadGeminiProjects(hostHome string) []Project {
	return ReadGeminiProjectsContext(context.Background(), hostHome)
}

func ReadGeminiProjectsContext(ctx context.Context, hostHome string) []Project {
	geminiDir := filepath.Join(hostHome, providerroot.ConfigDir("gemini"))
	tmpRoot := filepath.Join(geminiDir, "tmp")
	pathMap := buildGeminiProjectPathMap(ctx, geminiDir)
	projects := make([]Project, 0)
	for _, name := range directoryNames(tmpRoot) {
		if ctx.Err() != nil {
			return nil
		}
		if project, ok := readGeminiProject(ctx, name, pathMap, geminiDir); ok {
			projects = append(projects, project)
		}
	}
	return projects
}

// ReadGeminiProject 读取单个 .gemini/tmp/<name> 项目。
func ReadGeminiProject(hostHome, projectName string) (Project, bool) {
	geminiDir := filepath.Join(hostHome, providerroot.ConfigDir("gemini"))
	ctx := context.Background()
	return readGeminiProject(ctx, projectName, buildGeminiProjectPathMap(ctx, geminiDir), geminiDir)
}

// buildGeminiProjectPathMap 读取 <geminiDir>/history/<name>/.project_root。
func buildGeminiProjectPathMap(ctx context.Context, geminiDir string) map[string]string {
	pathMap := make(map[string]string)
	historyDir := filepath.Join(geminiDir, "history")
	for _, name := range directoryNames(historyDir) {
		if ctx.Err() != nil {
			return nil
		}
		content, err := regularnativefile.ReadLimited(filepath.Join(historyDir, name, ".project_root"), 64<<10)
		if err != nil {
			continue
		}
		pathMap[name] = strings.TrimSpace(string(content))
	}
	return pathMap
}

func readGeminiProject(ctx context.Context, projectName string, pathMap map[string]string, geminiDir string) (Project, bool) {
	name := strings.TrimSpace(projectName)
	if name == "" {
		return Project{}, false
	}
	chatsDir := filepath.Join(geminiDir, "tmp", name, "chats")
	if !isDirectory(chatsDir) {
		return Project{}, false
	}

	// .json 检查点优先；.jsonl 原生会话只补缺，同 id 的 fork 取 mtime 最新。
	sessionsByID := make(map[string]Session)
	jsonSessionIDs := make(map[string]bool)
	for _, fileName := range fileNames(chatsDir, ".json") {
		if ctx.Err() != nil {
			return Project{}, false
		}
		session, ok := readGeminiJSONSession(filepath.Join(chatsDir, fileName), name)
		if !ok {
			continue
		}
		if _, exists := sessionsByID[session.ID]; exists {
			continue
		}
		sessionsByID[session.ID] = session
		jsonSessionIDs[session.ID] = true
	}
	for _, fileName := range fileNames(chatsDir, ".jsonl") {
		if ctx.Err() != nil {
			return Project{}, false
		}
		session, ok := readGeminiJSONLSession(ctx, filepath.Join(chatsDir, fileName), name)
		if !ok || jsonSessionIDs[session.ID] {
			continue
		}
		existing, exists := sessionsByID[session.ID]
		if !exists || session.UpdatedAt > existing.UpdatedAt {
			sessionsByID[session.ID] = session
		}
	}

	sessions := make([]Session, 0, len(sessionsByID))
	for _, session := range sessionsByID {
		sessions = append(sessions, session)
	}
	sort.SliceStable(sessions, func(left, right int) bool {
		return sessions[left].UpdatedAt > sessions[right].UpdatedAt
	})

	return Project{
		ID:       geminiProvider + "-" + name,
		Name:     name,
		Path:     pathMap[name],
		Sessions: sessions,
		Provider: geminiProvider,
	}, true
}

type geminiCheckpoint struct {
	SessionID   string `json:"sessionId"`
	Summary     string `json:"summary"`
	LastUpdated string `json:"lastUpdated"`
	Messages    []struct {
		Type    string          `json:"type"`
		Content json.RawMessage `json:"content"`
	} `json:"messages"`
}

// readGeminiJSONSession 解析 /chat save 产生的 .json 检查点。
func readGeminiJSONSession(chatPath, projectDirName string) (Session, bool) {
	file, err := regularnativefile.OpenReader(chatPath)
	if err != nil {
		return Session{}, false
	}
	head := make([]byte, geminiHeadBytes)
	readBytes, readErr := file.Read(head)
	file.Close()
	if readErr != nil && readBytes == 0 {
		return Session{}, false
	}
	chunk := string(head[:readBytes])

	title := firstSubmatch(geminiSummaryPattern, chunk)
	if title == "" {
		content, err := regularnativefile.ReadLimited(chatPath, 32<<20)
		if err != nil {
			return Session{}, false
		}
		var checkpoint geminiCheckpoint
		if err := json.Unmarshal(content, &checkpoint); err != nil {
			return Session{}, false
		}
		for _, message := range checkpoint.Messages {
			if message.Type != "user" {
				continue
			}
			// <session_context> 之类是 CLI 注入的上下文，不是用户输入；
			// 取不到可展示标题时继续看下一条用户消息。
			title = titlenorm.Normalize(geminiContentText(message.Content))
			if title != "" {
				break
			}
		}
	}
	if title == "" || title == warmupTitle {
		return Session{}, false
	}

	sessionID := strings.TrimSpace(firstSubmatch(geminiSessionIDPattern, chunk))
	if sessionID == "" {
		sessionID = strings.TrimSuffix(filepath.Base(chatPath), ".json")
	}
	updatedAt := fileModifiedMillis(chatPath)
	if value := firstSubmatch(geminiLastUpdatePattern, chunk); value != "" {
		if parsed, err := time.Parse(time.RFC3339Nano, value); err == nil {
			updatedAt = parsed.UnixMilli()
		}
	}
	return Session{
		ID:             sessionID,
		Title:          title,
		UpdatedAt:      updatedAt,
		Provider:       geminiProvider,
		ProjectDirName: projectDirName,
	}, true
}

type geminiJSONLRecord struct {
	Type    string          `json:"type"`
	Content json.RawMessage `json:"content"`
}

// readGeminiJSONLSession 解析原生 .jsonl 会话：首行 meta 带 sessionId，首条 user 记录给标题。
func readGeminiJSONLSession(ctx context.Context, chatPath, projectDirName string) (Session, bool) {
	sessionID, title := "", ""
	regularnativefile.ScanMetadataLines(ctx, chatPath, 16<<20, func(line []byte) bool {
		if sessionID == "" {
			var meta struct {
				SessionID string `json:"sessionId"`
			}
			if json.Unmarshal(line, &meta) == nil {
				sessionID = strings.TrimSpace(meta.SessionID)
			}
			if sessionID == "" {
				sessionID = strings.TrimSuffix(filepath.Base(chatPath), ".jsonl")
			}
		}
		var record geminiJSONLRecord
		if json.Unmarshal(line, &record) != nil || record.Type != "user" {
			return true
		}
		// 系统上下文消息（<session_context> 等）规范后为空：继续找真正的用户输入。
		title = titlenorm.Normalize(geminiContentText(record.Content))
		return title == ""
	})
	if title == "" || title == warmupTitle {
		return Session{}, false
	}
	return Session{
		ID:             sessionID,
		Title:          title,
		UpdatedAt:      fileModifiedMillis(chatPath),
		Provider:       geminiProvider,
		ProjectDirName: projectDirName,
	}, true
}

func firstSubmatch(pattern *regexp.Regexp, text string) string {
	match := pattern.FindStringSubmatch(text)
	if len(match) < 2 {
		return ""
	}
	return match[1]
}
