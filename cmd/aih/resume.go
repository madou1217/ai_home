package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/appstate"
	"github.com/madou1217/ai_home/internal/sessionscan/sessionread"
)

type resumeOptions struct {
	provider      string
	account       string
	limit         int
	limitExplicit bool
	json          bool
	help          bool
	query         string
}

type resumeTurn struct {
	Role string // "user" | "assistant"
	Text string
}

type resumeSession struct {
	ID             string       `json:"id"`
	Provider       string       `json:"provider"`
	AccountRef     string       `json:"accountRef,omitempty"`
	Title          string       `json:"title"`
	ProjectPath    string       `json:"projectPath"`
	ProjectDirName string       `json:"projectDirName"`
	UpdatedAt      int64        `json:"updatedAt"`
	Preview        string       `json:"preview,omitempty"`
	Model          string       `json:"-"`
	MsgCount       int          `json:"-"`
	Turns          []resumeTurn `json:"-"`
	PreviewLoaded  bool         `json:"-"`
}

type resumeIndexStats struct {
	TotalIndexed  int
	ProviderCount int
	Daily7        []float64
	Total7d       int
	WindowLabel   string
}

var resumeProviderPriority = []string{
	"codebuddy", "codebuddycn", "codex", "claude", "gemini", "agy",
	"opencode", "grok", "kimi", "kiro", "cline", "qoder", "qodercn",
	"zcode", "workbuddy", "workbuddycn",
}

func runResume(ctx context.Context, arguments []string, runtime commandRuntime) (bool, error) {
	if len(arguments) == 0 || arguments[0] != "resume" {
		return false, nil
	}
	options, err := parseResumeOptions(arguments[1:])
	if err != nil {
		return true, err
	}
	if options.help {
		writeResumeHelp(runtime)
		return true, nil
	}
	home, err := resolveAIHome(runtime)
	if err != nil {
		return true, err
	}
	if !options.json && !options.limitExplicit && terminalInteractive(runtime.stdin, runtime.stdout) && readEnv(runtime.lookupEnv, "AIH_TUI") != "0" {
		options.limit = 200
	}
	sessions, idxStats, err := listResumeSessionsWithStats(ctx, home, options)
	if err != nil {
		return true, err
	}
	if options.json {
		attachResumePreviews(ctx, sessions, home, runtime)
		encoded, err := json.MarshalIndent(map[string]any{"ok": true, "sessions": sessions}, "", "  ")
		if err != nil {
			return true, err
		}
		_, _ = fmt.Fprintln(runtime.stdout, string(encoded))
		return true, nil
	}
	if len(sessions) == 0 {
		_, _ = fmt.Fprintln(runtime.stderr, "[aih] 没找到会话。试试 aih <cli> sessions --history 或 aih <cli> resume <id>")
		return true, &cliExitError{code: 1}
	}
	cwd, _ := os.Getwd()
	var picked *resumeSession
	if terminalInteractive(runtime.stdin, runtime.stdout) && readEnv(runtime.lookupEnv, "AIH_TUI") != "0" {
		chosen, handled, pickErr := runResumeInteractivePicker(ctx, runtime, home, sessions, idxStats, cwd, options)
		if handled {
			if pickErr != nil {
				return true, pickErr
			}
			if chosen == nil {
				return true, nil
			}
			picked = chosen
		}
	}
	if picked == nil {
		attachResumePreviews(ctx, sessions, home, runtime)
		if !renderResumeListHUD(runtime, sessions, cwd) {
			_, _ = fmt.Fprintln(runtime.stdout, "\x1b[36m[aih]\x1b[0m 选择要续聊的会话（回车 = 第一条，q 退出）：")
			_, _ = fmt.Fprintln(runtime.stdout)
			_, _ = fmt.Fprintln(runtime.stdout, formatResumeList(sessions, cwd))
			_, _ = fmt.Fprintln(runtime.stdout)
			_, _ = fmt.Fprint(runtime.stdout, "> ")
		}
		reader := bufio.NewReader(runtime.stdin)
		answer, _ := reader.ReadString(byte(10))
		answer = strings.TrimSpace(answer)
		if strings.EqualFold(answer, "q") {
			return true, nil
		}
		picked = pickResumeSession(sessions, answer)
		if picked == nil {
			_, _ = fmt.Fprintln(runtime.stderr, "[aih] 没有匹配的会话")
			return true, &cliExitError{code: 1}
		}
	}
	ofReleaseTerminalLeaseForExec(runtime.stdout)
	launchArgs := []string{picked.Provider}
	if options.account != "" {
		launchArgs = append(launchArgs, options.account)
	}
	launchArgs = append(launchArgs, "resume", picked.ID)
	_, _ = fmt.Fprintf(runtime.stdout, "\x1b[36m[aih]\x1b[0m %s resume %s\n", picked.Provider, picked.ID)
	executable, err := os.Executable()
	if err != nil {
		return true, err
	}
	command := exec.CommandContext(ctx, executable, launchArgs...)
	command.Stdin = runtime.stdin
	command.Stdout = runtime.stdout
	command.Stderr = runtime.stderr
	command.Env = os.Environ()
	handoffTerminalActivity()
	return true, command.Run()
}

func parseResumeOptions(args []string) (resumeOptions, error) {
	options := resumeOptions{limit: 20}
	rest := make([]string, 0, len(args))
	for index := 0; index < len(args); index++ {
		token := strings.TrimSpace(args[index])
		switch token {
		case "--provider":
			if index+1 >= len(args) {
				return options, errors.New("--provider requires a value")
			}
			index++
			options.provider = strings.ToLower(strings.TrimSpace(args[index]))
		case "--account":
			if index+1 >= len(args) {
				return options, errors.New("--account requires a value")
			}
			index++
			options.account = strings.TrimSpace(args[index])
		case "--limit":
			if index+1 >= len(args) {
				return options, errors.New("--limit requires a value")
			}
			index++
			value, err := strconv.Atoi(strings.TrimSpace(args[index]))
			if err != nil || value < 1 {
				return options, errors.New("--limit must be a positive number")
			}
			options.limit = value
			options.limitExplicit = true
		case "--json":
			options.json = true
		case "--help", "-h", "help":
			options.help = true
		default:
			if strings.HasPrefix(token, "-") {
				return options, fmt.Errorf("unknown option: %s", token)
			}
			rest = append(rest, token)
		}
	}
	options.query = strings.TrimSpace(strings.Join(rest, " "))
	return options, nil
}

func listResumeSessions(ctx context.Context, home string, options resumeOptions) ([]resumeSession, error) {
	sessions, _, err := listResumeSessionsWithStats(ctx, home, options)
	return sessions, err
}

func listResumeSessionsWithStats(ctx context.Context, home string, options resumeOptions) ([]resumeSession, resumeIndexStats, error) {
	stats := resumeIndexStats{Daily7: make([]float64, 7)}
	path, err := appstate.DatabasePath(home)
	if err != nil {
		return nil, stats, err
	}
	db, err := appstate.OpenReadOnly(ctx, path)
	if err != nil {
		return nil, stats, err
	}
	defer db.Close()
	query := "SELECT provider, account_ref, project_path, project_dir_name, session_id, title, updated_at_ms FROM session_index"
	args := []any{}
	if options.provider != "" {
		query += " WHERE provider = ?"
		args = append(args, options.provider)
	}
	query += " ORDER BY updated_at_ms DESC"
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "no such table") {
			return nil, stats, nil
		}
		return nil, stats, err
	}
	defer rows.Close()

	now := time.Now()
	todayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	seenProv := make(map[string]bool)
	byID := map[string]resumeSession{}
	for rows.Next() {
		var provider, accountRef, projectPath, projectDirName, sessionID, title string
		var updatedAt int64
		if err := rows.Scan(&provider, &accountRef, &projectPath, &projectDirName, &sessionID, &title, &updatedAt); err != nil {
			return nil, stats, err
		}
		sessionID = strings.TrimSpace(sessionID)
		if sessionID == "" {
			continue
		}
		if provider != "" {
			seenProv[strings.ToLower(provider)] = true
		}
		existing, exists := byID[sessionID]
		if !exists || resumePriority(provider) < resumePriority(existing.Provider) {
			byID[sessionID] = resumeSession{
				ID: sessionID, Provider: provider, AccountRef: strings.TrimSpace(accountRef),
				Title: strings.TrimSpace(title), ProjectPath: strings.TrimSpace(projectPath),
				ProjectDirName: strings.TrimSpace(projectDirName), UpdatedAt: updatedAt,
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, stats, err
	}
	stats.TotalIndexed = len(byID)
	stats.ProviderCount = len(seenProv)

	sessions := make([]resumeSession, 0, len(byID))
	var latestUpdated int64
	for _, session := range byID {
		if session.UpdatedAt > latestUpdated {
			latestUpdated = session.UpdatedAt
		}
		if session.UpdatedAt > 0 {
			ts := time.UnixMilli(session.UpdatedAt).In(now.Location())
			dayDiff := int(todayStart.Sub(time.Date(ts.Year(), ts.Month(), ts.Day(), 0, 0, 0, 0, now.Location())).Hours() / 24)
			if dayDiff >= 0 && dayDiff < 7 {
				stats.Daily7[6-dayDiff]++
				stats.Total7d++
			}
		}
		if options.query != "" {
			needle := strings.ToLower(options.query)
			if !strings.Contains(strings.ToLower(session.ID), needle) &&
				!strings.Contains(strings.ToLower(session.Title), needle) &&
				!strings.Contains(strings.ToLower(session.Provider), needle) {
				continue
			}
		}
		sessions = append(sessions, session)
	}
	stats.WindowLabel = "近 7 天"
	// 若近 7 天无新索引记录，则自动锚定到最近一次活跃日往前 7 天，展示真实历史活跃波形并标明日期区间
	if stats.Total7d == 0 && latestUpdated > 0 {
		anchorTS := time.UnixMilli(latestUpdated).In(now.Location())
		anchorDay := time.Date(anchorTS.Year(), anchorTS.Month(), anchorTS.Day(), 0, 0, 0, 0, now.Location())
		stats.Daily7 = make([]float64, 7)
		for _, session := range byID {
			if session.UpdatedAt <= 0 {
				continue
			}
			ts := time.UnixMilli(session.UpdatedAt).In(now.Location())
			dayDiff := int(anchorDay.Sub(time.Date(ts.Year(), ts.Month(), ts.Day(), 0, 0, 0, 0, now.Location())).Hours() / 24)
			if dayDiff >= 0 && dayDiff < 7 {
				stats.Daily7[6-dayDiff]++
				stats.Total7d++
			}
		}
		startDay := anchorDay.AddDate(0, 0, -6)
		stats.WindowLabel = fmt.Sprintf("%s~%s", startDay.Format("01-02"), anchorDay.Format("01-02"))
	}
	cwd, _ := os.Getwd()
	sort.SliceStable(sessions, func(left, right int) bool {
		leftHere := sameResumePath(sessions[left].ProjectPath, cwd)
		rightHere := sameResumePath(sessions[right].ProjectPath, cwd)
		if leftHere != rightHere {
			return leftHere
		}
		return sessions[left].UpdatedAt > sessions[right].UpdatedAt
	})
	if options.limit > 0 && len(sessions) > options.limit {
		sessions = sessions[:options.limit]
	}
	return sessions, stats, nil
}

func resumePriority(provider string) int {
	for index, candidate := range resumeProviderPriority {
		if candidate == provider {
			return index
		}
	}
	return len(resumeProviderPriority)
}

func sameResumePath(left, right string) bool {
	return strings.TrimRight(filepath.Clean(left), "/") == strings.TrimRight(filepath.Clean(right), "/")
}

func formatResumeList(sessions []resumeSession, cwd string) string {
	lines := make([]string, 0, len(sessions)*2)
	for index, session := range sessions {
		marker := " "
		if sameResumePath(session.ProjectPath, cwd) {
			marker = "◆"
		}
		title := session.Title
		if title == "" {
			title = "(无标题)"
		}
		when := formatResumeRelativeTime(session.UpdatedAt)
		line := fmt.Sprintf("%2d %s %-10s %s", index+1, marker, session.Provider, title)
		if when != "" {
			line += "  · " + when
		}
		lines = append(lines, line)
		preview := strings.TrimSpace(session.Preview)
		if preview != "" {
			lines = append(lines, "     "+session.ID+"  "+preview)
		} else {
			lines = append(lines, "     "+session.ID+"  "+session.ProjectPath)
		}
	}
	return strings.Join(lines, string(rune(10)))
}

func formatResumeRelativeTime(updatedAt int64) string {
	if updatedAt <= 0 {
		return ""
	}
	diff := time.Now().UnixMilli() - updatedAt
	if diff < 0 {
		return "刚刚"
	}
	minute := int64(60 * 1000)
	hour := 60 * minute
	day := 24 * hour
	switch {
	case diff < minute:
		return "刚刚"
	case diff < hour:
		return fmt.Sprintf("%d 分钟前", diff/minute)
	case diff < day:
		return fmt.Sprintf("%d 小时前", diff/hour)
	case diff < 7*day:
		return fmt.Sprintf("%d 天前", diff/day)
	default:
		return time.UnixMilli(updatedAt).Format("2006-01-02")
	}
}

func pickResumeSession(sessions []resumeSession, answer string) *resumeSession {
	if len(sessions) == 0 {
		return nil
	}
	text := strings.TrimSpace(answer)
	if text == "" {
		return &sessions[0]
	}
	if index, err := strconv.Atoi(text); err == nil {
		if index > 0 && index <= len(sessions) {
			return &sessions[index-1]
		}
		return nil
	}
	lower := strings.ToLower(text)
	for index := range sessions {
		if sessions[index].ID == text {
			return &sessions[index]
		}
	}
	for index := range sessions {
		if strings.HasPrefix(strings.ToLower(sessions[index].ID), lower) {
			return &sessions[index]
		}
	}
	for index := range sessions {
		if strings.Contains(strings.ToLower(sessions[index].Title), lower) {
			return &sessions[index]
		}
	}
	return nil
}

func attachResumePreviews(ctx context.Context, sessions []resumeSession, home string, runtime commandRuntime) {
	if len(sessions) == 0 {
		return
	}
	hostHome := strings.TrimSpace(readEnv(runtime.lookupEnv, "HOME"))
	if hostHome == "" {
		hostHome, _ = runtime.userHomeDir()
	}
	options := sessionread.Options{HostHomeDir: hostHome, AIHomeDir: home}
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for index := range sessions {
		if ctx.Err() != nil {
			break
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(i int) {
			defer func() { <-sem; wg.Done() }()
			snapshot, err := sessionread.ReadMessagesSnapshot(ctx, options, sessions[i].Provider, sessions[i].ID, sessions[i].ProjectDirName)
			if err != nil {
				return
			}
			sessions[i].Preview = resumePreviewFromMessages(snapshot.Messages)
		}(index)
	}
	wg.Wait()
}

var resumeHTMLTag = regexp.MustCompile("<[^>]+>")

// readResumeFastPreview 毫秒级读取会话尾部对话与模型信息：
// 对 Claude / CodeBuddy / WorkBuddy 等超大 JSONL（数 MB）直接 seek 读取尾部 256KB（< 2ms），
// 其余 Provider 无缝回退 sessionread.ReadMessagesSnapshot。
func readResumeFastPreview(ctx context.Context, opts sessionread.Options, sess resumeSession) (preview, model string, msgCount int, turns []resumeTurn, ok bool) {
	if path := locateResumeJSONLPath(opts, sess); path != "" {
		if p, m, c, t, parsed := parseResumeJSONLTail(path, 256*1024); parsed {
			return p, m, c, t, true
		}
	}
	sctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	snap, err := sessionread.ReadMessagesSnapshot(sctx, opts, sess.Provider, sess.ID, sess.ProjectDirName)
	if err != nil {
		return "", "", 0, nil, false
	}
	p, m, c, t := extractResumeRichPreview(snap.Messages)
	return p, m, c, t, true
}

func locateResumeJSONLPath(opts sessionread.Options, sess resumeSession) string {
	sid := strings.TrimSpace(sess.ID)
	if sid == "" {
		return ""
	}
	prov := strings.ToLower(strings.TrimSpace(sess.Provider))
	dirName := strings.TrimSpace(sess.ProjectDirName)
	candidates := make([]string, 0, 8)
	add := func(parts ...string) {
		for _, p := range parts {
			if p == "" {
				return
			}
		}
		candidates = append(candidates, filepath.Join(parts...))
	}
	switch prov {
	case "claude":
		if dirName != "" {
			add(opts.HostHomeDir, ".claude", "projects", dirName, sid+".jsonl")
			if sess.AccountRef != "" && opts.AIHomeDir != "" {
				add(opts.AIHomeDir, "run", "auth-projections", "claude", sess.AccountRef, ".claude", "projects", dirName, sid+".jsonl")
			}
		}
	case "codebuddy", "codebuddycn", "workbuddy", "workbuddycn":
		dirs := map[string][]string{
			"codebuddy":   {".codebuddy", ".codebuddy-cn"},
			"codebuddycn": {".codebuddy-cn", ".codebuddy"},
			"workbuddy":   {".workbuddy", ".workbuddy-cn", ".codebuddy"},
			"workbuddycn": {".workbuddy-cn", ".workbuddy", ".codebuddy-cn"},
		}[prov]
		for _, d := range dirs {
			if dirName != "" {
				add(opts.HostHomeDir, d, "projects", dirName, sid+".jsonl")
				if sess.AccountRef != "" && opts.AIHomeDir != "" {
					add(opts.AIHomeDir, "run", "auth-projections", prov, sess.AccountRef, d, "projects", dirName, sid+".jsonl")
				}
			}
		}
	}
	for _, c := range candidates {
		if info, err := os.Stat(c); err == nil && !info.IsDir() && info.Size() > 0 {
			return c
		}
	}
	return ""
}

func parseResumeJSONLTail(path string, maxBytes int64) (preview, model string, msgCount int, turns []resumeTurn, ok bool) {
	f, err := os.Open(path)
	if err != nil {
		return "", "", 0, nil, false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.Size() == 0 {
		return "", "", 0, nil, false
	}
	start := int64(0)
	if info.Size() > maxBytes {
		start = info.Size() - maxBytes
	}
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return "", "", 0, nil, false
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxBytes))
	if err != nil || len(raw) == 0 {
		return "", "", 0, nil, false
	}
	lines := strings.Split(string(raw), "\n")
	if start > 0 && len(lines) > 1 {
		lines = lines[1:] // 丢弃可能截断的首行残片
	}

	var collected []resumeTurn
	tailMsgs := 0
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" || line[0] != '{' {
			continue
		}
		var rec map[string]any
		if json.Unmarshal([]byte(line), &rec) != nil {
			continue
		}
		role, text, mdl := extractTailRecordTurn(rec)
		if model == "" && mdl != "" {
			model = mdl
		}
		if role != "user" && role != "assistant" {
			continue
		}
		tailMsgs++
		text = strings.TrimSpace(resumeHTMLTag.ReplaceAllString(text, " "))
		text = strings.Join(strings.Fields(text), " ")
		if text == "" || isResumeBoilerplateText(text) {
			continue
		}
		if preview == "" && role == "user" {
			r := []rune(text)
			if len(r) > 80 {
				preview = string(r[:80])
			} else {
				preview = text
			}
		}
		if len(collected) < 4 {
			r := []rune(text)
			if len(r) > 140 {
				text = string(r[:140]) + "…"
			}
			collected = append(collected, resumeTurn{Role: role, Text: text})
		}
	}
	if len(collected) == 0 && model == "" {
		return "", "", 0, nil, false
	}
	if preview == "" && len(collected) > 0 {
		preview = collected[0].Text
	}
	turns = make([]resumeTurn, len(collected))
	for i := range collected {
		turns[i] = collected[len(collected)-1-i]
	}
	if start > 0 && tailMsgs > 0 {
		// 大文件按字节比例给出保守消息估算（仅展示下限），小文件则是精确条数
		est := int(int64(tailMsgs) * info.Size() / maxInt64(1, int64(len(raw))))
		if est > tailMsgs {
			tailMsgs = est
		}
	}
	return preview, model, tailMsgs, turns, true
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

func extractTailRecordTurn(rec map[string]any) (role, text, model string) {
	if m, _ := rec["model"].(string); strings.TrimSpace(m) != "" {
		model = strings.TrimSpace(m)
	}
	if msgObj, ok := rec["message"].(map[string]any); ok {
		if m, _ := msgObj["model"].(string); model == "" && strings.TrimSpace(m) != "" {
			model = strings.TrimSpace(m)
		}
		if r, _ := msgObj["role"].(string); r != "" {
			role = strings.ToLower(strings.TrimSpace(r))
		}
		text = flattenResumeContent(msgObj["content"])
	}
	if role == "" {
		if r, _ := rec["role"].(string); r != "" {
			role = strings.ToLower(strings.TrimSpace(r))
		} else if t, _ := rec["type"].(string); strings.EqualFold(t, "user") || strings.EqualFold(t, "assistant") {
			role = strings.ToLower(t)
		}
	}
	if text == "" {
		text = flattenResumeContent(rec["content"])
	}
	return role, text, model
}

func flattenResumeContent(content any) string {
	switch v := content.(type) {
	case string:
		return v
	case []any:
		var parts []string
		for _, item := range v {
			obj, ok := item.(map[string]any)
			if !ok {
				continue
			}
			typ, _ := obj["type"].(string)
			if typ == "text" || typ == "input_text" || typ == "output_text" || typ == "" {
				if txt, _ := obj["text"].(string); strings.TrimSpace(txt) != "" {
					parts = append(parts, txt)
				}
			}
		}
		return strings.Join(parts, " ")
	}
	return ""
}

func isResumeBoilerplateText(text string) bool {
	low := strings.ToLower(strings.TrimSpace(text))
	return strings.HasPrefix(low, "caveat: the messages below were generated by the user while running local commands") ||
		strings.HasPrefix(low, "the messages below were generated by the user while running local commands")
}

func extractResumeRichPreview(messages []json.RawMessage) (preview, model string, msgCount int, turns []resumeTurn) {
	msgCount = len(messages)
	var collected []resumeTurn
	for index := len(messages) - 1; index >= 0; index-- {
		var message sessionread.Message
		if json.Unmarshal(messages[index], &message) != nil {
			continue
		}
		if model == "" && strings.TrimSpace(message.Model) != "" {
			model = strings.TrimSpace(message.Model)
		}
		role := strings.ToLower(strings.TrimSpace(message.Role))
		if role != "user" && role != "assistant" {
			continue
		}
		text := strings.TrimSpace(resumeHTMLTag.ReplaceAllString(message.Content, " "))
		text = strings.Join(strings.Fields(text), " ")
		if text == "" || isResumeBoilerplateText(text) {
			continue
		}
		if preview == "" && role == "user" {
			runes := []rune(text)
			if len(runes) > 80 {
				preview = string(runes[:80])
			} else {
				preview = text
			}
		}
		if len(collected) < 4 {
			runes := []rune(text)
			if len(runes) > 140 {
				text = string(runes[:140]) + "…"
			}
			collected = append(collected, resumeTurn{Role: role, Text: text})
		}
		if len(collected) >= 4 && preview != "" && model != "" {
			break
		}
	}
	if preview == "" && len(collected) > 0 {
		preview = collected[0].Text
	}
	// 逆序恢复为从早到晚的自然对话时间线
	turns = make([]resumeTurn, len(collected))
	for i := range collected {
		turns[i] = collected[len(collected)-1-i]
	}
	return preview, model, msgCount, turns
}

func resumePreviewFromMessages(messages []json.RawMessage) string {
	preview, _, _, _ := extractResumeRichPreview(messages)
	return preview
}

func writeResumeHelp(runtime commandRuntime) {
	helpOut, helpDone := ofHelpOutput(runtime.stdout)
	defer helpDone()
	runtime.stdout = helpOut
	_, _ = fmt.Fprintln(runtime.stdout, "aih resume — 跨 provider 选择一段会话并续聊")
	_, _ = fmt.Fprintln(runtime.stdout)
	_, _ = fmt.Fprintln(runtime.stdout, "用法：")
	_, _ = fmt.Fprintln(runtime.stdout, "  aih resume                    列出最近会话（当前目录的项目排前面）")
	_, _ = fmt.Fprintln(runtime.stdout, "  aih resume <关键词>           按标题 / id 片段过滤")
	_, _ = fmt.Fprintln(runtime.stdout, "  aih resume --provider codex   只看某个 provider")
	_, _ = fmt.Fprintln(runtime.stdout, "  aih resume --account 2        指定账号（默认账号可续聊任意会话）")
	_, _ = fmt.Fprintln(runtime.stdout, "  aih resume --json             只输出候选，不启动（给脚本用）")
	_, _ = fmt.Fprintln(runtime.stdout)
	_, _ = fmt.Fprintln(runtime.stdout, "交互按键：↑↓ 选择 · Tab 切换 Provider · / 搜索 · y 复制续聊命令 · Enter 续聊 · q 退出。")
}
