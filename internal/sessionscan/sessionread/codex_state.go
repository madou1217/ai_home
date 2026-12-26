package sessionread

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"sort"
	"strings"

	"github.com/madou1217/ai_home/internal/adapters/providerstorage/providerroot"
)

// CodexStateSession 是 Codex state_*.sqlite threads 表里的顶层会话。
//
// rollout 文件可能已被删除，但 state DB 仍保留线程元数据；Node 的列表以这份
// 快照为准，Go 的 rollout 扫描需要用它补齐否则会丢会话。
type CodexStateSession struct {
	ID          string
	CWD         string
	Title       string
	UpdatedAtMS int64
	// Model 与 ReasoningEffort 是 Codex 为该线程持久化的最近一轮设置；
	// ss resume 必须沿用它们，而不是当前 config.toml 的默认值。
	Model           string
	ReasoningEffort string
	// ParentID/Subagent 来自 threads.source 的 subagent.thread_spawn；
	// Exec 为 codex exec 的一次性线程，不属于可交互持久会话。
	ParentID   string
	Subagent   bool
	AgentName  string
	Exec       bool
	ThreadKind string
}

// ListCodexStateSessions 读取 ~/.codex/state_*.sqlite 的 threads 表。
//
// 只返回 cwd/title 可用的顶层会话；归档、子代理与已删除账号的线程由调用方
// 用 ReadCodexExcludedThreadIDs 再过滤。读不到任一 state DB 时返回 nil。
func ListCodexStateSessions(ctx context.Context, hostHome string) []CodexStateSession {
	return listCodexStateSessions(ctx, []string{hostHome})
}

// Projected homes often link to the host database. Deduplicate per scan, not
// per home. Visit the host first to preserve tie-breaking between accounts.
func listCodexStateSessions(ctx context.Context, homes []string) []CodexStateSession {
	seenPaths := make(map[string]bool)
	byID := make(map[string]CodexStateSession)
	for _, home := range homes {
		home = strings.TrimSpace(home)
		if home == "" {
			continue
		}
		for _, dbPath := range ListCodexStateDBPaths(filepath.Join(home, providerroot.ConfigDir("codex"))) {
			if ctx.Err() != nil {
				return nil
			}
			real := dbPath
			if resolved, err := filepath.EvalSymlinks(dbPath); err == nil {
				real = resolved
			}
			if seenPaths[real] {
				continue
			}
			db, exists, err := openReadOnlySQLite(ctx, dbPath)
			if err != nil || !exists {
				continue
			}
			if sqliteTableExists(ctx, db, "threads") {
				columns := getSQLiteTableColumns(ctx, db, "threads")
				if columns["id"] && columns["cwd"] {
					rows := readCodexStateThreadRows(ctx, db, columns)
					// A failed query must not suppress a usable alias later in the scan.
					seenPaths[real] = rows != nil
					for _, row := range rows {
						id := strings.TrimSpace(row.ID)
						if id == "" || strings.TrimSpace(row.CWD) == "" {
							continue
						}
						previous, found := byID[id]
						if !found || row.UpdatedAtMS > previous.UpdatedAtMS || (row.UpdatedAtMS == previous.UpdatedAtMS && len(row.Title) > len(previous.Title)) {
							byID[id] = row
						}
					}
				}
			}
			_ = db.Close()
		}
	}
	if len(seenPaths) == 0 {
		return nil
	}
	out := make([]CodexStateSession, 0, len(byID))
	for _, session := range byID {
		out = append(out, session)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].UpdatedAtMS > out[j].UpdatedAtMS })
	return out
}

// ListCodexStateSessionsAcrossAccounts 读取宿主 ~/.codex 以及每个 Codex 账号投影
// 的 state_*.sqlite。Linux 部署里投影 state DB 不是宿主 DB 的软链，Native Direct
// 会话只落在自己的投影里；只扫宿主会让 aih ss 看不到这些会话，也读不到原
// model/effort。
func ListCodexStateSessionsAcrossAccounts(ctx context.Context, aiHomeDir, hostHomeDir string) []CodexStateSession {
	homes := []string{hostHomeDir}
	if aiHome := strings.TrimSpace(aiHomeDir); aiHome != "" {
		for _, ref := range ListProviderAccountRefs(Options{AIHomeDir: aiHome}, "codex") {
			homes = append(homes, ResolveAccountRuntimeDir(aiHome, "codex", ref))
		}
	}
	rows := listCodexStateSessions(ctx, homes)
	if rows == nil && ctx.Err() == nil {
		return []CodexStateSession{}
	}
	return rows
}

func parseCodexSubagentSource(raw string) (string, string, bool) {
	text := strings.TrimSpace(raw)
	if text == "" || !strings.Contains(text, "subagent") {
		return "", "", false
	}
	var payload struct {
		Subagent struct {
			ThreadSpawn struct {
				ParentThreadID string `json:"parent_thread_id"`
				AgentNickname  string `json:"agent_nickname"`
			} `json:"thread_spawn"`
		} `json:"subagent"`
	}
	if json.Unmarshal([]byte(text), &payload) != nil {
		return "", "", true
	}
	return strings.TrimSpace(payload.Subagent.ThreadSpawn.ParentThreadID), strings.TrimSpace(payload.Subagent.ThreadSpawn.AgentNickname), true
}

func readCodexStateThreadRows(ctx context.Context, db *sql.DB, columns map[string]bool) []CodexStateSession {
	titleExpr := "NULL"
	if columns["title"] {
		titleExpr = "title"
	}
	firstUserExpr := "NULL"
	if columns["first_user_message"] {
		firstUserExpr = "first_user_message"
	}
	nameExpr := "NULL"
	if columns["name"] {
		nameExpr = "name"
	}
	previewExpr := "NULL"
	if columns["preview"] {
		previewExpr = "preview"
	}
	updatedAtMsExpr := "NULL"
	if columns["updated_at_ms"] {
		updatedAtMsExpr = "updated_at_ms"
	}
	updatedAtExpr := "NULL"
	if columns["updated_at"] {
		updatedAtExpr = "updated_at"
	}
	sourceExpr := "NULL"
	if columns["source"] {
		sourceExpr = "source"
	}
	threadSourceExpr := "NULL"
	if columns["thread_source"] {
		threadSourceExpr = "thread_source"
	}
	modelExpr := "NULL"
	if columns["model"] {
		modelExpr = "model"
	}
	effortExpr := "NULL"
	if columns["reasoning_effort"] {
		effortExpr = "reasoning_effort"
	}
	query := "SELECT id, cwd, " + titleExpr + ", " + firstUserExpr + ", " + updatedAtMsExpr + ", " + updatedAtExpr + ", " + sourceExpr + ", " + threadSourceExpr + ", " + modelExpr + ", " + effortExpr + ", " + nameExpr + ", " + previewExpr + " FROM threads"
	if columns["archived"] {
		query += " WHERE archived = 0"
	}
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil
	}
	defer func() { _ = rows.Close() }()
	out := make([]CodexStateSession, 0, 32)
	for rows.Next() {
		var id, cwd string
		var title, firstUser, source, threadSource, model, effort, name, preview sql.NullString
		var updatedAtMS, updatedAt sql.NullInt64
		if rows.Scan(&id, &cwd, &title, &firstUser, &updatedAtMS, &updatedAt, &source, &threadSource, &model, &effort, &name, &preview) != nil {
			continue
		}
		// Codex keeps a user-visible preview even when the generated title and
		// first user message are empty (goal-only or resumed threads).
		titleText := firstNonEmpty(
			strings.TrimSpace(name.String),
			strings.TrimSpace(title.String),
			strings.TrimSpace(firstUser.String),
			strings.TrimSpace(preview.String),
		)
		// 标题为空不等于会话不存在：新建会话、后台 thread 和刚恢复的
		// 会话都可能在首个用户消息落库前就要出现在 ss 里。这里保留
		// 空标题，由显示层回退到会话 id/项目名。
		updated := updatedAtMS.Int64
		if updated == 0 {
			updated = updatedAt.Int64 * 1000
		}
		parentID, agentName, subagent := parseCodexSubagentSource(source.String)
		out = append(out, CodexStateSession{
			ID:              strings.TrimSpace(id),
			CWD:             strings.TrimSpace(cwd),
			Title:           titleText,
			UpdatedAtMS:     updated,
			Model:           strings.TrimSpace(model.String),
			ReasoningEffort: strings.TrimSpace(effort.String),
			ParentID:        parentID,
			Subagent:        subagent || strings.EqualFold(strings.TrimSpace(threadSource.String), "subagent"),
			AgentName:       agentName,
			Exec:            strings.EqualFold(strings.TrimSpace(source.String), "exec"),
			ThreadKind:      strings.TrimSpace(threadSource.String),
		})
	}
	if rows.Err() != nil {
		return nil
	}
	return out
}
