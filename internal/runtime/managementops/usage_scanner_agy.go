package managementops

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	nativeusage "github.com/madou1217/ai_home/internal/adapters/agy/nativeusage"
	"github.com/madou1217/ai_home/internal/adapters/providerstorage/providerroot"
	"github.com/madou1217/ai_home/internal/runtime/sessionownership"
)

const (
	agyUsageSourceKind = "session_db"
	agyScannerTag      = "agy-gen-metadata-v1"
	// 增量扫描回看最近若干代：agy 会就地更新正在进行的最后一两代 usage 行。
	agyIncrementalOverlapGens = int64(16)
)

type agySessionOwner struct {
	accountRef string
	gateway    bool
}

// scanAgyProvider 扫描 agy 本地会话 SQLite 库（conversations/*.db）里的模型代次用量。
// 之前扫描器误把 agy 当成不可解析的 protobuf 文件直接标 unavailable，导致直连 agy 会话零入账。
func scanAgyProvider(
	ctx context.Context,
	opts ScanUsageOptions,
	hostHomeDir string,
	aiHomeDir string,
	nowFn func() time.Time,
) providerScanCounters {
	if opts.Store == nil {
		return providerScanCounters{Reason: "usage_store_unavailable"}
	}
	root := agyConversationsDir(hostHomeDir)
	entries, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return providerScanCounters{}
		}
		return providerScanCounters{Errors: 1, Reason: "agy_conversations_dir_unreadable"}
	}
	var files []string
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".db") {
			continue
		}
		full := filepath.Join(root, entry.Name())
		if pathExists(full) {
			files = append(files, full)
		}
	}
	sort.Strings(files)
	if len(files) == 0 {
		return providerScanCounters{}
	}

	owners := loadAgySessionOwners(aiHomeDir)
	fallbackAccount := resolveFallbackAgyAccountRef(ctx, opts)
	return scanProviderFiles(files, -1, func(filePath string, _ int64) (fileScanOutcome, error) {
		return scanAgyConversationFile(ctx, opts.Store, filePath, owners, fallbackAccount, nowFn)
	})
}

func agyConversationsDir(hostHomeDir string) string {
	segments := providerroot.NativeRoot("agy")
	if len(segments) == 0 {
		segments = []string{".gemini", "antigravity-cli"}
	}
	parts := append([]string{strings.TrimSpace(hostHomeDir)}, segments...)
	parts = append(parts, "conversations")
	return filepath.Join(parts...)
}

// loadAgySessionOwners 读取 agy 会话归属（含 gateway 标记）。
// gateway=true 的会话用量已由网关账本记录，本地扫描必须跳过以免重复计数。
func loadAgySessionOwners(aiHomeDir string) map[string]agySessionOwner {
	home := strings.TrimSpace(aiHomeDir)
	if home == "" {
		return nil
	}
	dir := sessionownership.Dir(home)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	out := make(map[string]agySessionOwner)
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasPrefix(name, "agy-") || !strings.HasSuffix(name, ".json") {
			continue
		}
		raw, readErr := os.ReadFile(filepath.Join(dir, name))
		if readErr != nil {
			continue
		}
		var record sessionownership.Record
		if json.Unmarshal(raw, &record) != nil {
			continue
		}
		if !strings.EqualFold(strings.TrimSpace(record.Provider), "agy") {
			continue
		}
		sid := strings.TrimSpace(record.SessionID)
		if sid == "" {
			continue
		}
		out[sid] = agySessionOwner{
			accountRef: strings.TrimSpace(record.AccountRef),
			gateway:    record.Gateway,
		}
	}
	return out
}

// resolveFallbackAgyAccountRef 当会话归属文件缺失且只有一个启用的 agy 账号时兜底归属。
func resolveFallbackAgyAccountRef(ctx context.Context, opts ScanUsageOptions) string {
	if opts.Store == nil || opts.Store.DB() == nil {
		return ""
	}
	rows, err := opts.Store.DB().QueryContext(ctx, `
		SELECT DISTINCT account_ref FROM accounts
		WHERE lower(provider_id) = 'agy' AND enabled = 1`)
	if err != nil {
		return ""
	}
	defer func() { _ = rows.Close() }()
	seen := make(map[string]struct{})
	for rows.Next() {
		var ref string
		if rows.Scan(&ref) == nil && isAccountRefFormat(ref) {
			seen[strings.TrimSpace(ref)] = struct{}{}
		}
	}
	if len(seen) != 1 {
		return ""
	}
	for ref := range seen {
		return ref
	}
	return ""
}

func scanAgyConversationFile(
	ctx context.Context,
	store *UsageStore,
	filePath string,
	owners map[string]agySessionOwner,
	fallbackAccount string,
	nowFn func() time.Time,
) (fileScanOutcome, error) {
	sessionID := strings.TrimSuffix(filepath.Base(filePath), ".db")
	if sessionID == "" {
		return fileScanOutcome{}, nil
	}
	owner, hasOwner := owners[sessionID]
	if hasOwner && owner.gateway {
		// 网关会话由网关账本入账；记录文件指纹避免每轮重复打开。
		fpSize, fpMtime := readSQLiteDBChangeFingerprint(filePath)
		_ = store.SetFileState(ctx, filePath, UsageFileState{
			Size:        fpSize,
			Offset:      fpSize,
			ScanContext: map[string]any{"scanner": agyScannerTag, "mtimeMs": fpMtime, "skippedGateway": true},
		})
		return fileScanOutcome{}, nil
	}

	accountRef := fallbackAccount
	if hasOwner && isAccountRefFormat(owner.accountRef) {
		accountRef = strings.TrimSpace(owner.accountRef)
	}

	fpSize, fpMtime := readSQLiteDBChangeFingerprint(filePath)
	curState, err := store.GetFileState(ctx, filePath)
	if err != nil {
		return fileScanOutcome{}, err
	}
	prevLastGen := contextInt64(curState.ScanContext, "lastGenIdx")
	prevMaxPromptStep := contextInt64(curState.ScanContext, "lastPromptStepIdx")
	stateAccount := contextString(curState.ScanContext, "accountRef")
	full := contextString(curState.ScanContext, "scanner") != agyScannerTag || prevLastGen <= 0
	if contextBool(curState.ScanContext, "skippedGateway") {
		full = true
	}
	if !full &&
		fpSize <= curState.Size &&
		fpMtime <= contextFloat64(curState.ScanContext, "mtimeMs") &&
		stateAccount == accountRef {
		return fileScanOutcome{}, nil
	}

	db, err := sql.Open("sqlite", buildReadOnlySQLiteDSN(filePath))
	if err != nil {
		return fileScanOutcome{}, err
	}
	defer func() { _ = db.Close() }()
	db.SetMaxOpenConns(1)
	_, _ = db.ExecContext(ctx, `PRAGMA query_only = ON`)

	if !nativeusage.HasConversationTables(ctx, db) {
		_ = store.SetFileState(ctx, filePath, UsageFileState{
			Size:        fpSize,
			Offset:      fpSize,
			ScanContext: map[string]any{"scanner": agyScannerTag, "mtimeMs": fpMtime, "lastGenIdx": fpSize, "accountRef": accountRef, "notConversation": true},
		})
		return fileScanOutcome{}, nil
	}

	summary, err := nativeusage.ReadSummary(ctx, db)
	if err != nil {
		return fileScanOutcome{}, err
	}
	if summary.GenCount == 0 {
		_ = store.SetFileState(ctx, filePath, UsageFileState{
			Size:        fpSize,
			Offset:      fpSize,
			ScanContext: map[string]any{"scanner": agyScannerTag, "mtimeMs": fpMtime, "lastGenIdx": 0, "accountRef": accountRef},
		})
		return fileScanOutcome{}, nil
	}
	// agy 回退/分叉会删除尾部行：发现行数或最大下标回退时全量对账清理陈旧记录。
	if !full && (summary.MaxGenIndex < prevLastGen || summary.GenCount < contextInt64(curState.ScanContext, "genCount")) {
		full = true
	}

	fromGenIdx := int64(0)
	fromPromptIdx := int64(0)
	if !full {
		fromGenIdx = prevLastGen - agyIncrementalOverlapGens
		if fromGenIdx < 0 {
			fromGenIdx = 0
		}
		fromPromptIdx = prevMaxPromptStep - agyIncrementalOverlapGens
		if fromPromptIdx < 0 {
			fromPromptIdx = 0
		}
	}

	cwd := nativeusage.ReadCWD(ctx, db)
	project := ""
	if cwd != "" {
		project = filepath.Base(filepath.Clean(cwd))
	}

	gens, err := nativeusage.ReadGenerations(ctx, db, fromGenIdx, int64(fpMtime))
	if err != nil {
		return fileScanOutcome{}, err
	}
	records := make([]UsageRecordInput, 0, len(gens))
	var minTS, maxTS int64
	for _, g := range gens {
		if g.TimestampMS <= 0 || g.Model == "" {
			continue
		}
		input := g.InputTokens
		cacheWrite := g.CacheWriteTokens
		cacheRead := g.CacheReadTokens
		if input <= 0 && cacheRead == 0 && cacheWrite == 0 && g.OutputTokens == 0 && g.ReasoningTokens == 0 {
			continue
		}
		total := input + cacheWrite + cacheRead + g.OutputTokens + g.ReasoningTokens
		records = append(records, UsageRecordInput{
			EventKey:                 "agy:gen:" + sessionID + ":" + strconv.FormatInt(g.GenIndex, 10),
			Provider:                 "agy",
			AccountRef:               accountRef,
			SessionID:                sessionID,
			RequestID:                g.RequestID,
			SourceKind:               agyUsageSourceKind,
			Model:                    g.Model,
			InputTokens:              input,
			OutputTokens:             g.OutputTokens,
			CacheReadInputTokens:     cacheRead,
			CacheCreationInputTokens: cacheWrite,
			ReasoningOutputTokens:    g.ReasoningTokens,
			TotalTokens:              total,
			TimestampMS:              g.TimestampMS,
			Project:                  project,
			CWD:                      cwd,
		})
		if minTS == 0 || g.TimestampMS < minTS {
			minTS = g.TimestampMS
		}
		if g.TimestampMS > maxTS {
			maxTS = g.TimestampMS
		}
	}

	prompts, err := nativeusage.ReadPrompts(ctx, db, fromPromptIdx)
	if err != nil {
		return fileScanOutcome{}, err
	}
	promptEvents := make([]UsagePromptEventInput, 0, len(prompts))
	newPromptCount := 0
	for _, p := range prompts {
		promptEvents = append(promptEvents, UsagePromptEventInput{
			EventKey:    "agy:prompt:" + sessionID + ":" + strconv.FormatInt(p.StepIndex, 10),
			Provider:    "agy",
			SessionID:   sessionID,
			TimestampMS: p.TimestampMS,
		})
		if p.StepIndex > prevMaxPromptStep {
			newPromptCount++
		}
	}

	written, err := store.writeAgySessionUsage(ctx, sessionID, records, full)
	if err != nil {
		return fileScanOutcome{}, err
	}
	promptIns, err := store.InsertPromptEvents(ctx, promptEvents)
	if err != nil {
		return fileScanOutcome{}, err
	}
	if minTS > 0 {
		if _, sessErr := store.UpsertSessions(ctx, []UsageSessionInput{{
			Provider:    "agy",
			SessionID:   sessionID,
			Project:     project,
			CWD:         cwd,
			StartedAtMS: minTS,
			UpdatedAtMS: maxTS,
			PromptCount: newPromptCount,
		}}); sessErr != nil {
			return fileScanOutcome{}, sessErr
		}
	}

	nextPromptStep := prevMaxPromptStep
	if !full && summary.MaxPromptStep > nextPromptStep {
		nextPromptStep = summary.MaxPromptStep
	}
	if full {
		nextPromptStep = summary.MaxPromptStep
	}
	if err := store.SetFileState(ctx, filePath, UsageFileState{
		Size:   fpSize,
		Offset: fpSize,
		ScanContext: map[string]any{
			"scanner":           agyScannerTag,
			"mtimeMs":           fpMtime,
			"lastGenIdx":        summary.MaxGenIndex,
			"genCount":          summary.GenCount,
			"lastPromptStepIdx": nextPromptStep,
			"accountRef":        accountRef,
			"recordsCount":      len(records),
			"updatedAtMs":       nowFn().UnixMilli(),
		},
	}); err != nil {
		return fileScanOutcome{}, err
	}

	return fileScanOutcome{Records: written, Prompts: promptIns}, nil
}

// writeAgySessionUsage 写入 agy 会话用量；full=true 时同事务删除已被 agy 回退/删除的陈旧代次行。
func (s *UsageStore) writeAgySessionUsage(
	ctx context.Context,
	sessionID string,
	records []UsageRecordInput,
	full bool,
) (int, error) {
	normalized, err := s.normalizeUsageRecordBatch(ctx, records)
	if err != nil {
		return 0, err
	}
	var written int
	err = s.runImmediateTx(ctx, func(tx *sql.Tx) error {
		if len(normalized) > 0 {
			// agy 会话库会就地更新最后几代 usage，且归属文件可能后补 account_ref；
			// 本地会话库是该会话的真相源，按字段差异 upsert（不套用 Claude 只增不减的 partial 规则）。
			upsertStmt, pErr := tx.PrepareContext(ctx, `
				INSERT INTO model_usage_records (
					event_key, provider, account_ref, session_id, request_id, source_kind, model,
					input_tokens, output_tokens, cache_read_input_tokens, cache_creation_input_tokens,
					reasoning_output_tokens, total_tokens, cost_usd, timestamp_ms,
					project, cwd, git_branch, created_at_ms
				) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
				ON CONFLICT(event_key) DO UPDATE SET
					account_ref = excluded.account_ref, request_id = excluded.request_id,
					model = excluded.model, source_kind = excluded.source_kind,
					input_tokens = excluded.input_tokens, output_tokens = excluded.output_tokens,
					cache_read_input_tokens = excluded.cache_read_input_tokens,
					cache_creation_input_tokens = excluded.cache_creation_input_tokens,
					reasoning_output_tokens = excluded.reasoning_output_tokens,
					total_tokens = excluded.total_tokens, cost_usd = excluded.cost_usd,
					timestamp_ms = excluded.timestamp_ms, project = excluded.project, cwd = excluded.cwd
				WHERE model_usage_records.account_ref IS NOT excluded.account_ref
					OR model_usage_records.model IS NOT excluded.model
					OR model_usage_records.input_tokens IS NOT excluded.input_tokens
					OR model_usage_records.output_tokens IS NOT excluded.output_tokens
					OR model_usage_records.cache_read_input_tokens IS NOT excluded.cache_read_input_tokens
					OR model_usage_records.cache_creation_input_tokens IS NOT excluded.cache_creation_input_tokens
					OR model_usage_records.reasoning_output_tokens IS NOT excluded.reasoning_output_tokens
					OR model_usage_records.total_tokens IS NOT excluded.total_tokens
					OR model_usage_records.cost_usd IS NOT excluded.cost_usd
					OR model_usage_records.timestamp_ms IS NOT excluded.timestamp_ms
					OR model_usage_records.cwd IS NOT excluded.cwd`)
			if pErr != nil {
				return pErr
			}
			createdAtMS := s.now().UnixMilli()
			for _, r := range normalized {
				res, exErr := upsertStmt.ExecContext(ctx,
					r.EventKey, r.Provider, r.AccountRef, r.SessionID, r.RequestID, r.SourceKind, r.Model,
					r.InputTokens, r.OutputTokens, r.CacheReadInputTokens, r.CacheCreationInputTokens,
					r.ReasoningOutputTokens, r.TotalTokens, r.CostUSD, r.TimestampMS,
					r.Project, r.CWD, r.GitBranch, createdAtMS,
				)
				if exErr != nil {
					_ = upsertStmt.Close()
					return exErr
				}
				if rows, _ := res.RowsAffected(); rows > 0 {
					written++
				}
			}
			_ = upsertStmt.Close()
		}
		if !full {
			return nil
		}
		keep := make(map[string]struct{}, len(normalized))
		for _, r := range normalized {
			keep[r.EventKey] = struct{}{}
		}
		rows, qErr := tx.QueryContext(ctx, `
			SELECT event_key FROM model_usage_records
			WHERE provider = 'agy' AND source_kind = ? AND session_id = ?`, agyUsageSourceKind, sessionID)
		if qErr != nil {
			return qErr
		}
		var stale []string
		for rows.Next() {
			var key string
			if scanErr := rows.Scan(&key); scanErr != nil {
				_ = rows.Close()
				return scanErr
			}
			if _, ok := keep[key]; !ok {
				stale = append(stale, key)
			}
		}
		rErr := rows.Err()
		_ = rows.Close()
		if rErr != nil {
			return rErr
		}
		if len(stale) > 0 {
			delStmt, dErr := tx.PrepareContext(ctx, `
				DELETE FROM model_usage_records
				WHERE provider = 'agy' AND source_kind = ? AND session_id = ? AND event_key = ?`)
			if dErr != nil {
				return dErr
			}
			defer func() { _ = delStmt.Close() }()
			for _, key := range stale {
				if _, exErr := delStmt.ExecContext(ctx, agyUsageSourceKind, sessionID, key); exErr != nil {
					return exErr
				}
				written++
			}
		}
		return nil
	})
	if err == nil && written > 0 {
		s.InvalidateStatsCache()
	}
	return written, err
}
