package managementops

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/providerstorage/providerroot"
	"github.com/madou1217/ai_home/internal/runtime/platform"
	"github.com/madou1217/ai_home/internal/runtime/sessionownership"
)

type opencodeLayout struct {
	ID           string
	SessionTable string
	MessageTable string
	TypeColumn   string
}

var opencodeLayouts = []opencodeLayout{
	{ID: "session_v2", SessionTable: "session_v2", MessageTable: "session_message", TypeColumn: "type"},
	{ID: "session_legacy", SessionTable: "session", MessageTable: "message", TypeColumn: ""},
}

type opencodeMessageRow struct {
	LayoutPriority   int
	RowID            int64
	MessageID        string
	SessionID        string
	MessageType      string
	MessageCreatedAt int64
	MessageUpdatedAt int64
	MessageData      string
	SessionDirectory string
	SessionPath      string
	SessionTitle     string
	SessionModel     string
	SessionVersion   string
	SessionStartedAt int64
	SessionUpdatedAt int64
	ProjectWorktree  string
	ProjectName      string
}

const (
	opencodePageSize      = 2000
	opencodeCursorOverlap = 2000
)

// discoverOpenCodeUsageFiles 按物理文件身份 (dev, inode) 去重。
// 各账号投影运行目录里的 opencode.db 常常是指向同一个宿主库的多份硬链接路径，
// 只用路径字符串去重会把同一个 1.5GB 库反复扫十几遍。
func discoverOpenCodeUsageFiles(hostHomeDir, aiHomeDir string) []string {
	var files []string
	seenInode := make(map[string]struct{})
	seenReal := make(map[string]struct{})

	addCandidate := func(cand string) {
		if cand == "" || !pathExists(cand) {
			return
		}
		st, err := os.Stat(cand)
		if err != nil || !st.Mode().IsRegular() {
			return
		}
		real := resolvePhysicalPath(cand)
		if _, dup := seenReal[real]; dup {
			return
		}
		if dev, ino := platform.FileIdentity(st); ino > 0 {
			key := strconv.FormatUint(dev, 10) + ":" + strconv.FormatUint(ino, 10)
			if _, dup := seenInode[key]; dup {
				seenReal[real] = struct{}{}
				return
			}
			seenInode[key] = struct{}{}
		}
		seenReal[real] = struct{}{}
		files = append(files, real)
	}

	addCandidate(filepath.Join(append([]string{hostHomeDir}, append(providerroot.NativeRoot("opencode"), "opencode.db")...)...))
	if aiHomeDir != "" {
		projRoot := filepath.Join(aiHomeDir, "run", "auth-projections", "opencode")
		for _, f := range listFilesRecursive(projRoot, func(_ string, name string) bool {
			return opencodeDBPatternRe.MatchString(name)
		}) {
			addCandidate(f)
		}
	}
	sort.Strings(files)
	return files
}

func opencodeKnownAccountRefs(ctx context.Context, store *UsageStore) map[string]bool {
	known := make(map[string]bool)
	if store == nil || store.db == nil {
		return known
	}
	rows, err := store.db.QueryContext(ctx, `SELECT account_ref FROM accounts`)
	if err != nil {
		return known
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var ref string
		if rows.Scan(&ref) == nil && ref != "" {
			known[ref] = true
		}
	}
	return known
}

func opencodeAccountFromDirectory(dir string) string {
	for _, seg := range strings.Split(strings.TrimSpace(dir), "/") {
		seg = strings.TrimSpace(seg)
		if isAccountRefFormat(seg) {
			return seg
		}
	}
	return ""
}

// scanOpenCodeFile 增量扫描 opencode SQLite 库。
//
// 旧实现每次 mtime 变化都全表拉取 message/session_message（其中 session_message 的 data
// 总计超过 1.2GB JSON 大字段）并在内存建 map 重算，导致扫描耗时数十秒到数分钟、反复超时。
// 这里改为：
//   - 每个消息表按 rowid 游标分页（keyset pagination，page=2000）读取；
//   - 首轮全量补历史，之后只回看最近 opencodeCursorOverlap 行以捕获流式就地更新；
//   - 用 UpsertUsageBatch（仅 token 增长才更新）避免无变化行反复写库弄脏 rollup；
//   - prompt_count 只累加本次新插入的 prompt 事件数，消除历史重复累加；
//   - 按 session 归属（官方归属文件 / 会话目录中的账号目录）补齐 account_ref 并就地校正历史空归属。
func scanOpenCodeFile(ctx context.Context, store *UsageStore, filePath string, nowFn func() time.Time) (fileScanOutcome, error) {
	if !pathExists(filePath) {
		return fileScanOutcome{}, nil
	}
	fpSize, fpMtime := readSQLiteDBChangeFingerprint(filePath)
	currentState, err := store.GetFileState(ctx, filePath)
	if err != nil {
		return fileScanOutcome{}, err
	}
	prevMtime := contextFloat64(currentState.ScanContext, "mtimeMs")
	if fpSize <= currentState.Size && fpMtime <= prevMtime {
		return fileScanOutcome{}, nil
	}

	db, err := sql.Open("sqlite", buildReadOnlySQLiteDSN(filePath))
	if err != nil {
		return fileScanOutcome{}, err
	}
	defer func() { _ = db.Close() }()
	db.SetMaxOpenConns(1)
	_, _ = db.ExecContext(ctx, `PRAGMA query_only = ON`)

	hasProj := sqliteHasTable(ctx, db, "project")
	aiHomeDir := filepath.Dir(store.dbPath)
	ownerBySession := sessionownership.LoadNative(aiHomeDir, "opencode")
	knownAccounts := opencodeKnownAccountRefs(ctx, store)

	resolveAcct := func(sid, sessDir string) string {
		if ref := strings.TrimSpace(ownerBySession[sid]); ref != "" && (len(knownAccounts) == 0 || knownAccounts[ref]) {
			return ref
		}
		ref := opencodeAccountFromDirectory(sessDir)
		if ref != "" && knownAccounts[ref] {
			return ref
		}
		return ""
	}

	// 读取旧 rowID 游标（存于 ScanContext.rowIDs）
	prevRowIDs := make(map[string]int64)
	if rawMap, ok := currentState.ScanContext["rowIDs"].(map[string]any); ok {
		for k, v := range rawMap {
			prevRowIDs[k] = int64Val(v)
		}
	}
	nextRowIDs := make(map[string]int64, len(prevRowIDs))
	for k, v := range prevRowIDs {
		nextRowIDs[k] = v
	}

	sessionAcctByID := make(map[string]string)
	var totalRecords, totalPrompts int
	var bytesRead int64

	for layoutIdx, layout := range opencodeLayouts {
		if !sqliteHasTable(ctx, db, layout.SessionTable) || !sqliteHasTable(ctx, db, layout.MessageTable) {
			continue
		}
		typeCol := "NULL AS message_type"
		if layout.TypeColumn != "" {
			typeCol = layout.MessageTable + "." + layout.TypeColumn + " AS message_type"
		}
		projSelect := "NULL AS project_worktree, NULL AS project_name"
		projJoin := ""
		if hasProj {
			projSelect = "project.worktree AS project_worktree, project.name AS project_name"
			projJoin = " LEFT JOIN project ON project.id = " + layout.SessionTable + ".project_id"
		}
		selectCols := fmt.Sprintf(`
			%s.rowid AS message_rowid,
			%s.id AS message_id,
			%s.session_id AS session_id,
			%s,
			%s.time_created AS message_time_created,
			%s.time_updated AS message_time_updated,
			%s.data AS message_data,
			%s.directory AS session_directory,
			%s.path AS session_path,
			%s.title AS session_title,
			%s.model AS session_model,
			%s.version AS session_version,
			%s.time_created AS session_time_created,
			%s.time_updated AS session_time_updated,
			%s`,
			layout.MessageTable, layout.MessageTable, layout.MessageTable, typeCol,
			layout.MessageTable, layout.MessageTable, layout.MessageTable,
			layout.SessionTable, layout.SessionTable, layout.SessionTable,
			layout.SessionTable, layout.SessionTable, layout.SessionTable,
			layout.SessionTable, projSelect,
		)

		prevMax := prevRowIDs[layout.MessageTable]
		cursor := int64(0)
		if prevMax > opencodeCursorOverlap {
			cursor = prevMax - opencodeCursorOverlap
		}
		maxSeen := prevMax

		for {
			q := fmt.Sprintf(`
				SELECT %s
				FROM %s
				LEFT JOIN %s ON %s.id = %s.session_id%s
				WHERE %s.rowid > ?
				ORDER BY %s.rowid ASC
				LIMIT %d`,
				selectCols,
				layout.MessageTable, layout.SessionTable, layout.SessionTable, layout.MessageTable, projJoin,
				layout.MessageTable, layout.MessageTable, opencodePageSize,
			)
			rows, qErr := db.QueryContext(ctx, q, cursor)
			if qErr != nil {
				return fileScanOutcome{}, qErr
			}
			page := make([]opencodeMessageRow, 0, opencodePageSize)
			for rows.Next() {
				var msgID, sessID, msgType, msgData, sessDir, sessPath, sessTitle, sessModel, sessVer, projWorktree, projName sql.NullString
				var msgCreated, msgUpdated, sessCreated, sessUpdated sql.NullInt64
				var rowID sql.NullInt64
				if sErr := rows.Scan(
					&rowID, &msgID, &sessID, &msgType, &msgCreated, &msgUpdated, &msgData,
					&sessDir, &sessPath, &sessTitle, &sessModel, &sessVer, &sessCreated, &sessUpdated,
					&projWorktree, &projName,
				); sErr != nil {
					_ = rows.Close()
					return fileScanOutcome{}, sErr
				}
				row := opencodeMessageRow{
					LayoutPriority:   layoutIdx,
					RowID:            rowID.Int64,
					MessageID:        strings.TrimSpace(msgID.String),
					SessionID:        strings.TrimSpace(sessID.String),
					MessageType:      strings.TrimSpace(msgType.String),
					MessageCreatedAt: msgCreated.Int64,
					MessageUpdatedAt: msgUpdated.Int64,
					MessageData:      msgData.String,
					SessionDirectory: strings.TrimSpace(sessDir.String),
					SessionPath:      strings.TrimSpace(sessPath.String),
					SessionTitle:     strings.TrimSpace(sessTitle.String),
					SessionModel:     strings.TrimSpace(sessModel.String),
					SessionVersion:   strings.TrimSpace(sessVer.String),
					SessionStartedAt: sessCreated.Int64,
					SessionUpdatedAt: sessUpdated.Int64,
					ProjectWorktree:  strings.TrimSpace(projWorktree.String),
					ProjectName:      strings.TrimSpace(projName.String),
				}
				page = append(page, row)
				bytesRead += int64(len(row.MessageData)) + 128
				if row.RowID > maxSeen {
					maxSeen = row.RowID
				}
			}
			rErr := rows.Err()
			_ = rows.Close()
			if rErr != nil {
				return fileScanOutcome{}, rErr
			}
			if len(page) == 0 {
				break
			}
			cursor = page[len(page)-1].RowID

			ins, pIns, pErr := store.persistOpenCodePage(ctx, page, resolveAcct, sessionAcctByID)
			if pErr != nil {
				return fileScanOutcome{}, pErr
			}
			totalRecords += ins
			totalPrompts += pIns

			if len(page) < opencodePageSize {
				break
			}
		}
		nextRowIDs[layout.MessageTable] = maxSeen
	}

	// 用本次已确认归属的 session 映射就地修正历史 opencode session_db 行的空 account_ref（走 session_id 索引）。
	if err := store.reconcileOpenCodeAccounts(ctx, sessionAcctByID); err != nil {
		return fileScanOutcome{}, err
	}

	if err := store.SetFileState(ctx, filePath, UsageFileState{
		Size:   fpSize,
		Offset: fpSize,
		ScanContext: map[string]any{
			"mtimeMs":      fpMtime,
			"rowIDs":       nextRowIDs,
			"recordsCount": totalRecords,
			"updatedAtMs":  nowFn().UnixMilli(),
		},
	}); err != nil {
		return fileScanOutcome{}, err
	}
	return fileScanOutcome{Records: totalRecords, Prompts: totalPrompts, BytesRead: bytesRead}, nil
}

func (store *UsageStore) persistOpenCodePage(
	ctx context.Context,
	page []opencodeMessageRow,
	resolveAcct func(sid, sessDir string) string,
	sessionAcctByID map[string]string,
) (int, int, error) {
	// 同一页内按 MessageID 去重，避免重复行重复入账。
	var records []UsageRecordInput
	sessionInfo := make(map[string]UsageSessionInput)
	sessionPromptEvents := make(map[string][]UsagePromptEventInput)
	seenKey := make(map[string]struct{}, len(page))

	for _, row := range page {
		dedupKey := "row:" + strconv.FormatInt(row.RowID, 10)
		if row.MessageID != "" {
			dedupKey = "m:" + row.MessageID
		}
		if _, dup := seenKey[dedupKey]; dup {
			continue
		}
		seenKey[dedupKey] = struct{}{}

		sid := strings.TrimSpace(row.SessionID)
		if sid == "" {
			continue
		}
		tsMS := toTimestampMS(row.MessageCreatedAt)
		if tsMS == 0 {
			tsMS = toTimestampMS(row.MessageUpdatedAt)
		}
		cwd := row.SessionDirectory
		if cwd == "" {
			cwd = row.SessionPath
		}
		if cwd == "" {
			cwd = row.ProjectWorktree
		}
		projFallback := row.ProjectName
		if projFallback == "" {
			projFallback = row.SessionTitle
		}
		sess, ok := sessionInfo[sid]
		if !ok {
			sess = UsageSessionInput{
				Provider:    "opencode",
				SessionID:   sid,
				CWD:         cwd,
				Project:     inferProjectFromCwd(cwd, projFallback),
				StartedAtMS: toTimestampMS(row.SessionStartedAt),
				UpdatedAtMS: toTimestampMS(row.SessionUpdatedAt),
			}
		}
		if tsMS > 0 {
			if sess.StartedAtMS == 0 || tsMS < sess.StartedAtMS {
				sess.StartedAtMS = tsMS
			}
			if tsMS > sess.UpdatedAtMS {
				sess.UpdatedAtMS = tsMS
			}
		}
		sessionInfo[sid] = sess

		acct := resolveAcct(sid, row.SessionDirectory)
		if acct != "" {
			sessionAcctByID[sid] = acct
		}

		data := safeParseJSONMap(row.MessageData)
		role := strings.ToLower(row.MessageType)
		if role == "" {
			role = strings.ToLower(strVal(data, "role"))
		}
		if role == "user" {
			if tsMS > 0 {
				ek := "opencode:prompt:" + row.MessageID
				if row.MessageID == "" {
					ek = fmt.Sprintf("opencode:prompt:row:%d", row.RowID)
				}
				sessionPromptEvents[sid] = append(sessionPromptEvents[sid], UsagePromptEventInput{
					Provider:    "opencode",
					SessionID:   sid,
					TimestampMS: tsMS,
					EventKey:    ek,
				})
			}
			continue
		}
		if role != "assistant" && role != "compaction" {
			continue
		}
		inTok, outTok, reasTok, crTok, cwTok, totalTok := extractOpenCodeTokens(data)
		if inTok == 0 && outTok == 0 && reasTok == 0 && crTok == 0 && cwTok == 0 && totalTok == 0 {
			continue
		}
		model := parseOpenCodeMessageModel(data, row.SessionModel)
		if model == "" || model == "<synthetic>" || model == "delivery-mirror" {
			continue
		}
		ek := "opencode:message:" + row.MessageID
		if row.MessageID == "" {
			ek = fmt.Sprintf("opencode:usage:row:%d:%d", row.RowID, tsMS)
		}
		records = append(records, UsageRecordInput{
			EventKey:                 ek,
			Provider:                 "opencode",
			AccountRef:               acct,
			SourceKind:               "session_db",
			SessionID:                sid,
			Model:                    model,
			InputTokens:              maxInt64Zero(inTok - crTok),
			OutputTokens:             outTok,
			CacheReadInputTokens:     crTok,
			CacheCreationInputTokens: cwTok,
			ReasoningOutputTokens:    reasTok,
			TotalTokens:              totalTok,
			TimestampMS:              tsMS,
			Project:                  sess.Project,
			CWD:                      sess.CWD,
		})
	}

	ins, err := store.UpsertUsageBatch(ctx, records)
	if err != nil {
		return 0, 0, err
	}
	totalPromptIns := 0
	for sid, events := range sessionPromptEvents {
		pIns, pErr := store.InsertPromptEvents(ctx, events)
		if pErr != nil {
			return ins, totalPromptIns, pErr
		}
		totalPromptIns += pIns
		if s, ok := sessionInfo[sid]; ok {
			s.PromptCount = pIns
			sessionInfo[sid] = s
		}
	}
	if len(sessionInfo) > 0 {
		list := make([]UsageSessionInput, 0, len(sessionInfo))
		for _, s := range sessionInfo {
			list = append(list, s)
		}
		if _, err := store.UpsertSessions(ctx, list); err != nil {
			return ins, totalPromptIns, err
		}
	}
	return ins, totalPromptIns, nil
}

func (store *UsageStore) reconcileOpenCodeAccounts(ctx context.Context, sessionAcctByID map[string]string) error {
	if len(sessionAcctByID) == 0 || store == nil || store.db == nil {
		return nil
	}
	sids := make([]string, 0, len(sessionAcctByID))
	for sid, acct := range sessionAcctByID {
		if sid != "" && acct != "" {
			sids = append(sids, sid)
		}
	}
	sort.Strings(sids)
	var changed int
	err := store.runImmediateTx(ctx, func(tx *sql.Tx) error {
		stmt, pErr := tx.PrepareContext(ctx, `
			UPDATE model_usage_records
			SET account_ref = ?
			WHERE provider = 'opencode' AND source_kind = 'session_db' AND session_id = ? AND account_ref IS NOT ?`)
		if pErr != nil {
			return pErr
		}
		defer func() { _ = stmt.Close() }()
		for _, sid := range sids {
			acct := sessionAcctByID[sid]
			res, exErr := stmt.ExecContext(ctx, acct, sid, acct)
			if exErr != nil {
				return exErr
			}
			if n, _ := res.RowsAffected(); n > 0 {
				changed += int(n)
			}
		}
		return nil
	})
	if err == nil && changed > 0 {
		store.InvalidateStatsCache()
	}
	return err
}

func extractOpenCodeTokens(data map[string]any) (in, out, reason, cacheRead, cacheWrite, total int64) {
	if data == nil {
		return
	}
	tokens := mapVal(data, "tokens")
	cache := mapVal(tokens, "cache")
	in = int64FromMap(tokens, "input", "prompt_tokens", "input_tokens")
	if in == 0 {
		in = int64FromMap(data, "input_tokens")
	}
	out = int64FromMap(tokens, "output", "completion_tokens", "output_tokens")
	if out == 0 {
		out = int64FromMap(data, "output_tokens")
	}
	reason = int64FromMap(tokens, "reasoning", "reasoning_tokens")
	if reason == 0 {
		reason = int64FromMap(data, "reasoning_tokens")
	}
	cacheRead = int64FromMap(cache, "read")
	if cacheRead == 0 {
		cacheRead = int64FromMap(tokens, "cache_read", "cache_read_tokens")
	}
	if cacheRead == 0 {
		cacheRead = int64FromMap(data, "cache_read_tokens")
	}
	cacheWrite = int64FromMap(cache, "write")
	if cacheWrite == 0 {
		cacheWrite = int64FromMap(tokens, "cache_write", "cache_write_tokens")
	}
	if cacheWrite == 0 {
		cacheWrite = int64FromMap(data, "cache_write_tokens")
	}
	total = int64FromMap(tokens, "total", "total_tokens")
	if total == 0 {
		total = int64FromMap(data, "total_tokens")
	}
	if total == 0 {
		total = in + out + reason + cacheRead + cacheWrite
	}
	return
}

func parseOpenCodeMessageModel(data map[string]any, sessionModelRaw string) string {
	joinProvModel := func(prov, model string) string {
		if prov != "" && model != "" && !strings.HasPrefix(model, prov+"/") {
			return prov + "/" + model
		}
		return model
	}
	if mid := strVal(data, "modelID"); mid != "" {
		return joinProvModel(strVal(data, "providerID"), mid)
	}
	if data != nil {
		if mStr, ok := data["model"].(string); ok && strings.TrimSpace(mStr) != "" {
			return strings.TrimSpace(mStr)
		}
		if mMap := mapVal(data, "model"); mMap != nil {
			if mid := strVal(mMap, "id", "modelID", "modelId"); mid != "" {
				return joinProvModel(strVal(mMap, "providerID", "providerId"), mid)
			}
		}
	}
	if sessionModelRaw != "" {
		if smMap := safeParseJSONMap(sessionModelRaw); smMap != nil {
			if mid := strVal(smMap, "id", "modelID"); mid != "" {
				return joinProvModel(strVal(smMap, "providerID", "providerId"), mid)
			}
		}
		return strings.TrimSpace(sessionModelRaw)
	}
	return ""
}
