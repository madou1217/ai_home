package webuiaccountsapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	runtimecore "github.com/madou1217/ai_home/core/accountruntime"
	accountcore "github.com/madou1217/ai_home/core/accounts"
	"github.com/madou1217/ai_home/internal/runtime/freelimit"
	"github.com/madou1217/ai_home/internal/runtime/sqlitex"

	_ "github.com/madou1217/ai_home/internal/adapters/sqlitemutex"
	_ "modernc.org/sqlite"
)

const (
	// databaseFileName 是 AIH 单一业务数据库的固定文件名（与 sqliteaccount.DatabaseFileName 同一份）。
	// 这里只读不写，所以不 import adapter 包，避免传输层依赖存储实现。
	databaseFileName = "aih.db"
)

// ErrInvalidOptions 表示数据源缺少可用的数据目录。
var ErrInvalidOptions = errors.New("账号页读模型数据源参数无效")

// ErrSourceUnavailable 表示只读连接尚未就绪或已关闭，Handler 据此回 503 而不是空页。
var ErrSourceUnavailable = errors.New("账号页读模型数据库不可用")

// Query 是账号页行的稳定游标查询。
//
// Limit 由调用方传「可见条数 + 1」：多取一行用于判断 has_more，与 accountsapi 同口径。
type Query struct {
	// Provider 是 provider_id 精确过滤（已小写去空白），空串表示不过滤。
	Provider string
	// AccountRef 是单账号精确过滤，空串表示不过滤。
	AccountRef string
	// AfterRef 是 keyset 游标：只返回 account_ref 大于它的行。
	AfterRef string
	Limit    int
}

// IsValid 判断查询是否落在有界稳定游标范围内。
func (query Query) IsValid() bool {
	return query.Limit >= 1
}

// Result 是读模型的一页结果。
type Result struct {
	Rows []Row
	// MissingTables 是 fail-soft 时缺失的表名，按固定顺序排列。
	MissingTables []string
}

// Warnings 把缺表情况翻译成响应里的降级说明。
func (result Result) Warnings() []string {
	if len(result.MissingTables) == 0 {
		return nil
	}
	warnings := make([]string, 0, len(result.MissingTables))
	for _, table := range result.MissingTables {
		warnings = append(warnings, "missing_table:"+table)
	}
	return warnings
}

// Source 是账号页读模型的数据端口。
type Source interface {
	ListAccountRows(ctx context.Context, query Query) (Result, error)
}

// 读模型按表拼 SQL：缺哪张表就把对应列换成默认值，而不是整条查询失败。
const (
	tableAccounts    = "accounts"
	tableCredentials = "account_credentials"
	tableUIState     = "account_ui_state"
	tableProfiles    = "account_profiles"
	tableIdentities  = "account_identities"
	tableSnapshots   = "account_usage_snapshots"
	// tableRuntimeStates 是账号级运行态文档；账号页必须把 auth_invalid 等状态
	// 合并进行，否则 WebUI 会把已失效 token 的账号继续显示为可调度。
	tableRuntimeStates = "account_runtime_states"
	tableDefaults      = "account_defaults"
	tableModels        = "account_models"
	tableRules         = "account_upstream_error_rule"
	tableRuleGroups    = "account_upstream_error_group"
	// tableModelCooldowns 是调度器持久化的模型级冷却账本；旧入口与 live 行
	// 都必须投影它，否则同一份账号在不同接口里会给出不同的模型可用性。
	tableModelCooldowns = "account_runtime_state"
)

// trackedTables 是读模型关心的全部表：accounts 缺失时整页为空，
// 其余表缺失只让对应列退化成默认值并记 warning。
var trackedTables = []string{
	tableAccounts,
	tableCredentials,
	tableUIState,
	tableProfiles,
	tableIdentities,
	tableSnapshots,
	tableDefaults,
	tableModels,
	tableRules,
	tableRuleGroups,
}

// SQLiteOptions 是打开只读数据源的依赖。
type SQLiteOptions struct {
	// AIHomeDir 是 AIH 数据根目录；数据库固定为该目录下的 aih.db。
	AIHomeDir string
}

// SQLiteSource 是 aih.db 的只读实现。
//
// 为什么单独开一条只读连接而不是复用账号 Store：读模型只需要 SELECT，
// 独立连接让「读不动就降级」与写事务完全隔离，也不需要给 Store 开新访问器。
type SQLiteSource struct {
	db *sql.DB
	// home 是 AIH 数据根：免费额度受限账本在 <home>/run/free-limits。
	home string
}

// OpenSQLiteSource 打开只读数据源。数据库文件不存在时直接报错——
// 这里绝不创建空库：空库会让上层以为「没有账号」，而不是「还没初始化」。
func OpenSQLiteSource(options SQLiteOptions) (*SQLiteSource, error) {
	directory := strings.TrimSpace(options.AIHomeDir)
	if directory == "" {
		return nil, ErrInvalidOptions
	}
	databasePath := filepath.Join(directory, databaseFileName)
	if _, err := os.Stat(databasePath); err != nil {
		return nil, fmt.Errorf("读取账号页读模型数据库失败: %w", err)
	}
	database, err := sql.Open("sqlite", readOnlyDSN(databasePath))
	if err != nil {
		return nil, fmt.Errorf("打开账号页读模型数据库失败: %w", err)
	}
	// 读模型只做短查询；连接数压到 2，避免和账号写连接抢 SQLite 的写锁。
	database.SetMaxOpenConns(2)
	database.SetMaxIdleConns(2)
	return &SQLiteSource{db: database, home: directory}, nil
}

// Close 释放只读连接池。
func (source *SQLiteSource) Close() error {
	if source == nil || source.db == nil {
		return nil
	}
	return source.db.Close()
}

// readOnlyDSN 固定开启只读语义：query_only 让误写的语句也改不动库。
func readOnlyDSN(databasePath string) string {
	return sqlitex.ReadOnlyDSN(databasePath)
}

// ListAccountRows 读取一页账号页行；缺表等可降级情况通过 Result.MissingTables 表达，不返回 error。
func (source *SQLiteSource) ListAccountRows(ctx context.Context, query Query) (Result, error) {
	if source == nil || source.db == nil {
		return Result{}, ErrSourceUnavailable
	}
	if !query.IsValid() {
		return Result{}, ErrInvalidQuery
	}
	available, err := source.readTables(ctx)
	if err != nil {
		return Result{}, err
	}
	missing := missingTables(available)
	if !available[tableAccounts] {
		// 没有账号表就是没有行；这不是错误，调用方按空页处理。
		return Result{Rows: []Row{}, MissingTables: missing}, nil
	}
	statement, arguments := buildRowStatement(available, query)
	rows, err := source.db.QueryContext(ctx, statement, arguments...)
	if err != nil {
		return Result{}, fmt.Errorf("查询账号页行失败: %w", err)
	}
	defer func() {
		_ = rows.Close()
	}()
	result := Result{Rows: make([]Row, 0, query.Limit), MissingTables: missing}
	for rows.Next() {
		fact, err := scanAccountFact(rows)
		if err != nil {
			return Result{}, err
		}
		result.Rows = append(result.Rows, newRow(fact))
	}
	if err := rows.Err(); err != nil {
		return Result{}, fmt.Errorf("遍历账号页行失败: %w", err)
	}
	if len(result.Rows) > 0 && (available[tableRules] || available[tableRuleGroups]) {
		source.attachRuleRows(ctx, available, result.Rows)
	}
	if len(result.Rows) > 0 && available[tableModelCooldowns] {
		source.attachModelCooldowns(ctx, result.Rows)
	}
	if len(result.Rows) > 0 && available[tableRuntimeStates] {
		source.attachRuntimeStates(ctx, result.Rows)
	}
	if len(result.Rows) > 0 {
		source.attachFreeLimits(result.Rows)
	}
	return result, nil
}

// attachFreeLimits 合并 CLI 会话识别到的免费额度受限事实（账号级）。
//
// 免费层 429 不经过本机网关，运行态文档里没有它；会话侧识别后落在
// run/free-limits/<provider>-<ref>.json。这里把事实映射成已有的调度状态词，
// WebUI 账号卡片与选号都能直接看到/避开它。
func (source *SQLiteSource) attachFreeLimits(accountRows []Row) {
	if source == nil || strings.TrimSpace(source.home) == "" {
		return
	}
	now := time.Now()
	for index := range accountRows {
		row := &accountRows[index]
		if strings.TrimSpace(row.Provider) == "" || strings.TrimSpace(row.AccountRef) == "" {
			continue
		}
		// OpenCode 免费额度按会话 ID 计算；偶尔遗留的账号级文件不代表账号不可用。
		if strings.EqualFold(strings.TrimSpace(row.Provider), "opencode") {
			continue
		}
		until, _, limited := freelimit.Lookup(source.home, row.Provider, row.AccountRef, now)
		if !limited {
			continue
		}
		row.RuntimeStatus = "quota_exhausted"
		row.RuntimeReason = "free_usage_limit"
		row.RuntimeUntil = until.UnixMilli()
		row.SchedulableStatus = "blocked_by_quota"
		row.SchedulableReason = fmt.Sprintf("免费额度已用尽（约 %s 恢复）", until.Format("15:04"))
	}
}

// attachRuntimeStates 把账号级运行态文档合并进账号行。
//
// 账号页只读 SQLite，不经过 ManagementService；如果不在这里合并，
// auth_invalid 只会出现在 /v1/management/accounts 和 CLI，WebUI 仍显示
// schedulable，正是 2026-11-27 用户看到的错误状态。
func (source *SQLiteSource) attachRuntimeStates(ctx context.Context, accountRows []Row) {
	byRef := make(map[string]*Row, len(accountRows))
	refs := make([]any, 0, len(accountRows))
	for index := range accountRows {
		ref := strings.TrimSpace(accountRows[index].AccountRef)
		if ref == "" {
			continue
		}
		if _, duplicate := byRef[ref]; duplicate {
			continue
		}
		if _, err := accountcore.ParseAccountRef(ref); err != nil {
			continue
		}
		byRef[ref] = &accountRows[index]
		refs = append(refs, ref)
	}
	if len(refs) == 0 {
		return
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(refs)), ",")
	statement := "SELECT account_ref, state_json, updated_at_ms FROM " + tableRuntimeStates +
		" WHERE account_ref IN (" + placeholders + ")"
	resultRows, err := source.db.QueryContext(ctx, statement, refs...)
	if err != nil {
		return
	}
	defer func() {
		_ = resultRows.Close()
	}()
	now := time.Now()
	for resultRows.Next() {
		var ref, raw string
		var updatedMS int64
		if err := resultRows.Scan(&ref, &raw, &updatedMS); err != nil {
			return
		}
		row := byRef[strings.TrimSpace(ref)]
		if row == nil || strings.TrimSpace(raw) == "" {
			continue
		}
		parsedRef, err := accountcore.ParseAccountRef(ref)
		if err != nil {
			continue
		}
		updatedAt := now
		if updatedMS > 0 {
			updatedAt = time.UnixMilli(updatedMS)
		}
		state, err := runtimecore.NewAccountState(runtimecore.AccountStateInput{
			AccountRef: parsedRef,
			Document:   []byte(raw),
			UpdatedAt:  updatedAt,
		})
		if err != nil {
			continue
		}
		derived := state.DeriveStatus(now)
		status := strings.TrimSpace(derived.Status())
		if status == "" || status == "healthy" {
			continue
		}
		row.RuntimeStatus = status
		row.RuntimeReason = derived.Reason()
		if !derived.Until().IsZero() {
			row.RuntimeUntil = derived.Until().UnixMilli()
		}
		row.SchedulableStatus = "blocked_by_runtime"
		if row.RuntimeReason != "" {
			row.SchedulableReason = row.RuntimeReason
		} else {
			row.SchedulableReason = status
		}
	}
}

// attachRuleRows 批量补齐账号行上的上游错误规则与组挂载。
//
// Node 行里的 upstreamErrorRules / upstreamErrorGroupIds 来自 app-state 的账号规则；
// Go 移植后落在 aih.db 的同名表。这里按当前页的 accountRef 一次取完，避免逐行查询。
// 读失败保持空数组（与旧行为一致），不让规则表问题拖垮整页账号。
func (source *SQLiteSource) attachRuleRows(ctx context.Context, available map[string]bool, rows []Row) {
	refs := make([]any, 0, len(rows))
	for _, row := range rows {
		if strings.TrimSpace(row.AccountRef) != "" {
			refs = append(refs, row.AccountRef)
		}
	}
	if len(refs) == 0 {
		return
	}
	placeholders := strings.TrimRight(strings.Repeat("?,", len(refs)), ",")
	byRefRules := make(map[string][]any, len(refs))
	byRefGroups := make(map[string][]any, len(refs))
	if available[tableRules] {
		query := "SELECT account_ref, rule_json FROM account_upstream_error_rule WHERE source = 'account' AND account_ref IN (" + placeholders + ") ORDER BY account_ref, position"
		if results, err := source.db.QueryContext(ctx, query, refs...); err == nil {
			for results.Next() {
				var ref, raw string
				if results.Scan(&ref, &raw) != nil {
					continue
				}
				var rule any
				if json.Unmarshal([]byte(raw), &rule) == nil {
					byRefRules[ref] = append(byRefRules[ref], rule)
				}
			}
			_ = results.Close()
		}
	}
	if available[tableRuleGroups] {
		query := "SELECT account_ref, group_id FROM account_upstream_error_group WHERE account_ref IN (" + placeholders + ") ORDER BY account_ref, position"
		if results, err := source.db.QueryContext(ctx, query, refs...); err == nil {
			for results.Next() {
				var ref, groupID string
				if results.Scan(&ref, &groupID) != nil {
					continue
				}
				byRefGroups[ref] = append(byRefGroups[ref], groupID)
			}
			_ = results.Close()
		}
	}
	for index := range rows {
		ref := rows[index].AccountRef
		if rules, ok := byRefRules[ref]; ok {
			rows[index].UpstreamErrorRules = rules
		}
		if groups, ok := byRefGroups[ref]; ok {
			rows[index].UpstreamErrorGroupIDs = groups
		}
	}
}

// readTables 一次性读出库里实际存在的表，用于 fail-soft 拼 SQL。
func (source *SQLiteSource) readTables(ctx context.Context) (map[string]bool, error) {
	rows, err := source.db.QueryContext(ctx, "SELECT name FROM sqlite_master WHERE type = 'table'")
	if err != nil {
		return nil, fmt.Errorf("读取账号页读模型表清单失败: %w", err)
	}
	defer func() {
		_ = rows.Close()
	}()
	available := make(map[string]bool, len(trackedTables))
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("读取账号页读模型表清单失败: %w", err)
		}
		available[name] = true
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("读取账号页读模型表清单失败: %w", err)
	}
	return available, nil
}

// missingTables 按固定顺序列出缺失的表，保证响应可重放。
func missingTables(available map[string]bool) []string {
	missing := make([]string, 0, len(trackedTables))
	for _, table := range trackedTables {
		if !available[table] {
			missing = append(missing, table)
		}
	}
	return missing
}

// buildRowStatement 拼出一条 LEFT JOIN 等价的查询。
//
// 为什么用相关子查询而不是 LEFT JOIN：每张可选表的连接键都是主键，子查询是 O(1)；
// 而缺表时只要把整段表达式换成字面量，不需要同时删 join 和改 COALESCE。
func buildRowStatement(available map[string]bool, query Query) (string, []any) {
	columns := []string{
		"a.account_ref",
		"a.provider_id",
		"a.cli_account_id",
		"a.enabled",
		"a.updated_at_ms",
		optionalColumn(available, tableCredentials,
			"COALESCE((SELECT 1 FROM account_credentials AS c WHERE c.account_ref = a.account_ref LIMIT 1), 0)", "0"),
		optionalColumn(available, tableCredentials,
			"COALESCE((SELECT c.auth_kind FROM account_credentials AS c WHERE c.account_ref = a.account_ref), '')", "''"),
		optionalColumn(available, tableCredentials,
			"COALESCE((SELECT CASE WHEN json_valid(c.credential_json) THEN json_extract(c.credential_json, '$.base_url') END FROM account_credentials AS c WHERE c.account_ref = a.account_ref), '')", "''"),
		optionalColumn(available, tableCredentials,
			"COALESCE((SELECT CASE WHEN json_valid(c.credential_json) THEN json_extract(c.credential_json, '$.model_ids') END FROM account_credentials AS c WHERE c.account_ref = a.account_ref), '[]')", "'[]'"),
		optionalColumn(available, tableCredentials,
			"COALESCE((SELECT CASE WHEN json_valid(c.credential_json) THEN json_extract(c.credential_json, '$.protocol') END FROM account_credentials AS c WHERE c.account_ref = a.account_ref), '')", "''"),
		optionalColumn(available, tableUIState,
			"COALESCE((SELECT u.display_name FROM account_ui_state AS u WHERE u.account_ref = a.account_ref), '')", "''"),
		optionalColumn(available, tableUIState,
			"COALESCE((SELECT u.auth_mode FROM account_ui_state AS u WHERE u.account_ref = a.account_ref), '')", "''"),
		optionalColumn(available, tableUIState,
			"COALESCE((SELECT u.api_key_mode FROM account_ui_state AS u WHERE u.account_ref = a.account_ref), 0)", "0"),
		optionalColumn(available, tableUIState,
			"COALESCE((SELECT u.oauth_pending FROM account_ui_state AS u WHERE u.account_ref = a.account_ref), 0)", "0"),
		optionalColumn(available, tableUIState,
			"COALESCE((SELECT u.updated_at_ms FROM account_ui_state AS u WHERE u.account_ref = a.account_ref), 0)", "0"),
		optionalColumn(available, tableUIState,
			"COALESCE((SELECT u.base_url FROM account_ui_state AS u WHERE u.account_ref = a.account_ref), '')", "''"),
		optionalColumn(available, tableProfiles,
			"COALESCE((SELECT p.display_name FROM account_profiles AS p WHERE p.account_ref = a.account_ref), '')", "''"),
		// 资料表没有 email 时回落凭据里的 email：agy 是凭据带 email、资料表缺失
		// （2026-11-11 用 Go 登录的账号就是这样），账号页因此显示不出邮箱。
		optionalColumn(available, tableProfiles,
			"COALESCE(NULLIF((SELECT p.email FROM account_profiles AS p WHERE p.account_ref = a.account_ref), ''), "+
				optionalColumn(available, tableCredentials,
					"(SELECT CASE WHEN json_valid(c.credential_json) THEN json_extract(c.credential_json, '$.email') END"+
						" FROM account_credentials AS c WHERE c.account_ref = a.account_ref)",
					"''")+
				", '')", "''"),
		optionalColumn(available, tableIdentities,
			"COALESCE((SELECT i.display_name FROM account_identities AS i WHERE i.account_ref = a.account_ref), '')", "''"),
		optionalColumn(available, tableIdentities,
			"COALESCE((SELECT i.email FROM account_identities AS i WHERE i.account_ref = a.account_ref), '')", "''"),
		optionalColumn(available, tableIdentities,
			"COALESCE((SELECT i.phone FROM account_identities AS i WHERE i.account_ref = a.account_ref), '')", "''"),
		optionalColumn(available, tableIdentities,
			"COALESCE((SELECT i.nickname FROM account_identities AS i WHERE i.account_ref = a.account_ref), '')", "''"),
		optionalColumn(available, tableProfiles,
			"COALESCE((SELECT p.subscription_kind FROM account_profiles AS p WHERE p.account_ref = a.account_ref), '')", "''"),
		optionalColumn(available, tableProfiles,
			"COALESCE((SELECT p.subscription_raw FROM account_profiles AS p WHERE p.account_ref = a.account_ref), '')", "''"),
		optionalColumn(available, tableSnapshots,
			"COALESCE((SELECT s.quota_status FROM account_usage_snapshots AS s WHERE s.account_ref = a.account_ref), '')", "''"),
		optionalColumn(available, tableSnapshots,
			"COALESCE((SELECT s.quota_reason FROM account_usage_snapshots AS s WHERE s.account_ref = a.account_ref), '')", "''"),
		optionalColumn(available, tableSnapshots,
			"COALESCE((SELECT s.remaining_bps FROM account_usage_snapshots AS s WHERE s.account_ref = a.account_ref), 0)", "0"),
		optionalColumn(available, tableSnapshots,
			"COALESCE((SELECT s.has_numeric_remaining FROM account_usage_snapshots AS s WHERE s.account_ref = a.account_ref), 0)", "0"),
		optionalColumn(available, tableSnapshots,
			"COALESCE((SELECT s.captured_at_ms FROM account_usage_snapshots AS s WHERE s.account_ref = a.account_ref), 0)", "0"),
		// 快照文档整份下发：账号页要按里面的 models/entries 渲染剩余额度与重置窗口，
		// 只给物化标量（remaining_bps 等）时页面没有可展示的明细。
		optionalColumn(available, tableSnapshots,
			"COALESCE((SELECT s.payload_json FROM account_usage_snapshots AS s WHERE s.account_ref = a.account_ref), '')", "''"),
		optionalColumn(available, tableDefaults,
			"COALESCE((SELECT 1 FROM account_defaults AS d WHERE d.provider_id = a.provider_id AND d.account_ref = a.account_ref LIMIT 1), 0)", "0"),
		optionalColumn(available, tableModels,
			"(SELECT COUNT(*) FROM account_models AS m WHERE m.account_ref = a.account_ref"+
				" AND (m.manual_policy = 'force_enable'"+
				" OR (m.manual_policy = 'inherit' AND m.upstream_available = 1)))", "0"),
		// zcode 的服务区域（zai / bigmodel）来自凭据里的 oauth:active_provider。
		// 同邮箱的双区域账号只能靠它区分，缺失时留空由前端按「未判定」渲染。
		optionalColumn(available, tableCredentials,
			`COALESCE((SELECT CASE WHEN json_valid(c.credential_json)`+
				` THEN json_extract(c.credential_json, '$."native_auth_json"."credentials"."oauth:active_provider"') END`+
				` FROM account_credentials AS c WHERE c.account_ref = a.account_ref), '')`, "''"),
		// 国内站共享账号身份：同一 uid 在 codebuddycn / workbuddycn 下是同一个
		// 真实账号。实时视图按这个键把两个 Provider 绑定折成一张卡片。
		optionalColumn(available, tableCredentials,
			`COALESCE((SELECT CASE WHEN a.provider_id IN ('codebuddycn','workbuddycn')`+
				` AND json_valid(c.credential_json)`+
				` AND lower(COALESCE(json_extract(c.credential_json, '$."native_auth_json"."credentials"."auth"."domain"'), ''))`+
				` IN ('www.codebuddy.cn','www.workbuddy.cn','copilot.tencent.com')`+
				` AND COALESCE(json_extract(c.credential_json, '$."native_auth_json"."credentials"."account"."uid"'), '') <> ''`+
				` THEN 'codebuddy-cn:' || json_extract(c.credential_json, '$."native_auth_json"."credentials"."account"."uid"') END`+
				` FROM account_credentials AS c WHERE c.account_ref = a.account_ref), '')`, "''"),
	}
	conditions := []string{"a.account_ref > ?"}
	arguments := []any{query.AfterRef}
	if query.Provider != "" {
		conditions = append(conditions, "a.provider_id = ?")
		arguments = append(arguments, query.Provider)
	}
	if query.AccountRef != "" {
		conditions = append(conditions, "a.account_ref = ?")
		arguments = append(arguments, query.AccountRef)
	}
	arguments = append(arguments, query.Limit)
	statement := "SELECT\n  " + strings.Join(columns, ",\n  ") +
		"\nFROM accounts AS a\nWHERE " + strings.Join(conditions, " AND ") +
		"\nORDER BY a.account_ref\nLIMIT ?"
	return statement, arguments
}

// optionalColumn 在表存在时用真实表达式，缺表时退化成字面量默认值。
func optionalColumn(available map[string]bool, table, expression, fallback string) string {
	if available[table] {
		return expression
	}
	return fallback
}

// attachModelCooldowns 把调度器的持久化模型冷却合并进账号行。
//
// 读模型本身不判断"429 该不该屏蔽"；这里只投影仍在生效的 cooldown。
// 查不到账本时保持行原样，避免因为一张可选表把整页变成 500。
func (source *SQLiteSource) attachModelCooldowns(ctx context.Context, accountRows []Row) {
	byRef := make(map[string]*Row, len(accountRows))
	refs := make([]any, 0, len(accountRows))
	for index := range accountRows {
		ref := strings.TrimSpace(accountRows[index].AccountRef)
		if ref == "" {
			continue
		}
		if _, duplicate := byRef[ref]; duplicate {
			continue
		}
		byRef[ref] = &accountRows[index]
		refs = append(refs, ref)
	}
	if len(refs) == 0 {
		return
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(refs)), ",")
	arguments := make([]any, 0, len(refs)+1)
	arguments = append(arguments, time.Now().UnixMilli())
	arguments = append(arguments, refs...)
	statement := `SELECT account_ref, model_id,
	       COALESCE(NULLIF(cooldown_kind, ''), streak_kind),
	       cooldown_until_ms
	  FROM account_runtime_state
	 WHERE cooldown_until_ms > ? AND account_ref IN (` + placeholders + `)
	 ORDER BY account_ref, model_id`
	resultRows, err := source.db.QueryContext(ctx, statement, arguments...)
	if err != nil {
		return
	}
	defer func() {
		_ = resultRows.Close()
	}()
	for resultRows.Next() {
		var ref, modelID, cooldownKind string
		var cooldownUntilMS int64
		if err := resultRows.Scan(&ref, &modelID, &cooldownKind, &cooldownUntilMS); err != nil {
			return
		}
		row := byRef[strings.TrimSpace(ref)]
		modelID = strings.TrimSpace(modelID)
		if row == nil || modelID == "" {
			continue
		}
		row.RuntimeModels = append(row.RuntimeModels, map[string]any{
			"model":         modelID,
			"blocks":        []any{},
			"cooldownKind":  strings.TrimSpace(cooldownKind),
			"cooldownUntil": cooldownUntilMS,
		})
	}
}

func scanAccountFact(rows *sql.Rows) (accountFact, error) {
	var fact accountFact
	err := rows.Scan(
		&fact.AccountRef,
		&fact.Provider,
		&fact.CLIAccountID,
		&fact.Enabled,
		&fact.UpdatedAtMS,
		&fact.HasCredential,
		&fact.CredentialKind,
		&fact.CredentialBaseURL,
		&fact.CredentialModelIDsJSON,
		&fact.CredentialProtocol,
		&fact.UIDisplayName,
		&fact.UIAuthMode,
		&fact.UIAPIKeyMode,
		&fact.UIOAuthPending,
		&fact.UIStateUpdatedAtMS,
		&fact.UIBaseURL,
		&fact.ProfileName,
		&fact.ProfileEmail,
		&fact.IdentityDisplayName,
		&fact.IdentityEmail,
		&fact.IdentityPhone,
		&fact.IdentityNickname,
		&fact.Subscription,
		&fact.SubscriptionRaw,
		&fact.QuotaStatus,
		&fact.QuotaReason,
		&fact.RemainingBPS,
		&fact.HasRemaining,
		&fact.CapturedAtMS,
		&fact.SnapshotPayload,
		&fact.IsDefault,
		&fact.ModelCount,
		&fact.ZcodeRegion,
		&fact.SharedAccountKey,
	)
	if err != nil {
		return accountFact{}, fmt.Errorf("读取账号页行失败: %w", err)
	}
	return fact, nil
}
