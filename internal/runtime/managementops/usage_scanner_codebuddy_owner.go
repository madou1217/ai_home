package managementops

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/sessionownership"
)

type codebuddySessionOwner struct {
	Provider   string
	AccountRef string
}

// loadCodebuddyAccountProviders 返回 codebuddy 家族 accountRef -> 真实 provider_id 映射。
// 库中缺少 accounts 表（如纯用量投影库）时返回空映射，由调用方退回文件侧 provider。
func loadCodebuddyAccountProviders(ctx context.Context, db *sql.DB) map[string]string {
	out := make(map[string]string)
	if db == nil {
		return out
	}
	rows, err := db.QueryContext(ctx, `
		SELECT account_ref, provider_id FROM accounts
		WHERE provider_id IN ('codebuddy', 'codebuddycn', 'workbuddy', 'workbuddycn')`)
	if err != nil {
		return out
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var ref, prov string
		if rows.Scan(&ref, &prov) == nil {
			ref = strings.TrimSpace(ref)
			prov = strings.ToLower(strings.TrimSpace(prov))
			if ref != "" && prov != "" {
				out[ref] = prov
			}
		}
	}
	return out
}

func codebuddyProviderForRef(accountProviders map[string]string, ref, fallbackProv string) string {
	if p := strings.ToLower(strings.TrimSpace(accountProviders[ref])); p != "" {
		if _, ok := codebuddyFamilyProviderSet[p]; ok {
			return p
		}
	}
	return strings.ToLower(strings.TrimSpace(fallbackProv))
}

// collectCodebuddySessionOwners 汇总所有现存的「会话 ID -> (真实站点, accountRef)」证据：
//  1. run/persistent-sessions/*.json（兼容 native_id/account_ref 与 nativeSessionId/accountRef 两种写入格式）
//  2. 各账号投影下独立的 sessions/<pid>.json（CLI 实时写入，含精确 sessionId）；新发现的映射
//     同步落盘到 provider-session-owners，避免进程退出删除 sessions 文件后映射丢失
//  3. provider-session-owners 归属文件（官方 hook 上报 / 上面持久化的结果，优先级最高）
func collectCodebuddySessionOwners(
	aiHomeDir string,
	accountProviders map[string]string,
	nowFn func() time.Time,
) map[string]codebuddySessionOwner {
	owners := make(map[string]codebuddySessionOwner)
	home := strings.TrimSpace(aiHomeDir)
	if home == "" {
		return owners
	}
	if nowFn == nil {
		nowFn = time.Now
	}

	// 1) persistent-sessions：兼容两种历史 schema。
	persistDir := filepath.Join(home, "run", "persistent-sessions")
	if entries, err := os.ReadDir(persistDir); err == nil {
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
				continue
			}
			raw, rErr := os.ReadFile(filepath.Join(persistDir, entry.Name()))
			if rErr != nil {
				continue
			}
			var obj map[string]any
			if json.Unmarshal(raw, &obj) != nil {
				continue
			}
			if g, ok := boolVal(obj, "gateway"); ok && g {
				continue
			}
			ref := strings.TrimSpace(strVal(obj, "accountRef", "account_ref"))
			sid := strings.TrimSpace(strVal(obj, "nativeSessionId", "native_id", "sessionId"))
			if !isAccountRefFormat(ref) || sid == "" {
				continue
			}
			prov := codebuddyProviderForRef(accountProviders, ref, strVal(obj, "provider", "label", "identityProvider"))
			if _, ok := codebuddyFamilyProviderSet[prov]; !ok {
				continue
			}
			owners[sid] = codebuddySessionOwner{Provider: prov, AccountRef: ref}
		}
	}

	// 2) 各账号投影下的 sessions/<pid>.json（非软链目录，每个文件属于对应账号）。
	hookOwners := sessionownership.LoadAll(home)
	projRoot := filepath.Join(home, "run", "auth-projections")
	now := nowFn()
	if provEntries, err := os.ReadDir(projRoot); err == nil {
		for _, provEntry := range provEntries {
			if !provEntry.IsDir() {
				continue
			}
			prov := strings.ToLower(strings.TrimSpace(provEntry.Name()))
			if _, ok := codebuddyFamilyProviderSet[prov]; !ok {
				continue
			}
			provDir := filepath.Join(projRoot, provEntry.Name())
			acctEntries, aErr := os.ReadDir(provDir)
			if aErr != nil {
				continue
			}
			for _, acctEntry := range acctEntries {
				if !acctEntry.IsDir() || !isAccountRefFormat(acctEntry.Name()) {
					continue
				}
				ref := strings.TrimSpace(acctEntry.Name())
				resolvedProv := codebuddyProviderForRef(accountProviders, ref, prov)
				acctDir := filepath.Join(provDir, acctEntry.Name())
				cfgEntries, cErr := os.ReadDir(acctDir)
				if cErr != nil {
					continue
				}
				for _, cfgEntry := range cfgEntries {
					if !cfgEntry.IsDir() {
						continue
					}
					cfgName := cfgEntry.Name()
					if !strings.HasPrefix(cfgName, ".codebuddy") && !strings.HasPrefix(cfgName, ".workbuddy") {
						continue
					}
					sessDir := filepath.Join(acctDir, cfgName, "sessions")
					sessFiles, sErr := os.ReadDir(sessDir)
					if sErr != nil {
						continue
					}
					for _, sf := range sessFiles {
						if sf.IsDir() || !strings.HasSuffix(sf.Name(), ".json") {
							continue
						}
						raw, rErr := os.ReadFile(filepath.Join(sessDir, sf.Name()))
						if rErr != nil {
							continue
						}
						var doc map[string]any
						if json.Unmarshal(raw, &doc) != nil {
							continue
						}
						sid := strings.TrimSpace(strVal(doc, "sessionId", "session_id"))
						if sid == "" || !codebuddySessionIDRe.MatchString(sid) {
							continue
						}
						owners[sid] = codebuddySessionOwner{Provider: resolvedProv, AccountRef: ref}
						if hookOwners[resolvedProv][sid] != ref {
							// 首次发现即持久化，进程退出 sessions/<pid>.json 被清理后仍能归因。
							_ = sessionownership.Write(home, resolvedProv, sid, ref, false, now)
						}
					}
				}
			}
		}
	}

	// 3) provider-session-owners（hook 上报与上一步刚持久化的合并视图，优先级最高）。
	finalHooks := sessionownership.LoadAll(home)
	for prov, bySession := range finalHooks {
		prov = strings.ToLower(strings.TrimSpace(prov))
		if _, ok := codebuddyFamilyProviderSet[prov]; !ok {
			continue
		}
		for sid, ref := range bySession {
			if sid == "" || !isAccountRefFormat(ref) {
				continue
			}
			owners[sid] = codebuddySessionOwner{
				Provider:   codebuddyProviderForRef(accountProviders, ref, prov),
				AccountRef: strings.TrimSpace(ref),
			}
		}
	}

	return owners
}

// reconcileCodebuddySessionOwners 用已知会话归属直接校正库中已有 session_jsonl 记录的
// provider / account_ref（走 session_id 索引，无需重读数 GB 的 JSONL 文件）。
// 返回本次实际改动的行数（按 provider 分组），供扫描计数反映归属修复成果。
func reconcileCodebuddySessionOwners(
	ctx context.Context,
	store *UsageStore,
	sessionOwners map[string]codebuddySessionOwner,
) map[string]int {
	out := make(map[string]int)
	if store == nil || store.db == nil || len(sessionOwners) == 0 {
		return out
	}
	sids := make([]string, 0, len(sessionOwners))
	for sid, own := range sessionOwners {
		if sid != "" && own.AccountRef != "" {
			if _, ok := codebuddyFamilyProviderSet[own.Provider]; ok {
				sids = append(sids, sid)
			}
		}
	}
	sort.Strings(sids)
	if len(sids) == 0 {
		return out
	}

	changedTotal := 0
	err := store.runImmediateTx(ctx, func(tx *sql.Tx) error {
		recStmt, rErr := tx.PrepareContext(ctx, `
			UPDATE model_usage_records
			SET provider = ?, account_ref = ?
			WHERE session_id = ? AND source_kind = 'session_jsonl'
				AND provider IN ('codebuddy', 'codebuddycn', 'workbuddy', 'workbuddycn')
				AND (provider IS NOT ? OR account_ref IS NOT ?)`)
		if rErr != nil {
			return rErr
		}
		defer func() { _ = recStmt.Close() }()

		var promptStmt *sql.Stmt
		if stmt, pErr := tx.PrepareContext(ctx, `
			UPDATE model_usage_prompt_events
			SET provider = ?
			WHERE session_id = ?
				AND provider IN ('codebuddy', 'codebuddycn', 'workbuddy', 'workbuddycn')
				AND provider <> ?`); pErr == nil {
			promptStmt = stmt
		}
		if promptStmt != nil {
			defer func() { _ = promptStmt.Close() }()
		}

		for _, sid := range sids {
			own := sessionOwners[sid]
			res, exErr := recStmt.ExecContext(ctx, own.Provider, own.AccountRef, sid, own.Provider, own.AccountRef)
			if exErr != nil {
				return exErr
			}
			if n, _ := res.RowsAffected(); n > 0 {
				out[own.Provider] += int(n)
				changedTotal += int(n)
			}
			if promptStmt != nil {
				_, _ = promptStmt.ExecContext(ctx, own.Provider, sid, own.Provider)
			}
		}
		return nil
	})
	if err != nil {
		return map[string]int{}
	}
	if changedTotal > 0 {
		store.InvalidateStatsCache()
	}
	return out
}

// replaceCodebuddySessionUsage 在投影版本升级/文件重建时，对单会话的旧版 session_jsonl 行做干净替换，
// 避免新旧 event_key（按 entry.id vs 按 messageId 哈希）并存导致同一次调用双份行。
func (s *UsageStore) replaceCodebuddySessionUsage(ctx context.Context, sessionID string, records []UsageRecordInput) (int, error) {
	if s == nil || s.db == nil || strings.TrimSpace(sessionID) == "" {
		return 0, nil
	}
	normalized, err := s.normalizeUsageRecordBatch(ctx, records)
	if err != nil {
		return 0, err
	}
	var written int
	err = s.runImmediateTx(ctx, func(tx *sql.Tx) error {
		if _, dErr := tx.ExecContext(ctx, `
			DELETE FROM model_usage_records
			WHERE session_id = ? AND source_kind = 'session_jsonl'
				AND provider IN ('codebuddy', 'codebuddycn', 'workbuddy', 'workbuddycn')`, sessionID); dErr != nil {
			return dErr
		}
		if len(normalized) == 0 {
			return nil
		}
		stmt, pErr := tx.PrepareContext(ctx, `
			INSERT INTO model_usage_records (
				event_key, provider, account_ref, session_id, request_id, source_kind, model,
				input_tokens, output_tokens, cache_read_input_tokens, cache_creation_input_tokens,
				reasoning_output_tokens, total_tokens, cost_usd, timestamp_ms,
				project, cwd, git_branch, created_at_ms
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
		if pErr != nil {
			return pErr
		}
		defer func() { _ = stmt.Close() }()
		createdAtMS := s.now().UnixMilli()
		for _, r := range normalized {
			if _, exErr := stmt.ExecContext(ctx,
				r.EventKey, r.Provider, r.AccountRef, r.SessionID, r.RequestID, r.SourceKind, r.Model,
				r.InputTokens, r.OutputTokens, r.CacheReadInputTokens, r.CacheCreationInputTokens,
				r.ReasoningOutputTokens, r.TotalTokens, r.CostUSD, r.TimestampMS, r.Project, r.CWD, r.GitBranch, createdAtMS,
			); exErr != nil {
				return exErr
			}
			written++
		}
		return nil
	})
	if err == nil {
		s.InvalidateStatsCache()
	}
	return written, err
}
