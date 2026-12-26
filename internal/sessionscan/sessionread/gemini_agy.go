package sessionread

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/providerstorage/providerroot"
	"github.com/madou1217/ai_home/internal/runtime/regularnativefile"
	"github.com/madou1217/ai_home/internal/sessionscan/legacy"
)

var (
	agyUserRequestPattern   = regexp.MustCompile(`(?s)<USER_REQUEST>\s*(.*?)\s*</USER_REQUEST>`)
	agySettingsBlockPattern = regexp.MustCompile(`(?is)<USER_SETTINGS_CHANGE>\s*(.*?)\s*</USER_SETTINGS_CHANGE>`)
	agyModelSelectPattern   = regexp.MustCompile(`(?is)changed setting ` + "`Model Selection`" + ` from .*? to (.*?)(?:\.\s+No need to comment|\.\s+If reporting|$)`)
	agySystemBlockPattern   = regexp.MustCompile(`(?is)<SYSTEM_MESSAGE>\s*(.*?)\s*(?:</SYSTEM_MESSAGE>|$)`)
	agyContentEqPattern     = regexp.MustCompile(`(?s)\bcontent=(.+)$`)
	agyInternalNoticeRegex  = regexp.MustCompile(`(?is)(?:not actually sent by the user|^\s*\[Notice\]|subagents?.{0,60}(?:stopped|revived|background task))`)
	agyFileURIPathPattern   = regexp.MustCompile(`(?i)File Path:\s*` + "`file://([^`]+)`")
	agyFileLinePathPattern  = regexp.MustCompile(`(?i)File Path:\s*([^\n]+)`)
)

// ReadGeminiProjectNameMappings 读取 ~/.gemini/projects.json 里的路径->显示名映射。
func ReadGeminiProjectNameMappings(hostHome string) map[string]string {
	home := strings.TrimSpace(hostHome)
	if home == "" {
		return nil
	}
	raw, err := regularnativefile.ReadLimited(filepath.Join(home, providerroot.ConfigDir("gemini"), "projects.json"), 4<<20)
	if err != nil {
		return nil
	}
	var payload struct {
		Projects map[string]string `json:"projects"`
	}
	if json.Unmarshal(raw, &payload) != nil || len(payload.Projects) == 0 {
		return nil
	}
	return payload.Projects
}

// ApplyProjectNameMappings 对所有项目应用 ~/.gemini/projects.json 的友好名称覆盖。
func ApplyProjectNameMappings(projects []Project, mappings map[string]string) []Project {
	if len(projects) == 0 || len(mappings) == 0 {
		return projects
	}
	normalizeKey := func(p string) string {
		r := strings.NewReplacer("/", "", "_", "")
		return r.Replace(p)
	}
	for i := range projects {
		projPath := projects[i].Path
		if projPath == "" {
			continue
		}
		if mapped, ok := mappings[projPath]; ok && strings.TrimSpace(mapped) != "" {
			projects[i].Name = mapped
			continue
		}
		targetNorm := normalizeKey(projPath)
		for mapPath, mapName := range mappings {
			if targetNorm == normalizeKey(mapPath) && strings.TrimSpace(mapName) != "" {
				projects[i].Name = mapName
				break
			}
		}
	}
	return projects
}

// ListGeminiProjects 扫描 ~/.gemini/tmp/<project>/chats 下的会话项目。
func ListGeminiProjects(hostHome string) []Project {
	return listGeminiProjects(context.Background(), hostHome)
}

func listGeminiProjects(ctx context.Context, hostHome string) []Project {
	home := strings.TrimSpace(hostHome)
	if home == "" {
		return []Project{}
	}
	raw := legacy.ReadGeminiProjectsContext(ctx, home)
	out := make([]Project, 0, len(raw))
	for _, p := range raw {
		sessions := make([]Session, 0, len(p.Sessions))
		for _, s := range p.Sessions {
			sessions = append(sessions, Session{
				ID:             s.ID,
				Title:          s.Title,
				UpdatedAt:      s.UpdatedAt,
				Provider:       s.Provider,
				ProjectDirName: s.ProjectDirName,
			})
		}
		out = append(out, Project{
			ID:       p.ID,
			Name:     p.Name,
			Path:     p.Path,
			Sessions: sessions,
			Provider: p.Provider,
		})
	}
	return out
}

// ResolveGeminiSessionPath 定位 Gemini 会话文件（.json 或 .jsonl），存在多文件时选取最新 mtimeMs。
func ResolveGeminiSessionPath(hostHome, sessionID, projectDirName string) string {
	return resolveGeminiSessionPath(context.Background(), hostHome, sessionID, projectDirName)
}

func resolveGeminiSessionPath(ctx context.Context, hostHome, sessionID, projectDirName string) string {
	home := strings.TrimSpace(hostHome)
	sid := strings.TrimSpace(sessionID)
	if home == "" || !IsSafePathSegment(sid) {
		return ""
	}
	tmpDir := filepath.Join(home, providerroot.ConfigDir("gemini"), "tmp")
	if !dirExists(tmpDir) {
		return ""
	}

	readFileSessionID := func(filePath string) string {
		if strings.Contains(filepath.Base(filePath), sid) {
			return sid
		}
		if strings.HasSuffix(filePath, ".jsonl") {
			found := ""
			regularnativefile.ScanMetadataLines(ctx, filePath, 2<<20, func(line []byte) bool {
				var rec struct {
					SessionID string `json:"sessionId"`
				}
				if json.Unmarshal(line, &rec) == nil && strings.TrimSpace(rec.SessionID) != "" {
					found = strings.TrimSpace(rec.SessionID)
				}
				return false
			})
			return found
		}
		raw, err := regularnativefile.ReadLimited(filePath, 32<<20)
		if err != nil {
			return ""
		}
		var doc struct {
			SessionID string `json:"sessionId"`
		}
		if json.Unmarshal(raw, &doc) == nil {
			return strings.TrimSpace(doc.SessionID)
		}
		return ""
	}

	bestPath := ""
	bestMtime := int64(-1)
	considerDir := func(chatsDir string) {
		entries, err := os.ReadDir(chatsDir)
		if err != nil {
			return
		}
		for _, entry := range entries {
			if ctx.Err() != nil {
				return
			}
			if entry.IsDir() {
				continue
			}
			name := entry.Name()
			if !strings.HasSuffix(name, ".json") && !strings.HasSuffix(name, ".jsonl") {
				continue
			}
			fp := filepath.Join(chatsDir, name)
			if readFileSessionID(fp) != sid {
				continue
			}
			_, mtime, ok := fileSizeAndMtimeMs(fp)
			if !ok {
				continue
			}
			if mtime > bestMtime {
				bestMtime = mtime
				bestPath = fp
			}
		}
	}

	if projDir := strings.TrimSpace(projectDirName); projDir != "" {
		if !IsSafePathSegment(projDir) {
			return ""
		}
		considerDir(filepath.Join(tmpDir, projDir, "chats"))
		return bestPath
	}

	entries, err := os.ReadDir(tmpDir)
	if err != nil {
		return ""
	}
	for _, entry := range entries {
		if ctx.Err() != nil {
			return ""
		}
		if !entry.IsDir() || !IsSafePathSegment(entry.Name()) {
			continue
		}
		considerDir(filepath.Join(tmpDir, entry.Name(), "chats"))
	}
	return bestPath
}

// ReadGeminiMessages 读取并转换 Gemini .json / .jsonl 会话记录。
func ReadGeminiMessages(hostHome, sessionID, projectDirName string) ([]Message, int64, bool, error) {
	filePath := ResolveGeminiSessionPath(hostHome, sessionID, projectDirName)
	if filePath == "" {
		return nil, 0, false, nil
	}
	size, _, ok := fileSizeAndMtimeMs(filePath)
	if !ok {
		return nil, 0, false, nil
	}

	if strings.HasSuffix(filePath, ".jsonl") {
		messages := make([]Message, 0, 32)
		err := forEachJSONLLine(filePath, func(line []byte) bool {
			var rec map[string]any
			if json.Unmarshal(line, &rec) == nil {
				appendGeminiRecord(&messages, rec)
			}
			return true
		})
		if err != nil {
			return nil, 0, true, err
		}
		return messages, size, true, nil
	}

	raw, err := os.ReadFile(filePath)
	if err != nil {
		return nil, 0, true, err
	}
	var doc struct {
		Messages []map[string]any `json:"messages"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, 0, true, err
	}
	messages := make([]Message, 0, len(doc.Messages))
	for _, rec := range doc.Messages {
		appendGeminiRecord(&messages, rec)
	}
	return messages, size, true, nil
}

func appendGeminiRecord(messages *[]Message, rec map[string]any) {
	if rec == nil {
		return
	}
	recType := stringFromAny(rec["type"])
	ts := stringFromAny(rec["timestamp"])
	switch recType {
	case "user":
		text := normalizeGeminiTextContent(rec["content"])
		if text != "" {
			*messages = append(*messages, Message{
				Role:      "user",
				Content:   text,
				Timestamp: ts,
			})
		}
	case "gemini":
		blocks := geminiRecordToBlocks(rec)
		rendered := renderProviderBlocks(blocks)
		if rendered == "" {
			return
		}
		*messages = append(*messages, Message{
			Role:      "assistant",
			Content:   rendered,
			Model:     NormalizeMessageModel(stringFromAny(rec["model"])),
			Timestamp: ts,
		})
	}
}

func normalizeGeminiTextContent(content any) string {
	switch typed := content.(type) {
	case string:
		return compactMultilineText(typed)
	case []any:
		parts := make([]string, 0, len(typed))
		for _, item := range typed {
			obj, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if text := compactMultilineText(stringFromAny(obj["text"])); text != "" {
				parts = append(parts, text)
				continue
			}
			if obj["inlineData"] != nil {
				parts = append(parts, "[Image]")
				continue
			}
			if fd, ok := obj["fileData"].(map[string]any); ok {
				if uri := compactMultilineText(stringFromAny(fd["fileUri"])); uri != "" {
					parts = append(parts, "[File: "+uri+"]")
				}
			}
		}
		return strings.TrimSpace(strings.Join(parts, "\n"))
	default:
		return ""
	}
}

func geminiRecordToBlocks(rec map[string]any) []map[string]any {
	blocks := make([]map[string]any, 0, 8)
	if thoughts, ok := rec["thoughts"].([]any); ok {
		for _, t := range thoughts {
			tobj, ok := t.(map[string]any)
			if !ok {
				continue
			}
			desc := compactMultilineText(stringFromAny(tobj["description"]))
			if desc == "" {
				continue
			}
			blocks = append(blocks, map[string]any{
				"type":  "reasoning",
				"title": compactMultilineText(stringFromAny(tobj["subject"])),
				"text":  desc,
			})
		}
	}
	if text := normalizeGeminiTextContent(rec["content"]); text != "" {
		blocks = append(blocks, map[string]any{"type": "text", "text": text})
	}
	if calls, ok := rec["toolCalls"].([]any); ok {
		for _, c := range calls {
			cobj, ok := c.(map[string]any)
			if !ok {
				continue
			}
			name := firstNonEmpty(compactMultilineText(stringFromAny(cobj["name"])), compactMultilineText(stringFromAny(cobj["displayName"])), "GeminiTool")
			args := cobj["args"]
			if args == nil {
				args = map[string]any{}
			}
			blocks = append(blocks, map[string]any{
				"type":   "tool_call",
				"name":   name,
				"args":   args,
				"result": normalizeGeminiToolResult(cobj),
			})
		}
	}
	return blocks
}

func normalizeGeminiToolResult(toolCall map[string]any) string {
	if disp := compactMultilineText(stringFromAny(toolCall["resultDisplay"])); disp != "" {
		return disp
	}
	res := toolCall["result"]
	if res == nil {
		return ""
	}
	switch typed := res.(type) {
	case string:
		return compactMultilineText(typed)
	case []any:
		parts := make([]string, 0, len(typed))
		for _, item := range typed {
			if s, ok := item.(string); ok {
				parts = append(parts, s)
			} else {
				raw, _ := json.Marshal(item)
				parts = append(parts, string(raw))
			}
		}
		return compactMultilineText(strings.Join(parts, "\n"))
	default:
		raw, _ := json.Marshal(typed)
		return string(raw)
	}
}

// ListAgyProjects 读取 ~/.gemini/antigravity-cli/aih-session-projects.json 索引与对应 brain transcript。
func ListAgyProjects(hostHome string) []Project {
	return listAgyProjects(context.Background(), hostHome)
}

func listAgyProjects(ctx context.Context, hostHome string) []Project {
	home := strings.TrimSpace(hostHome)
	if home == "" {
		return []Project{}
	}
	// The index is an optional accelerator written by older integrations.
	// Brain directories are the authoritative store: a missing index used to
	// drop every AGY title and leave the inventory on the provider-id fallback.
	index := readAgySessionIndex(home)
	cacheMeta := readAgyConversationCache(home)
	lastBySession := readAgyLastConversations(home)

	seen := make(map[string]bool)
	order := make([]string, 0, len(index)+len(cacheMeta.titles))
	add := func(id string) {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] || !IsSafePathSegment(id) {
			return
		}
		seen[id] = true
		order = append(order, id)
	}
	for id := range index {
		add(id)
	}
	for id := range cacheMeta.titles {
		add(id)
	}
	for _, id := range lastBySession {
		add(id)
	}
	for _, id := range listAgyBrainSessions(home) {
		add(id)
	}
	sort.Strings(order)

	byPath := make(map[string][]Session)
	for _, sid := range order {
		if ctx.Err() != nil {
			return nil
		}
		transcriptPath := ResolveAgySessionPath(home, sid)
		if transcriptPath == "" {
			continue
		}
		title := strings.TrimSpace(cacheMeta.titles[sid])
		if title == "" {
			title = agySessionTitle(ctx, transcriptPath)
		}
		if title == "" || title == "Warmup" {
			continue
		}
		projPath := NormalizeProjectPath(index[sid].ProjectPath)
		if projPath == "" {
			projPath = NormalizeProjectPath(cacheMeta.workspaces[sid])
		}
		if projPath == "" {
			projPath = NormalizeProjectPath(lastBySession[sid])
		}
		if projPath == "" {
			projPath = NormalizeProjectPath(agyWorkspaceFromConversationDB(ctx, home, sid))
		}
		_, mtimeMs, _ := fileSizeAndMtimeMs(transcriptPath)
		entryTs := ToTimestampMs(index[sid].UpdatedAt)
		updatedAt := mtimeMs
		if entryTs > updatedAt {
			updatedAt = entryTs
		}
		byPath[projPath] = append(byPath[projPath], Session{
			ID:        sid,
			Title:     title,
			UpdatedAt: updatedAt,
			Provider:  "agy",
		})
	}

	projects := make([]Project, 0, len(byPath))
	for projPath, sessions := range byPath {
		sort.SliceStable(sessions, func(i, j int) bool {
			return sessions[i].UpdatedAt > sessions[j].UpdatedAt
		})
		name := projectBaseName(projPath)
		if name == "" {
			name = "agy"
		}
		projects = append(projects, Project{
			ID:       "agy-" + encodeBase64StdUnderscore(projPath),
			Name:     name,
			Path:     projPath,
			Sessions: sessions,
			Provider: "agy",
		})
	}
	return projects
}

type agyIndexRecord struct {
	ProjectPath string `json:"projectPath"`
	UpdatedAt   any    `json:"updatedAt"`
}

func readAgySessionIndex(home string) map[string]agyIndexRecord {
	indexPath := filepath.Join(home, providerroot.ConfigDir("agy"), "antigravity-cli", "aih-session-projects.json")
	raw, err := regularnativefile.ReadLimited(indexPath, 16<<20)
	if err != nil {
		return map[string]agyIndexRecord{}
	}
	var index map[string]agyIndexRecord
	if json.Unmarshal(raw, &index) != nil || len(index) == 0 {
		return map[string]agyIndexRecord{}
	}
	return index
}

// readAgyConversationCache reads the CLI's own summary cache. Title is written
// when the CLI renames or settles a conversation; WorkspaceURIs identifies the
// project even when the legacy index is absent.
func readAgyConversationCache(home string) agyConversationCache {
	cache := agyConversationCache{titles: map[string]string{}, workspaces: map[string]string{}}
	path := filepath.Join(home, providerroot.ConfigDir("agy"), "antigravity-cli", "cache", "conversation_metadata.json")
	raw, err := regularnativefile.ReadLimited(path, 16<<20)
	if err != nil {
		return cache
	}
	var doc struct {
		Conversations map[string]struct {
			Summary struct {
				Title         string   `json:"Title"`
				WorkspaceURIs []string `json:"WorkspaceURIs"`
			} `json:"summary"`
		} `json:"conversations"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return cache
	}
	for id, entry := range doc.Conversations {
		sid := strings.TrimSpace(id)
		if sid == "" {
			continue
		}
		if title := strings.TrimSpace(entry.Summary.Title); title != "" {
			cache.titles[sid] = title
		}
		if workspace := firstAgyWorkspaceURI(entry.Summary.WorkspaceURIs); workspace != "" {
			cache.workspaces[sid] = workspace
		}
	}
	return cache
}

func readAgyLastConversations(home string) map[string]string {
	result := map[string]string{}
	path := filepath.Join(home, providerroot.ConfigDir("agy"), "antigravity-cli", "cache", "last_conversations.json")
	raw, err := regularnativefile.ReadLimited(path, 16<<20)
	if err != nil {
		return result
	}
	var doc map[string]string
	if json.Unmarshal(raw, &doc) != nil {
		return result
	}
	for cwd, sid := range doc {
		if id := strings.TrimSpace(sid); id != "" && strings.TrimSpace(cwd) != "" {
			result[id] = strings.TrimSpace(cwd)
		}
	}
	return result
}

func listAgyBrainSessions(home string) []string {
	var ids []string
	for _, root := range agyBrainRoots(home) {
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if entry.IsDir() {
				ids = append(ids, entry.Name())
			}
		}
	}
	return ids
}

func agyBrainRoots(home string) []string {
	return []string{
		filepath.Join(home, filepath.Join(providerroot.NativeRoot("agy")...), "brain"),
		filepath.Join(home, providerroot.ConfigDir("agy"), "antigravity", "brain"),
	}
}

func firstAgyWorkspaceURI(uris []string) string {
	for _, uri := range uris {
		if path := agyFileURIPath(uri); path != "" {
			return path
		}
	}
	return ""
}

func agyFileURIPath(value string) string {
	text := strings.TrimSpace(value)
	text = strings.TrimPrefix(text, "file://")
	if text == "" {
		return ""
	}
	// file:///C:/... -> C:/... on Windows hosts.
	if len(text) > 2 && text[0] == '/' && text[2] == ':' && (text[1] >= 'a' && text[1] <= 'z' || text[1] >= 'A' && text[1] <= 'Z') {
		text = text[1:]
	}
	if strings.HasPrefix(text, "/") || (len(text) > 1 && text[1] == ':') {
		return text
	}
	return ""
}

var agyWorkspaceURI = regexp.MustCompile(`file://([^\x00-\x20"\\]+)`)

type agyWorkspaceMemo struct {
	size, mtime int64
	path        string
}

var agyWorkspaceMemos sync.Map

// agyWorkspaceFromConversationDB reads the workspace URI from the per-session
// conversation DB. This is the only local store that records the cwd for a
// conversation when the legacy index and both caches are missing.
func agyWorkspaceFromConversationDB(ctx context.Context, home, sessionID string) string {
	dbPath := filepath.Join(home, providerroot.ConfigDir("agy"), "antigravity-cli", "conversations", sessionID+".db")
	size, mtime, ok := fileSizeAndMtimeMs(dbPath)
	if !ok {
		return ""
	}
	if cached, hit := agyWorkspaceMemos.Load(dbPath); hit {
		if memo, valid := cached.(agyWorkspaceMemo); valid && memo.size == size && memo.mtime == mtime {
			return memo.path
		}
	}
	readCtx, cancel := context.WithTimeout(ctx, 800*time.Millisecond)
	defer cancel()
	db, ok, err := openReadOnlySQLite(readCtx, dbPath)
	if err != nil || !ok {
		return ""
	}
	defer db.Close()
	var blob []byte
	if err := db.QueryRowContext(readCtx, `SELECT data FROM trajectory_metadata_blob LIMIT 1`).Scan(&blob); err != nil {
		return ""
	}
	path := ""
	for _, match := range agyWorkspaceURI.FindAllSubmatch(blob, -1) {
		candidate := agyFileURIPath("file://" + string(match[1]))
		if candidate == "" {
			continue
		}
		if info, statErr := os.Stat(candidate); statErr == nil && info.IsDir() {
			path = candidate
			break
		}
	}
	agyWorkspaceMemos.Store(dbPath, agyWorkspaceMemo{size: size, mtime: mtime, path: path})
	return path
}

type agyConversationCache struct {
	titles     map[string]string
	workspaces map[string]string
}

// Inventory only needs the first real user input, not the full conversation
// or rendered assistant tool output. Keep the full reader for detail views.
func agySessionTitle(ctx context.Context, path string) string {
	var title string
	regularnativefile.ScanMetadataLines(ctx, path, 16<<20, func(line []byte) bool {
		var rec struct {
			Type    string `json:"type"`
			Content string `json:"content"`
		}
		if json.Unmarshal(line, &rec) != nil || rec.Type != "USER_INPUT" || extractAgySystemMessage(rec.Content) != "" {
			return true
		}
		text := []rune(strings.TrimSpace(extractAgyUserContent(rec.Content)))
		title = string(text[:min(50, len(text))])
		return title == ""
	})
	return title
}

// ResolveAgySessionPath 在 antigravity-cli/brain 与 antigravity/brain 下定位会话 transcript.jsonl。
func ResolveAgySessionPath(hostHome, sessionID string) string {
	home := strings.TrimSpace(hostHome)
	sid := strings.TrimSpace(sessionID)
	if home == "" || !IsSafePathSegment(sid) {
		return ""
	}
	roots := []string{
		filepath.Join(home, filepath.Join(providerroot.NativeRoot("agy")...), "brain"),
		filepath.Join(home, providerroot.ConfigDir("agy"), "antigravity", "brain"),
	}
	for _, root := range roots {
		candidate := filepath.Join(root, sid, ".system_generated", "logs", "transcript.jsonl")
		if fileExistsRegular(candidate) {
			return candidate
		}
	}
	for _, root := range roots {
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
		for _, entry := range entries {
			if !entry.IsDir() || !strings.Contains(entry.Name(), sid) || !IsSafePathSegment(entry.Name()) {
				continue
			}
			candidate := filepath.Join(root, entry.Name(), ".system_generated", "logs", "transcript.jsonl")
			if fileExistsRegular(candidate) {
				return candidate
			}
		}
	}
	return ""
}

// ReadAgyMessages 解析 Antigravity CLI transcript.jsonl 消息列表。
func ReadAgyMessages(hostHome, sessionID string) ([]Message, int64, bool, error) {
	filePath := ResolveAgySessionPath(hostHome, sessionID)
	if filePath == "" {
		return nil, 0, false, nil
	}
	return readAgyMessagesFromFile(filePath)
}

func readAgyMessagesFromFile(filePath string) ([]Message, int64, bool, error) {
	size, _, ok := fileSizeAndMtimeMs(filePath)
	if !ok {
		return nil, 0, false, nil
	}

	messages := make([]Message, 0, 32)
	var assistantParts []string
	assistantTimestamp := ""
	activeModel := ""
	assistantModel := ""

	flushAssistant := func() {
		if len(assistantParts) == 0 {
			return
		}
		combined := strings.TrimSpace(strings.Join(assistantParts, "\n\n"))
		if combined != "" {
			messages = append(messages, Message{
				Role:      "assistant",
				Content:   combined,
				Model:     assistantModel,
				Timestamp: assistantTimestamp,
			})
		}
		assistantParts = nil
		assistantTimestamp = ""
		assistantModel = ""
	}

	err := forEachJSONLLine(filePath, func(line []byte) bool {
		var rec map[string]any
		if json.Unmarshal(line, &rec) != nil {
			return true
		}
		recType := stringFromAny(rec["type"])
		createdAt := stringFromAny(rec["created_at"])

		if recType == "USER_INPUT" {
			rawContent := stringFromAny(rec["content"])
			if extractAgySystemMessage(rawContent) != "" {
				return true
			}
			flushAssistant()
			if selected := extractAgySelectedModel(rawContent); selected != "" {
				activeModel = selected
			}
			if userText := extractAgyUserContent(rawContent); userText != "" {
				messages = append(messages, Message{
					Role:      "user",
					Content:   userText,
					Model:     activeModel,
					Timestamp: createdAt,
				})
			}
			return true
		}

		if assistantTimestamp == "" && createdAt != "" {
			assistantTimestamp = createdAt
			assistantModel = activeModel
		}

		switch recType {
		case "PLANNER_RESPONSE":
			if text := compactMultilineText(stringFromAny(rec["content"])); text != "" {
				assistantParts = append(assistantParts, text)
			}
			if calls, ok := rec["tool_calls"].([]any); ok {
				for _, tc := range calls {
					obj, ok := tc.(map[string]any)
					if !ok {
						continue
					}
					toolName := firstNonEmpty(compactMultilineText(stringFromAny(obj["name"])), "AGYTool")
					argsRaw, _ := json.Marshal(normalizeAgyArgs(obj["args"]))
					assistantParts = append(assistantParts, renderToolBlock(toolName, string(argsRaw), ""))
				}
			}
		case "RUN_COMMAND":
			if text := compactMultilineText(firstNonEmpty(stringFromAny(rec["content"]), stringFromAny(rec["error"]))); text != "" {
				assistantParts = append(assistantParts, renderToolBlock("Terminal", "", text))
			}
		case "VIEW_FILE":
			if text := compactMultilineText(firstNonEmpty(stringFromAny(rec["content"]), stringFromAny(rec["error"]))); text != "" {
				assistantParts = append(assistantParts, renderToolBlock("Read", extractAgyFilePath(text), text))
			}
		case "GREP_SEARCH":
			if text := compactMultilineText(firstNonEmpty(stringFromAny(rec["content"]), stringFromAny(rec["error"]))); text != "" {
				assistantParts = append(assistantParts, renderToolBlock("Grep", "", text))
			}
		case "LIST_DIRECTORY":
			if text := compactMultilineText(firstNonEmpty(stringFromAny(rec["content"]), stringFromAny(rec["error"]))); text != "" {
				assistantParts = append(assistantParts, renderToolBlock("Read", "", text))
			}
		case "CODE_ACTION":
			if text := compactMultilineText(firstNonEmpty(stringFromAny(rec["content"]), stringFromAny(rec["error"]))); text != "" {
				assistantParts = append(assistantParts, renderToolBlock("Edit", "", text))
			}
		case "CHECKPOINT":
			// 内部 checkpoint 标牌不展示
		case "ERROR_MESSAGE":
			if text := compactMultilineText(firstNonEmpty(stringFromAny(rec["error"]), stringFromAny(rec["content"]))); text != "" {
				assistantParts = append(assistantParts, "Error: "+text)
			}
		case "GENERIC", "SYSTEM_MESSAGE":
			rawContent := compactMultilineText(stringFromAny(rec["content"]))
			if rawContent == "" {
				return true
			}
			notice := extractAgySystemMessage(rawContent)
			if notice == "" {
				notice = rawContent
			}
			if !agyInternalNoticeRegex.MatchString(notice) {
				tag := strings.ToLower(recType)
				assistantParts = append(assistantParts, "<"+tag+">\n"+compactMultilineText(notice)+"\n</"+tag+">")
			}
		}
		return true
	})
	if err != nil {
		return nil, 0, true, err
	}
	flushAssistant()
	return messages, size, true, nil
}

func extractAgyUserContent(content string) string {
	trimmed := compactMultilineText(content)
	if match := agyUserRequestPattern.FindStringSubmatch(trimmed); len(match) >= 2 {
		return compactMultilineText(match[1])
	}
	return trimmed
}

func extractAgySelectedModel(content string) string {
	target := content
	if match := agySettingsBlockPattern.FindStringSubmatch(content); len(match) >= 2 {
		target = match[1]
	}
	if match := agyModelSelectPattern.FindStringSubmatch(target); len(match) >= 2 {
		return compactMultilineText(match[1])
	}
	return ""
}

func extractAgySystemMessage(content string) string {
	lower := strings.ToLower(content)
	if !strings.Contains(lower, "<system_message>") || !strings.Contains(lower, "not actually sent by the user") {
		return ""
	}
	body := content
	if match := agySystemBlockPattern.FindStringSubmatch(content); len(match) >= 2 {
		body = match[1]
	}
	if match := agyContentEqPattern.FindStringSubmatch(body); len(match) >= 2 {
		return compactMultilineText(match[1])
	}
	return compactMultilineText(body)
}

func extractAgyFilePath(content string) string {
	if match := agyFileURIPathPattern.FindStringSubmatch(content); len(match) >= 2 {
		return compactMultilineText(match[1])
	}
	if match := agyFileLinePathPattern.FindStringSubmatch(content); len(match) >= 2 {
		return compactMultilineText(match[1])
	}
	return ""
}

func normalizeAgyArgs(raw any) map[string]any {
	obj, ok := raw.(map[string]any)
	if !ok || obj == nil {
		return map[string]any{}
	}
	out := make(map[string]any, len(obj))
	for k, v := range obj {
		if str, ok := v.(string); ok {
			t := strings.TrimSpace(str)
			if len(t) >= 2 && ((t[0] == '"' && t[len(t)-1] == '"') || (t[0] == '\'' && t[len(t)-1] == '\'')) {
				out[k] = t[1 : len(t)-1]
				continue
			}
		}
		out[k] = v
	}
	return out
}
