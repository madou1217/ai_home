// Package requirementstore 把需求、工作区与会话时间线持久化在唯一的 aih.db。
package requirementstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	_ "github.com/madou1217/ai_home/internal/adapters/sqlitemutex"
	_ "modernc.org/sqlite"

	"github.com/madou1217/ai_home/application/requirements"
)

const schema = `
CREATE TABLE IF NOT EXISTS requirements (
    id TEXT PRIMARY KEY,
    title TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL,
    priority INTEGER NOT NULL DEFAULT 1,
    position INTEGER NOT NULL DEFAULT 0,
    workspace_path TEXT NOT NULL DEFAULT '',
    workspace_label TEXT NOT NULL DEFAULT '',
    workspace_kind TEXT NOT NULL DEFAULT '',
    assigned_provider TEXT NOT NULL DEFAULT '',
    assigned_harness TEXT NOT NULL DEFAULT '',
    assigned_execution TEXT NOT NULL DEFAULT '',
    assigned_server_profile_id TEXT NOT NULL DEFAULT '',
    assigned_server_label TEXT NOT NULL DEFAULT '',
    assigned_account_ref TEXT NOT NULL DEFAULT '',
    assigned_model TEXT NOT NULL DEFAULT '',
    assigned_effort TEXT NOT NULL DEFAULT '',
    assigned_at_ms INTEGER NOT NULL DEFAULT 0,
    mode TEXT NOT NULL DEFAULT 'plan',
    parallel INTEGER NOT NULL DEFAULT 0,
    steps_json TEXT NOT NULL DEFAULT '[]',
    refined_at_ms INTEGER NOT NULL DEFAULT 0,
    progress INTEGER NOT NULL DEFAULT 0,
    progress_note TEXT NOT NULL DEFAULT '',
    session_id TEXT NOT NULL DEFAULT '',
    turn_id TEXT NOT NULL DEFAULT '',
    loop_count INTEGER NOT NULL DEFAULT 0,
    last_error TEXT NOT NULL DEFAULT '',
    source TEXT NOT NULL DEFAULT 'manual',
    created_at_ms INTEGER NOT NULL,
    updated_at_ms INTEGER NOT NULL,
    started_at_ms INTEGER NOT NULL DEFAULT 0,
    completed_at_ms INTEGER NOT NULL DEFAULT 0,
    commit_sha TEXT NOT NULL DEFAULT '',
    commit_message TEXT NOT NULL DEFAULT '',
    commit_mode TEXT NOT NULL DEFAULT '',
    commit_error TEXT NOT NULL DEFAULT '',
    submitted_at_ms INTEGER NOT NULL DEFAULT 0,
    workflow_json TEXT NOT NULL DEFAULT '{}'
);
CREATE INDEX IF NOT EXISTS requirements_status_position ON requirements(status, priority, position);
-- Board and scheduler snapshots span all statuses. Keep the multi-MB
-- workflow documents out of SQLite's temporary ORDER BY sorter.
CREATE INDEX IF NOT EXISTS requirements_board_order ON requirements(priority, position, created_at_ms);
CREATE TABLE IF NOT EXISTS requirement_events (
    id TEXT PRIMARY KEY,
    requirement_id TEXT NOT NULL,
    kind TEXT NOT NULL,
    message TEXT NOT NULL,
    at_ms INTEGER NOT NULL,
    metadata_json TEXT NOT NULL DEFAULT '{}'
);
CREATE INDEX IF NOT EXISTS requirement_events_requirement ON requirement_events(requirement_id, at_ms DESC);
CREATE TABLE IF NOT EXISTS requirement_settings (
    key TEXT PRIMARY KEY,
    value TEXT NOT NULL,
    updated_at_ms INTEGER NOT NULL
);
`

// Store 是 requirements.Store 的 SQLite 实现。
type Store struct {
	db *sql.DB
}

// Open 打开 aih.db 并确保需求表存在。
func Open(ctx context.Context, aiHomeDir string) (*Store, error) {
	root := strings.TrimSpace(aiHomeDir)
	if root == "" {
		return nil, errors.New("requirement_store_home_required")
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, fmt.Errorf("创建 AIH 数据目录失败: %w", err)
	}
	path := filepath.Join(root, "aih.db")
	dsn := "file:" + path + "?_txlock=immediate&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(1)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("打开需求数据库失败: %w", err)
	}
	// Reuse the bounded local pool across scheduler and WebUI bursts rather
	// than reopening a WAL connection (including its pragmas) on a board read.
	const maxConnections = 4
	db.SetMaxOpenConns(maxConnections)
	db.SetMaxIdleConns(maxConnections)
	if _, err := db.ExecContext(ctx, schema); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("初始化需求表失败: %w", err)
	}
	store := &Store{db: db}
	if err := store.migrateLegacyWorkspace(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("迁移旧工作区失败: %w", err)
	}
	if err := store.migrateWorkflowSchema(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("迁移需求工作流失败: %w", err)
	}
	if err := store.migrateEventOrder(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("迁移需求时间线顺序失败: %w", err)
	}
	if _, err := db.ExecContext(ctx, "CREATE INDEX IF NOT EXISTS requirements_workspace_path ON requirements(workspace_path)"); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("创建需求工作区索引失败: %w", err)
	}
	return store, nil
}

// Close 关闭数据库连接。
func (store *Store) Close() error {
	if store == nil || store.db == nil {
		return nil
	}
	return store.db.Close()
}

// migrateLegacyWorkspace 把旧的 requirement_workspaces 实体折叠成 Work 工作区路径。
// 仅用于本次概念统一前的数据库；迁移后旧表删除，不再存在第二套工作区。
func (store *Store) migrateLegacyWorkspace(ctx context.Context) error {
	columns := map[string]bool{}
	rows, err := store.db.QueryContext(ctx, `PRAGMA table_info(requirements)`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var cid int
		var name, columnType string
		var notNull, pk int
		var defaultValue any
		if err := rows.Scan(&cid, &name, &columnType, &notNull, &defaultValue, &pk); err != nil {
			_ = rows.Close()
			return err
		}
		columns[name] = true
	}
	_ = rows.Close()
	additions := []struct {
		name string
		ddl  string
	}{
		{"workspace_path", "workspace_path TEXT NOT NULL DEFAULT ''"},
		{"workspace_label", "workspace_label TEXT NOT NULL DEFAULT ''"},
		{"workspace_kind", "workspace_kind TEXT NOT NULL DEFAULT ''"},
		{"assigned_provider", "assigned_provider TEXT NOT NULL DEFAULT ''"},
		{"assigned_harness", "assigned_harness TEXT NOT NULL DEFAULT ''"},
		{"assigned_execution", "assigned_execution TEXT NOT NULL DEFAULT ''"},
		{"assigned_server_profile_id", "assigned_server_profile_id TEXT NOT NULL DEFAULT ''"},
		{"assigned_server_label", "assigned_server_label TEXT NOT NULL DEFAULT ''"},
		{"assigned_account_ref", "assigned_account_ref TEXT NOT NULL DEFAULT ''"},
		{"assigned_model", "assigned_model TEXT NOT NULL DEFAULT ''"},
		{"assigned_effort", "assigned_effort TEXT NOT NULL DEFAULT ''"},
		{"assigned_at_ms", "assigned_at_ms INTEGER NOT NULL DEFAULT 0"},
		{"commit_sha", "commit_sha TEXT NOT NULL DEFAULT ''"},
		{"commit_message", "commit_message TEXT NOT NULL DEFAULT ''"},
		{"commit_mode", "commit_mode TEXT NOT NULL DEFAULT ''"},
		{"commit_error", "commit_error TEXT NOT NULL DEFAULT ''"},
		{"submitted_at_ms", "submitted_at_ms INTEGER NOT NULL DEFAULT 0"},
	}
	for _, addition := range additions {
		if columns[addition.name] {
			continue
		}
		if _, err := store.db.ExecContext(ctx, "ALTER TABLE requirements ADD COLUMN "+addition.ddl); err != nil {
			return err
		}
	}
	var legacyExists int
	if err := store.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='requirement_workspaces'`).Scan(&legacyExists); err != nil {
		return err
	}
	if legacyExists == 0 || !columns["workspace_id"] {
		return nil
	}
	type legacyWorkspace struct {
		id    string
		name  string
		paths string
	}
	legacy := []legacyWorkspace{}
	legacyRows, err := store.db.QueryContext(ctx, `SELECT id, name, project_paths FROM requirement_workspaces`)
	if err != nil {
		return err
	}
	for legacyRows.Next() {
		var item legacyWorkspace
		if err := legacyRows.Scan(&item.id, &item.name, &item.paths); err != nil {
			_ = legacyRows.Close()
			return err
		}
		legacy = append(legacy, item)
	}
	_ = legacyRows.Close()
	transaction, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer transaction.Rollback()
	for _, item := range legacy {
		var paths []string
		if json.Unmarshal([]byte(item.paths), &paths) != nil || len(paths) == 0 || strings.TrimSpace(paths[0]) == "" {
			continue
		}
		if _, err := transaction.ExecContext(ctx, `
			UPDATE requirements SET workspace_path = ?, workspace_label = ?, workspace_kind = 'local'
			WHERE workspace_id = ? AND workspace_path = ''`, filepath.Clean(paths[0]), item.name, item.id); err != nil {
			return err
		}
	}
	if _, err := transaction.ExecContext(ctx, `DROP TABLE requirement_workspaces`); err != nil {
		return err
	}
	return transaction.Commit()
}

// ListRequirements 返回全部需求。
func (store *Store) ListRequirements(ctx context.Context) ([]requirements.Requirement, error) {
	return listRequirements(ctx, store.db)
}

func listRequirements(ctx context.Context, reader snapshotReader) ([]requirements.Requirement, error) {
	rows, err := reader.QueryContext(ctx, requirementSelect+` ORDER BY priority ASC, position ASC, created_at_ms ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []requirements.Requirement{}
	for rows.Next() {
		requirement, err := scanRequirement(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, requirement)
	}
	return out, rows.Err()
}

const requirementSelect = `
	SELECT id, title, description, status, priority, position, workspace_path, workspace_label, workspace_kind,
	       assigned_provider, assigned_harness, assigned_execution, assigned_server_profile_id, assigned_server_label,
	       assigned_account_ref, assigned_model, assigned_effort, assigned_at_ms,
	       mode, parallel, steps_json, refined_at_ms, progress, progress_note, session_id, turn_id,
	       loop_count, last_error, source, created_at_ms, updated_at_ms, started_at_ms, completed_at_ms,
	       commit_sha, commit_message, commit_mode, commit_error, submitted_at_ms, workflow_json
	FROM requirements`

type scanner interface {
	Scan(dest ...any) error
}

func scanRequirement(row scanner) (requirements.Requirement, error) {
	requirement := requirements.Requirement{CurrentStepIndex: -1}
	var steps, workflow string
	var parallel int
	err := row.Scan(&requirement.ID, &requirement.Title, &requirement.Description, &requirement.Status,
		&requirement.Priority, &requirement.Position, &requirement.WorkspacePath, &requirement.WorkspaceLabel, &requirement.WorkspaceKind,
		&requirement.AssignedProvider, &requirement.AssignedHarness, &requirement.AssignedExecution,
		&requirement.AssignedServerProfileID, &requirement.AssignedServerLabel,
		&requirement.AssignedAccountRef, &requirement.AssignedModel, &requirement.AssignedEffort, &requirement.AssignedAt,
		&requirement.Mode, &parallel, &steps, &requirement.RefinedAt, &requirement.Progress, &requirement.ProgressNote, &requirement.SessionID,
		&requirement.TurnID, &requirement.LoopCount, &requirement.LastError,
		&requirement.Source, &requirement.CreatedAt, &requirement.UpdatedAt, &requirement.StartedAt, &requirement.CompletedAt,
		&requirement.CommitSHA, &requirement.CommitMessage, &requirement.CommitMode, &requirement.CommitError, &requirement.SubmittedAt, &workflow)
	if err != nil {
		return requirements.Requirement{}, err
	}
	requirement.Parallel = parallel != 0
	if err := json.Unmarshal([]byte(steps), &requirement.Steps); err != nil || requirement.Steps == nil {
		requirement.Steps = []requirements.Step{}
	}
	if err := decodeRequirementWorkflow(workflow, &requirement); err != nil {
		return requirements.Requirement{}, err
	}
	return requirement, nil
}

// GetRequirement 按 ID 读取需求。
func (store *Store) GetRequirement(ctx context.Context, id string) (requirements.Requirement, error) {
	row := store.db.QueryRowContext(ctx, requirementSelect+` WHERE id = ? LIMIT 1`, strings.TrimSpace(id))
	requirement, err := scanRequirement(row)
	if errors.Is(err, sql.ErrNoRows) {
		return requirements.Requirement{}, fmt.Errorf("%w: 需求不存在", requirements.ErrNotFound)
	}
	return requirement, err
}

// SaveRequirement 插入或更新需求。
func (store *Store) SaveRequirement(ctx context.Context, requirement requirements.Requirement) error {
	return saveRequirement(ctx, store.db, requirement, nil)
}

func requireOneEdit(result sql.Result, err error) error {
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count != 1 {
		return requirements.ErrEditConflict
	}
	return nil
}

func saveRequirement(ctx context.Context, executor statementExecutor, requirement requirements.Requirement, expected *int64) error {
	steps, err := json.Marshal(requirement.Steps)
	if err != nil {
		return err
	}
	workflow, err := encodeRequirementWorkflow(requirement)
	if err != nil {
		return err
	}
	parallel := 0
	if requirement.Parallel {
		parallel = 1
	}
	// Guard the SELECT, not just DO UPDATE: a concurrent deletion must not
	// turn an edit into a fresh insert. Internal workflow writes pass NULL.
	result, err := executor.ExecContext(ctx, `
		INSERT INTO requirements (
			id, title, description, status, priority, position, workspace_path, workspace_label, workspace_kind,
			assigned_provider, assigned_harness, assigned_execution, assigned_server_profile_id, assigned_server_label,
			assigned_account_ref, assigned_model, assigned_effort, assigned_at_ms,
			mode, parallel, steps_json, refined_at_ms, progress, progress_note, session_id, turn_id,
			loop_count, last_error, source, created_at_ms, updated_at_ms, started_at_ms, completed_at_ms,
			commit_sha, commit_message, commit_mode, commit_error, submitted_at_ms, workflow_json
		) SELECT ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?
		WHERE ? IS NULL OR EXISTS (SELECT 1 FROM requirements WHERE id = ? AND updated_at_ms = ?)
		ON CONFLICT(id) DO UPDATE SET
			title=excluded.title, description=excluded.description, status=excluded.status,
			priority=excluded.priority, position=excluded.position, workspace_path=excluded.workspace_path,
			workspace_label=excluded.workspace_label, workspace_kind=excluded.workspace_kind,
			assigned_provider=excluded.assigned_provider, assigned_harness=excluded.assigned_harness,
			assigned_execution=excluded.assigned_execution,
			assigned_server_profile_id=excluded.assigned_server_profile_id, assigned_server_label=excluded.assigned_server_label,
			assigned_account_ref=excluded.assigned_account_ref,
			assigned_model=excluded.assigned_model, assigned_effort=excluded.assigned_effort, assigned_at_ms=excluded.assigned_at_ms,
			mode=excluded.mode, parallel=excluded.parallel, steps_json=excluded.steps_json,
			refined_at_ms=excluded.refined_at_ms, progress=excluded.progress, progress_note=excluded.progress_note,
			session_id=excluded.session_id, turn_id=excluded.turn_id,
			loop_count=excluded.loop_count, last_error=excluded.last_error, source=excluded.source,
			updated_at_ms=max(requirements.updated_at_ms + 1, excluded.updated_at_ms), started_at_ms=excluded.started_at_ms, completed_at_ms=excluded.completed_at_ms,
			commit_sha=excluded.commit_sha, commit_message=excluded.commit_message, commit_mode=excluded.commit_mode,
			commit_error=excluded.commit_error, submitted_at_ms=excluded.submitted_at_ms, workflow_json=excluded.workflow_json`,
		requirement.ID, requirement.Title, requirement.Description, requirement.Status, requirement.Priority,
		requirement.Position, requirement.WorkspacePath, requirement.WorkspaceLabel, requirement.WorkspaceKind,
		requirement.AssignedProvider, requirement.AssignedHarness, requirement.AssignedExecution,
		requirement.AssignedServerProfileID, requirement.AssignedServerLabel,
		requirement.AssignedAccountRef, requirement.AssignedModel, requirement.AssignedEffort, requirement.AssignedAt,
		requirement.Mode, parallel, string(steps),
		requirement.RefinedAt, requirement.Progress, requirement.ProgressNote, requirement.SessionID,
		requirement.TurnID, requirement.LoopCount, requirement.LastError,
		requirement.Source, requirement.CreatedAt, requirement.UpdatedAt, requirement.StartedAt, requirement.CompletedAt,
		requirement.CommitSHA, requirement.CommitMessage, requirement.CommitMode, requirement.CommitError, requirement.SubmittedAt, string(workflow),
		expected, requirement.ID, expected)
	if expected != nil {
		return requireOneEdit(result, err)
	}
	return err
}

// AttachWorkSession 绑定执行会话并只在 queued 时推进到 running。
// CASE 表达式保证 Start 期间已经到达的 blocked/review 事件不会被覆盖。
func (store *Store) AttachWorkSession(ctx context.Context, id, sessionID string, assignment requirements.WorkAssignment, at int64) (requirements.Requirement, error) {
	_, err := store.db.ExecContext(ctx, `
		UPDATE requirements SET
			session_id = ?,
			assigned_provider = ?,
			assigned_harness = ?,
			assigned_execution = ?,
			assigned_server_profile_id = ?,
			assigned_server_label = ?,
			assigned_account_ref = ?,
			assigned_model = ?,
			assigned_effort = ?,
			workflow_json = json_set(workflow_json, '$.assignedServiceTier', ?),
			assigned_at_ms = CASE WHEN assigned_at_ms = 0 THEN ? ELSE assigned_at_ms END,
			status = CASE WHEN status = 'queued' THEN 'running' ELSE status END,
			progress = CASE WHEN status = 'queued' AND progress < 10 THEN 10 ELSE progress END,
			progress_note = CASE WHEN status = 'queued' THEN 'AI 已开始执行' ELSE progress_note END,
			started_at_ms = CASE WHEN started_at_ms = 0 THEN ? ELSE started_at_ms END,
			updated_at_ms = max(updated_at_ms + 1, ?)
		WHERE id = ?`,
		strings.TrimSpace(sessionID),
		assignment.Provider, assignment.Harness, assignment.Execution,
		assignment.ServerProfileID, assignment.ServerLabel, assignment.AccountRef,
		assignment.Model, assignment.Effort, assignment.ServiceTier, at, at, at, strings.TrimSpace(id))
	if err != nil {
		return requirements.Requirement{}, err
	}
	return store.GetRequirement(ctx, id)
}

// DeleteRequirement 删除需求及它的时间线事件。
func (store *Store) DeleteRequirement(ctx context.Context, id string, expectedUpdatedAt int64) error {
	transaction, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer transaction.Rollback()
	if err := requireOneEdit(transaction.ExecContext(ctx, `DELETE FROM requirements WHERE id = ? AND updated_at_ms = ?`, id, expectedUpdatedAt)); err != nil {
		return err
	}
	if _, err := transaction.ExecContext(ctx, `DELETE FROM requirement_events WHERE requirement_id = ?`, id); err != nil {
		return err
	}
	return transaction.Commit()
}

// AppendEvent 追加需求时间线。
func (store *Store) AppendEvent(ctx context.Context, event requirements.Event) error {
	return appendEvent(ctx, store.db, event)
}

func appendEvent(ctx context.Context, executor statementExecutor, event requirements.Event) error {
	metadata, err := encodeEventMetadata(event)
	if err != nil {
		return err
	}
	_, err = executor.ExecContext(ctx, `
		INSERT INTO requirement_events (id, requirement_id, kind, message, at_ms, metadata_json) VALUES (?, ?, ?, ?, ?, ?)`,
		event.ID, event.RequirementID, event.Kind, event.Message, event.At, string(metadata))
	return err
}

// ListEvents 读取需求时间线。
func (store *Store) ListEvents(ctx context.Context, requirementID string, limit int) ([]requirements.Event, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := store.db.QueryContext(ctx, `
		SELECT id, requirement_id, kind, message, at_ms, metadata_json FROM requirement_events
		WHERE requirement_id = ? ORDER BY at_ms DESC LIMIT ?`, strings.TrimSpace(requirementID), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []requirements.Event{}
	for rows.Next() {
		event := requirements.Event{StepIndex: -1}
		var metadata string
		if err := rows.Scan(&event.ID, &event.RequirementID, &event.Kind, &event.Message, &event.At, &metadata); err != nil {
			return nil, err
		}
		if err := decodeEventMetadata(metadata, &event); err != nil {
			return nil, err
		}
		out = append(out, event)
	}
	return out, rows.Err()
}

// GetSchedulerSettings 读取调度器设置；缺省时只返回启用状态与并行度，
// Provider/Model/Server 必须由用户从真实目录中选择。
func (store *Store) GetSchedulerSettings(ctx context.Context) (requirements.SchedulerSettings, error) {
	return getSchedulerSettings(ctx, store.db)
}

func getSchedulerSettings(ctx context.Context, reader snapshotReader) (requirements.SchedulerSettings, error) {
	var raw string
	err := reader.QueryRowContext(ctx, `SELECT value FROM requirement_settings WHERE key = 'scheduler' LIMIT 1`).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return requirements.DefaultSchedulerSettings(), nil
	}
	if err != nil {
		return requirements.SchedulerSettings{}, err
	}
	// Only an absent row is a first run. An unreadable saved configuration
	// must never turn a paused scheduler back on with the default settings.
	var settings requirements.SchedulerSettings
	if err := json.Unmarshal([]byte(raw), &settings); err != nil || settings.UpdatedAt <= 0 {
		return requirements.SchedulerSettings{}, fmt.Errorf("%w: 已保存的调度配置或版本无法解析", requirements.ErrUnavailable)
	}
	return settings.Normalized(), nil
}

// SaveSchedulerSettings compares the actual JSON version: the legacy SQL
// timestamp was written with a separate clock. Never recreate a missing row
// on a stale save, or overwrite another process's first save.
func (store *Store) SaveSchedulerSettings(ctx context.Context, settings requirements.SchedulerSettings, expectedUpdatedAt int64) error {
	if expectedUpdatedAt < 0 || settings.UpdatedAt <= expectedUpdatedAt {
		return requirements.ErrSchedulerConflict
	}
	raw, err := json.Marshal(settings)
	if err != nil {
		return err
	}
	result, err := store.db.ExecContext(ctx, `
		INSERT INTO requirement_settings (key, value, updated_at_ms)
		SELECT 'scheduler', ?, ? WHERE ? = 0 OR EXISTS (SELECT 1 FROM requirement_settings WHERE key = 'scheduler')
		ON CONFLICT(key) DO UPDATE SET value=excluded.value, updated_at_ms=excluded.updated_at_ms
		WHERE json_extract(requirement_settings.value, '$.updatedAt') = ?`,
		string(raw), settings.UpdatedAt, expectedUpdatedAt, expectedUpdatedAt)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err == nil && count != 1 {
		return requirements.ErrSchedulerConflict
	}
	return err
}

// HasActiveWork includes requirements waiting for a user, not just running turns.
func (store *Store) HasActiveWork(ctx context.Context) (bool, error) {
	var busy bool
	err := store.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM requirements WHERE status IN ('queued','running','waiting'))`).Scan(&busy)
	return busy, err
}
