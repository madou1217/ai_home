// Package sessionmigrate 在 OpenCode 免费额度按会话耗尽后，把会话历史迁移到新会话 ID。
//
// OpenCode 官方 CLI 把会话 ID 作为 x-session-affinity / x-opencode-session /
// x-session-id 发给上游；免费额度按这个会话亲和键计算。账号切换不会重置旧会话的
// 额度，旧会话即使换成另一个账号也会继续收到 429 FreeUsageLimitError。新会话 ID
// 必须带 OpenCode 的时间前缀（上游会校验），否则也会立即 429。
//
// 这里只做非破坏性迁移：复制原会话的历史与消息部件，丢弃无法继续的 error/idle
// 记录，把会话及其 TUI 标签改到新 ID，并把旧会话归档（不删除原始数据）。
package sessionmigrate

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "github.com/madou1217/ai_home/internal/adapters/sqlitemutex"
	_ "modernc.org/sqlite"

	"github.com/madou1217/ai_home/internal/adapters/providerstorage/providerroot"
)

const (
	idEpochBase = int64(0x1B000000000)
	idLowBits   = uint64(0xFFE)
	base62      = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
)

// Migration 描述一次会话迁移。
type Migration struct {
	OldID string
	NewID string
	Title string
}

// Options 是一次启动前修复所需的上下文。
type Options struct {
	HostHomeDir string
	WorkDir     string
	Arguments   []string
	Interactive bool
	Now         time.Time
}

// RepairLaunchSessions 找出本次启动会打开且已按会话限额的 OpenCode 会话并迁移。
// 没有 opencode.db / tabs.json 时视为无操作。
func RepairLaunchSessions(ctx context.Context, opts Options) ([]Migration, error) {
	hostHome := strings.TrimSpace(opts.HostHomeDir)
	if hostHome == "" {
		return nil, nil
	}
	dbPath := openCodeDBPath(hostHome)
	if _, err := os.Stat(dbPath); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	now := opts.Now
	if now.IsZero() {
		now = time.Now()
	}
	workDir := strings.TrimSpace(opts.WorkDir)
	if workDir == "" {
		workDir, _ = os.Getwd()
	}
	stateDir := filepath.Join(hostHome, ".local", "state", "opencode")
	tabsPath := filepath.Join(stateDir, "latest", "tui", "tabs.json")

	db, err := openReadWrite(ctx, dbPath)
	if err != nil {
		return nil, err
	}
	defer db.Close()

	candidates := make([]string, 0, 4)
	addCandidate := func(id string) {
		id = strings.TrimSpace(id)
		if id == "" {
			return
		}
		for _, existing := range candidates {
			if existing == id {
				return
			}
		}
		candidates = append(candidates, id)
	}
	if explicit := ExplicitSessionArgument(opts.Arguments); explicit != "" {
		addCandidate(explicit)
	} else {
		if WantsContinue(opts.Arguments) {
			addCandidate(latestSessionForDirectory(ctx, db, workDir))
		}
		if opts.Interactive {
			// session tabs 关闭后 OpenCode 不一定再写 tabs.json；当前目录最新会话
			// 才是用户刚用过、最可能命中会话级 free-limit 的那个。
			addCandidate(latestSessionForDirectory(ctx, db, workDir))
			for _, id := range tabSessionIDs(tabsPath, workDir) {
				addCandidate(id)
			}
		}
	}
	if len(candidates) == 0 {
		return nil, nil
	}

	migrations := make([]Migration, 0, len(candidates))
	replacements := make(map[string]string, len(candidates))
	for _, id := range candidates {
		migration, ok, migrateErr := migrateSession(ctx, db, id, now)
		if migrateErr != nil {
			return migrations, migrateErr
		}
		if !ok {
			continue
		}
		migrations = append(migrations, migration)
		replacements[migration.OldID] = migration.NewID
	}
	if len(replacements) == 0 {
		return nil, nil
	}
	if err := rewriteTabsFile(tabsPath, replacements); err != nil {
		return migrations, err
	}
	return migrations, nil
}

// RewriteArguments 把启动参数里显式指定的旧会话 ID 替换为新 ID。
func RewriteArguments(arguments []string, migrations []Migration) []string {
	if len(arguments) == 0 || len(migrations) == 0 {
		return arguments
	}
	replacements := make(map[string]string, len(migrations))
	for _, migration := range migrations {
		replacements[migration.OldID] = migration.NewID
	}
	rewritten := make([]string, len(arguments))
	for index, argument := range arguments {
		if replacement, ok := replacements[argument]; ok {
			rewritten[index] = replacement
			continue
		}
		if prefix, value, found := strings.Cut(argument, "="); found {
			if replacement, ok := replacements[value]; ok {
				rewritten[index] = prefix + "=" + replacement
				continue
			}
		}
		rewritten[index] = argument
	}
	return rewritten
}

func openCodeDBPath(hostHome string) string {
	segments := providerroot.NativePath("opencode", "opencode.db")
	if len(segments) == 0 {
		segments = []string{".local", "share", "opencode", "opencode.db"}
	}
	return filepath.Join(append([]string{hostHome}, segments...)...)
}

func openReadWrite(ctx context.Context, path string) (*sql.DB, error) {
	uri := (&url.URL{Scheme: "file", Path: path}).String() + "?mode=rw&_pragma=busy_timeout(5000)"
	db, err := sql.Open("sqlite", uri)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

func ExplicitSessionArgument(arguments []string) string {
	for index := 0; index < len(arguments); index++ {
		argument := arguments[index]
		switch {
		case argument == "--session" || argument == "-s":
			if index+1 < len(arguments) {
				return strings.TrimSpace(arguments[index+1])
			}
		case strings.HasPrefix(argument, "--session="):
			return strings.TrimSpace(strings.TrimPrefix(argument, "--session="))
		case strings.HasPrefix(argument, "-s="):
			return strings.TrimSpace(strings.TrimPrefix(argument, "-s="))
		}
	}
	return ""
}

func WantsContinue(arguments []string) bool {
	for _, argument := range arguments {
		if argument == "--continue" || argument == "-c" {
			return true
		}
	}
	return false
}

type tabsDocument struct {
	CWD map[string]struct {
		Tabs []struct {
			SessionID string `json:"sessionID"`
		} `json:"tabs"`
	} `json:"cwd"`
}

func tabSessionIDs(tabsPath, workDir string) []string {
	if strings.TrimSpace(workDir) == "" {
		return nil
	}
	raw, err := os.ReadFile(tabsPath)
	if err != nil || len(raw) == 0 {
		return nil
	}
	var document tabsDocument
	if json.Unmarshal(raw, &document) != nil {
		return nil
	}
	var ids []string
	for directory, entry := range document.CWD {
		if !samePath(directory, workDir) {
			continue
		}
		for _, tab := range entry.Tabs {
			if id := strings.TrimSpace(tab.SessionID); id != "" {
				ids = append(ids, id)
			}
		}
	}
	return ids
}

func samePath(left, right string) bool {
	left = strings.TrimSpace(left)
	right = strings.TrimSpace(right)
	if left == "" || right == "" {
		return false
	}
	if filepath.Clean(left) == filepath.Clean(right) {
		return true
	}
	leftReal, leftErr := filepath.EvalSymlinks(left)
	rightReal, rightErr := filepath.EvalSymlinks(right)
	return leftErr == nil && rightErr == nil && filepath.Clean(leftReal) == filepath.Clean(rightReal)
}

func latestSessionForDirectory(ctx context.Context, db *sql.DB, workDir string) string {
	if strings.TrimSpace(workDir) == "" {
		return ""
	}
	dirs := []string{workDir}
	if resolved, err := filepath.EvalSymlinks(workDir); err == nil && resolved != workDir {
		dirs = append(dirs, resolved)
	}
	for _, directory := range dirs {
		var id sql.NullString
		err := db.QueryRowContext(ctx,
			`SELECT id FROM session_v2 WHERE directory = ? AND (parent_id IS NULL OR parent_id = '') AND (time_archived IS NULL OR time_archived = 0) ORDER BY time_updated DESC LIMIT 1`,
			directory,
		).Scan(&id)
		if err == nil && id.Valid && strings.TrimSpace(id.String) != "" {
			return strings.TrimSpace(id.String)
		}
	}
	return ""
}

type messageEnvelope struct {
	Outcome string `json:"outcome"`
	Finish  string `json:"finish"`
	Error   *struct {
		Type string `json:"type"`
	} `json:"error"`
}

func decodeMessageEnvelope(raw string) messageEnvelope {
	var envelope messageEnvelope
	if strings.TrimSpace(raw) != "" {
		_ = json.Unmarshal([]byte(raw), &envelope)
	}
	return envelope
}

// sessionIsFreeLimited 只看最新的 assistant/idle 事件；如果它因 free-limit 失败，
// 说明这个会话的免费额度已耗尽。之后若已有成功回合，则不再迁移。
func sessionIsFreeLimited(ctx context.Context, tx *sql.Tx, sessionID string) (bool, error) {
	rows, err := tx.QueryContext(ctx,
		`SELECT type, COALESCE(data, '') FROM session_message WHERE session_id = ? ORDER BY seq DESC LIMIT 32`,
		sessionID,
	)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var kind, raw string
		if err := rows.Scan(&kind, &raw); err != nil {
			return false, err
		}
		if kind != "assistant" && kind != "idle" {
			continue
		}
		envelope := decodeMessageEnvelope(raw)
		if envelope.Error != nil {
			return strings.EqualFold(strings.TrimSpace(envelope.Error.Type), "provider.free-limit"), nil
		}
		if strings.EqualFold(kind, "idle") && strings.TrimSpace(envelope.Outcome) != "" {
			return false, nil
		}
		if strings.EqualFold(kind, "assistant") && strings.TrimSpace(envelope.Finish) != "" {
			return false, nil
		}
	}
	return false, rows.Err()
}

func migrateSession(ctx context.Context, db *sql.DB, oldID string, now time.Time) (Migration, bool, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return Migration{}, false, err
	}
	defer func() { _ = tx.Rollback() }()

	columns, values, err := queryRowDynamic(ctx, tx, `SELECT * FROM session_v2 WHERE id = ?`, oldID)
	if errors.Is(err, sql.ErrNoRows) {
		return Migration{}, false, nil
	}
	if err != nil {
		return Migration{}, false, err
	}
	columnIndex := make(map[string]int, len(columns))
	for index, name := range columns {
		columnIndex[name] = index
	}
	title := stringValue(values[columnIndex["title"]])
	if mappedID := lookupMigrationTarget(ctx, tx, oldID); mappedID != "" {
		var exists int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM session_v2 WHERE id = ?`, mappedID).Scan(&exists); err == nil && exists > 0 {
			return Migration{OldID: oldID, NewID: mappedID, Title: title}, true, nil
		}
	}
	if archived, ok := integerValue(values[columnIndex["time_archived"]]); ok && archived > 0 {
		return Migration{}, false, nil
	}
	limited, err := sessionIsFreeLimited(ctx, tx, oldID)
	if err != nil || !limited {
		return Migration{}, false, err
	}

	newID, err := generateUniqueSessionID(ctx, tx, now)
	if err != nil {
		return Migration{}, false, err
	}

	messageRows, err := queryRowsDynamic(ctx, tx, `SELECT * FROM session_message WHERE session_id = ? ORDER BY seq, id`, oldID)
	if err != nil {
		return Migration{}, false, err
	}
	allMessageIDs := make([]string, 0, len(messageRows.rows))
	for _, row := range messageRows.rows {
		if id := stringValue(row.values[row.index["id"]]); id != "" {
			allMessageIDs = append(allMessageIDs, id)
		}
	}
	idMap := make(map[string]string, len(allMessageIDs))
	replacerPairs := make([]string, 0, len(allMessageIDs)*2)
	for _, oldMessageID := range allMessageIDs {
		newMessageID := generateID("msg_", now)
		idMap[oldMessageID] = newMessageID
		replacerPairs = append(replacerPairs, oldMessageID, newMessageID)
	}
	replacer := strings.NewReplacer(replacerPairs...)

	keptMessageIDs := make(map[string]bool, len(messageRows.rows))
	for _, row := range messageRows.rows {
		kind := stringValue(row.values[row.index["type"]])
		rawData := stringValue(row.values[row.index["data"]])
		envelope := decodeMessageEnvelope(rawData)
		if kind == "idle" {
			continue
		}
		if kind == "assistant" && (strings.EqualFold(envelope.Finish, "error") || envelope.Error != nil) {
			continue
		}
		oldMessageID := stringValue(row.values[row.index["id"]])
		newMessageID := idMap[oldMessageID]
		keptMessageIDs[oldMessageID] = true
		row.values[row.index["id"]] = newMessageID
		row.values[row.index["session_id"]] = newID
		if index, ok := row.index["data"]; ok && rawData != "" {
			row.values[index] = replacer.Replace(rawData)
		}
		if err := insertDynamic(ctx, tx, "session_message", messageRows.columns, row.values); err != nil {
			return Migration{}, false, err
		}
	}

	if err := copySessionParts(ctx, tx, oldID, newID, keptMessageIDs, idMap, replacer); err != nil {
		return Migration{}, false, err
	}
	if err := copyInstructionState(ctx, tx, oldID, newID); err != nil {
		return Migration{}, false, err
	}
	if err := copySessionKV(ctx, tx, oldID, newID); err != nil {
		return Migration{}, false, err
	}
	if err := recordMigration(ctx, tx, oldID, newID, now.UnixMilli()); err != nil {
		return Migration{}, false, err
	}

	// 新会话必须是独立顶层会话：parent/fork 都会让 OpenCode 继续把亲和键指回旧会话。
	values[columnIndex["id"]] = newID
	for _, name := range []string{"parent_id", "fork_session_id", "fork_boundary", "time_archived", "idle_outcome"} {
		if index, ok := columnIndex[name]; ok {
			values[index] = nil
		}
	}
	if index, ok := columnIndex["time_updated"]; ok {
		values[index] = now.UnixMilli()
	}
	if index, ok := columnIndex["time_viewed"]; ok {
		values[index] = now.UnixMilli()
	}
	if err := insertDynamic(ctx, tx, "session_v2", columns, values); err != nil {
		return Migration{}, false, err
	}
	if _, ok := columnIndex["parent_id"]; ok {
		if _, err := tx.ExecContext(ctx, `UPDATE session_v2 SET parent_id = ? WHERE parent_id = ?`, newID, oldID); err != nil {
			return Migration{}, false, err
		}
	}
	if _, ok := columnIndex["time_archived"]; ok {
		if _, err := tx.ExecContext(ctx, `UPDATE session_v2 SET time_archived = ? WHERE id = ?`, now.UnixMilli(), oldID); err != nil {
			return Migration{}, false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return Migration{}, false, err
	}
	return Migration{OldID: oldID, NewID: newID, Title: title}, true, nil
}

type dynamicRow struct {
	index  map[string]int
	values []any
}

type dynamicRows struct {
	columns []string
	rows    []dynamicRow
}

func queryRowDynamic(ctx context.Context, tx *sql.Tx, query string, args ...any) ([]string, []any, error) {
	fetched, err := queryRowsDynamic(ctx, tx, query, args...)
	if err != nil {
		return nil, nil, err
	}
	if len(fetched.rows) == 0 {
		return nil, nil, sql.ErrNoRows
	}
	return fetched.columns, fetched.rows[0].values, nil
}

func queryRowsDynamic(ctx context.Context, tx *sql.Tx, query string, args ...any) (*dynamicRows, error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	index := make(map[string]int, len(columns))
	for i, name := range columns {
		index[name] = i
	}
	result := &dynamicRows{columns: columns}
	for rows.Next() {
		values := make([]any, len(columns))
		pointers := make([]any, len(columns))
		for i := range values {
			pointers[i] = &values[i]
		}
		if err := rows.Scan(pointers...); err != nil {
			return nil, err
		}
		result.rows = append(result.rows, dynamicRow{index: index, values: values})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

func insertDynamic(ctx context.Context, tx *sql.Tx, table string, columns []string, values []any) error {
	quoted := make([]string, len(columns))
	placeholders := make([]string, len(columns))
	for i, name := range columns {
		quoted[i] = quoteIdent(name)
		placeholders[i] = "?"
	}
	query := "INSERT INTO " + quoteIdent(table) + " (" + strings.Join(quoted, ", ") + ") VALUES (" + strings.Join(placeholders, ", ") + ")"
	_, err := tx.ExecContext(ctx, query, values...)
	return err
}

func quoteIdent(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

func copySessionParts(ctx context.Context, tx *sql.Tx, oldID, newID string, keptMessageIDs map[string]bool, idMap map[string]string, replacer *strings.Replacer) error {
	rows, err := queryRowsDynamic(ctx, tx, `SELECT * FROM session_part WHERE session_id = ?`, oldID)
	if err != nil {
		return err
	}
	for _, row := range rows.rows {
		oldMessageID := stringValue(row.values[row.index["message_id"]])
		newMessageID, mapped := idMap[oldMessageID]
		if !mapped || !keptMessageIDs[oldMessageID] {
			continue
		}
		row.values[row.index["message_id"]] = newMessageID
		row.values[row.index["session_id"]] = newID
		if index, ok := row.index["data"]; ok {
			if raw := stringValue(row.values[index]); raw != "" {
				row.values[index] = replacer.Replace(raw)
			}
		}
		if err := insertDynamic(ctx, tx, "session_part", rows.columns, row.values); err != nil {
			return err
		}
	}
	return nil
}

func copyInstructionState(ctx context.Context, tx *sql.Tx, oldID, newID string) error {
	rows, err := queryRowsDynamic(ctx, tx, `SELECT * FROM instruction_state WHERE session_id = ?`, oldID)
	if err != nil {
		return err
	}
	for _, row := range rows.rows {
		row.values[row.index["session_id"]] = newID
		if err := insertDynamic(ctx, tx, "instruction_state", rows.columns, row.values); err != nil {
			return err
		}
	}
	return nil
}

func copySessionKV(ctx context.Context, tx *sql.Tx, oldID, newID string) error {
	rows, err := tx.QueryContext(ctx, `SELECT key, value, time_created, time_updated FROM kv WHERE instr(key, ?) > 0`, oldID)
	if err != nil {
		return nil // 兼容没有 kv 表的旧库
	}
	type kvRow struct {
		key, value       sql.NullString
		created, updated sql.NullInt64
	}
	var copied []kvRow
	for rows.Next() {
		var row kvRow
		if err := rows.Scan(&row.key, &row.value, &row.created, &row.updated); err != nil {
			_ = rows.Close()
			return err
		}
		copied = append(copied, row)
	}
	err = rows.Err()
	_ = rows.Close()
	if err != nil {
		return err
	}
	for _, row := range copied {
		if !row.key.Valid || !strings.Contains(row.key.String, oldID) {
			continue
		}
		newKey := strings.ReplaceAll(row.key.String, oldID, newID)
		if _, err := tx.ExecContext(ctx,
			`INSERT OR REPLACE INTO kv (key, value, time_created, time_updated) VALUES (?, ?, ?, ?)`,
			newKey, row.value.String, row.created.Int64, row.updated.Int64,
		); err != nil {
			return err
		}
	}
	return nil
}

func migrationKVKey(oldID string) string {
	return "aih:opencode:session-migration:" + oldID
}

func lookupMigrationTarget(ctx context.Context, tx *sql.Tx, oldID string) string {
	var value sql.NullString
	if err := tx.QueryRowContext(ctx, `SELECT value FROM kv WHERE key = ?`, migrationKVKey(oldID)).Scan(&value); err != nil || !value.Valid {
		return ""
	}
	return strings.TrimSpace(value.String)
}

func recordMigration(ctx context.Context, tx *sql.Tx, oldID, newID string, nowMs int64) error {
	_, err := tx.ExecContext(ctx,
		`INSERT OR REPLACE INTO kv (key, value, time_created, time_updated) VALUES (?, ?, ?, ?)`,
		migrationKVKey(oldID), newID, nowMs, nowMs,
	)
	if err != nil {
		return nil // 兼容没有 kv 表的旧库；标签页改写本身已能让下次启动打开新会话
	}
	return nil
}

func generateUniqueSessionID(ctx context.Context, tx *sql.Tx, now time.Time) (string, error) {
	for attempt := 0; attempt < 8; attempt++ {
		id := generateID("ses_", now)
		var existing int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM session_v2 WHERE id = ?`, id).Scan(&existing); err != nil {
			return "", err
		}
		if existing == 0 {
			return id, nil
		}
	}
	return "", errors.New("无法生成唯一的 OpenCode 会话 ID")
}

// generateID 复刻 OpenCode v2 的 ID 形状：prefix + 12 位时间前缀 + 14 位 base62。
// 前缀是倒序毫秒时间戳的低 12 位固定 0xFFE；上游会拒绝无时间前缀的随机会话 ID。
func generateID(prefix string, now time.Time) string {
	head := (uint64(idEpochBase-now.UnixMilli()) << 12) | idLowBits
	return prefix + fmt.Sprintf("%012x", head&0xFFFFFFFFFFFF) + randomBase62(14)
}

func randomBase62(length int) string {
	buffer := make([]byte, length)
	random := make([]byte, length)
	if _, err := rand.Read(random); err != nil {
		for i := range random {
			random[i] = byte(time.Now().UnixNano() >> (i % 8))
		}
	}
	for i := range buffer {
		buffer[i] = base62[int(random[i])%len(base62)]
	}
	return string(buffer)
}

func rewriteTabsFile(path string, replacements map[string]string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	var document any
	if err := json.Unmarshal(raw, &document); err != nil {
		return nil // 无法解析的 TUI 状态不阻断启动
	}
	updated, changed := rewriteJSONValue(document, replacements)
	if !changed {
		return nil
	}
	encoded, err := json.Marshal(updated)
	if err != nil {
		return err
	}
	info, statErr := os.Stat(path)
	mode := os.FileMode(0o644)
	if statErr == nil {
		mode = info.Mode().Perm()
	}
	temporary, err := os.CreateTemp(filepath.Dir(path), ".tabs-")
	if err != nil {
		return err
	}
	name := temporary.Name()
	defer os.Remove(name)
	if err := temporary.Chmod(mode); err == nil {
		_, err = temporary.Write(append(encoded, '\n'))
	}
	closeErr := temporary.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(name, path)
}

func rewriteJSONValue(value any, replacements map[string]string) (any, bool) {
	switch typed := value.(type) {
	case map[string]any:
		updated := make(map[string]any, len(typed))
		changed := false
		for key, item := range typed {
			newKey := key
			if replacement, ok := replacements[key]; ok {
				newKey = replacement
				changed = true
			}
			newItem, itemChanged := rewriteJSONValue(item, replacements)
			if itemChanged {
				changed = true
			}
			updated[newKey] = newItem
		}
		return updated, changed
	case []any:
		updated := make([]any, len(typed))
		changed := false
		for i, item := range typed {
			newItem, itemChanged := rewriteJSONValue(item, replacements)
			if itemChanged {
				changed = true
			}
			updated[i] = newItem
		}
		return updated, changed
	case string:
		if replacement, ok := replacements[typed]; ok {
			return replacement, true
		}
	}
	return value, false
}

func stringValue(value any) string {
	switch typed := value.(type) {
	case string:
		return typed
	case []byte:
		return string(typed)
	case nil:
		return ""
	default:
		return fmt.Sprintf("%v", typed)
	}
}

func integerValue(value any) (int64, bool) {
	switch typed := value.(type) {
	case int64:
		return typed, true
	case int:
		return int64(typed), true
	case float64:
		return int64(typed), true
	default:
		return 0, false
	}
}
