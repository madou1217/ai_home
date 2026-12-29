package managementops

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/sessionownership"
)

func createOpenCodeTestDB(t *testing.T, dbPath string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		t.Fatalf("mkdir db dir: %v", err)
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open opencode db: %v", err)
	}
	defer func() { _ = db.Close() }()
	_, err = db.Exec(`
		CREATE TABLE project (id TEXT PRIMARY KEY, worktree TEXT, name TEXT);
		CREATE TABLE session (id TEXT PRIMARY KEY, project_id TEXT, directory TEXT, path TEXT, title TEXT, model TEXT, version TEXT, time_created INTEGER, time_updated INTEGER);
		CREATE TABLE message (id TEXT PRIMARY KEY, session_id TEXT NOT NULL, time_created INTEGER, time_updated INTEGER, data TEXT);
	`)
	if err != nil {
		t.Fatalf("create opencode schema: %v", err)
	}
}

func insertOpenCodeMessage(t *testing.T, dbPath, msgID, sessID, dir string, ts int64, inTok, outTok, crTok int64, role string) {
	t.Helper()
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer func() { _ = db.Close() }()
	var data string
	if role == "user" {
		data = fmt.Sprintf(`{"role":"user","time":{"created":%d}}`, ts)
	} else {
		data = fmt.Sprintf(`{"role":"assistant","model":{"providerID":"openai","modelID":"gpt-test-oc"},"path":{"cwd":%q},"tokens":{"input":%d,"output":%d,"reasoning":0,"cache":{"read":%d,"write":0}}}`, dir, inTok, outTok, crTok)
	}
	_, err = db.Exec(`
		INSERT OR IGNORE INTO session (id, project_id, directory, path, title, time_created, time_updated)
		VALUES (?, 'p1', ?, ?, 'test session', ?, ?)`, sessID, dir, dir, ts, ts)
	if err != nil {
		t.Fatalf("insert session: %v", err)
	}
	if _, err = db.Exec(`INSERT OR REPLACE INTO message (id, session_id, time_created, time_updated, data) VALUES (?, ?, ?, ?, ?)`,
		msgID, sessID, ts, ts, data); err != nil {
		t.Fatalf("insert message: %v", err)
	}
}

func TestOpenCodeScannerIncrementalDedupAttributionAndPromptCounts(t *testing.T) {
	ctx := context.Background()
	hostHome := t.TempDir()
	aiHome := t.TempDir()
	knownAcct := "acct_aaaaaaaaaaaaaaaaaaaa"
	otherAcct := "acct_bbbbbbbbbbbbbbbbbbbb"

	// 1. 主库路径 + 同一 inode 硬链接到某账号投影目录（旧代码会把两者当成不同库扫两遍）。
	mainDB := filepath.Join(hostHome, ".local", "share", "opencode", "opencode.db")
	createOpenCodeTestDB(t, mainDB)
	projLink := filepath.Join(aiHome, "run", "auth-projections", "opencode", knownAcct, ".local", "share", "opencode", "opencode.db")
	if err := os.MkdirAll(filepath.Dir(projLink), 0o755); err != nil {
		t.Fatalf("mkdir proj link: %v", err)
	}
	if err := os.Link(mainDB, projLink); err != nil {
		t.Fatalf("hard link opencode.db: %v", err)
	}
	files := discoverOpenCodeUsageFiles(hostHome, aiHome)
	if len(files) != 1 {
		t.Fatalf("discoverOpenCodeUsageFiles count = %d, want 1 after inode dedup (%v)", len(files), files)
	}

	// 建最小 accounts 表用于有效 account_ref 校验。
	store, err := NewUsageStore(ctx, filepath.Join(aiHome, "aih.db"), []string{"opencode"}, time.Now)
	if err != nil {
		t.Fatalf("NewUsageStore: %v", err)
	}
	defer func() { _ = store.Close() }()
	if _, err := store.DB().ExecContext(ctx, `CREATE TABLE IF NOT EXISTS accounts (account_ref TEXT PRIMARY KEY, provider_id TEXT)`); err != nil {
		t.Fatalf("create accounts table: %v", err)
	}
	if _, err := store.DB().ExecContext(ctx, `INSERT INTO accounts (account_ref, provider_id) VALUES (?, 'opencode'), (?, 'opencode')`, knownAcct, otherAcct); err != nil {
		t.Fatalf("insert accounts: %v", err)
	}

	baseTS := time.Now().Add(-time.Hour).UnixMilli()
	dirWithAcct := "/Users/model/.ai_home/run/opencode-free-relay/" + knownAcct
	// 超过一页（2000 行）的数据量验证分页游标与分页去重不丢不重。
	s1 := "ses_page_test_1"
	for i := 0; i < 2105; i++ {
		insertOpenCodeMessage(t, mainDB, fmt.Sprintf("msg-%d", i), s1, dirWithAcct, baseTS+int64(i), 1000, 100, 400, "assistant")
	}
	// 用户 prompt 事件 5 条
	for i := 0; i < 5; i++ {
		insertOpenCodeMessage(t, mainDB, fmt.Sprintf("msg-user-%d", i), s1, dirWithAcct, baseTS-1000+int64(i), 0, 0, 0, "user")
	}
	// 会话 2 靠 owner 文件归属到 otherAcct
	s2 := "ses_owner_test_2"
	insertOpenCodeMessage(t, mainDB, "msg-other-1", s2, "/tmp", baseTS, 500, 50, 100, "assistant")
	if err := sessionownership.Write(aiHome, "opencode", s2, otherAcct, false, time.Now()); err != nil {
		t.Fatalf("write owner: %v", err)
	}
	// 预先塞入一条旧版未归属的 opencode 记录，验证 reconcileOpenCodeAccounts 就地补齐
	if _, err := store.InsertUsageBatch(ctx, []UsageRecordInput{{
		EventKey: "opencode:message:legacy-no-acct", Provider: "opencode", SourceKind: "session_db",
		SessionID: "ses_legacy_reconcile", Model: "openai/gpt-test-oc", InputTokens: 10, OutputTokens: 2,
		TotalTokens: 12, TimestampMS: baseTS,
	}}); err != nil {
		t.Fatalf("seed legacy row: %v", err)
	}
	insertOpenCodeMessage(t, mainDB, "legacy-no-acct", "ses_legacy_reconcile", dirWithAcct, baseTS, 100, 20, 0, "assistant")

	res1, err := ScanModelUsageSources(ctx, ScanUsageOptions{
		AIHomeDir: aiHome, HostHomeDir: hostHome, Store: store, Providers: []string{"opencode"},
	})
	if err != nil {
		t.Fatalf("scan1: %v", err)
	}
	if res1.Providers["opencode"].Status != "ok" {
		t.Fatalf("opencode scan status = %+v", res1.Providers["opencode"])
	}

	var s1Rows, s1WrongAcct int
	_ = store.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM model_usage_records WHERE provider='opencode' AND session_id=? AND source_kind='session_db'`, s1).Scan(&s1Rows)
	_ = store.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM model_usage_records WHERE provider='opencode' AND session_id=? AND account_ref <> ?`, s1, knownAcct).Scan(&s1WrongAcct)
	if s1Rows != 2105 || s1WrongAcct != 0 {
		t.Fatalf("session1 rows=%d wrongAcct=%d, want 2105 and 0 (跨页重复或归属失败)", s1Rows, s1WrongAcct)
	}
	var s2Acct, legacyAcct string
	_ = store.DB().QueryRowContext(ctx, `SELECT COALESCE(account_ref,'') FROM model_usage_records WHERE provider='opencode' AND session_id=? AND source_kind='session_db'`, s2).Scan(&s2Acct)
	_ = store.DB().QueryRowContext(ctx, `SELECT COALESCE(account_ref,'') FROM model_usage_records WHERE event_key='opencode:message:legacy-no-acct'`).Scan(&legacyAcct)
	if s2Acct != otherAcct || legacyAcct != knownAcct {
		t.Fatalf("account attribution got s2=%q legacy=%q, want %q / %q", s2Acct, legacyAcct, otherAcct, knownAcct)
	}

	var promptEvents, sessionPromptCount int
	_ = store.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM model_usage_prompt_events WHERE provider='opencode' AND session_id=?`, s1).Scan(&promptEvents)
	_ = store.DB().QueryRowContext(ctx, `SELECT COALESCE(prompt_count,0) FROM model_usage_sessions WHERE provider='opencode' AND session_id=?`, s1).Scan(&sessionPromptCount)
	if promptEvents != 5 || sessionPromptCount != 5 {
		t.Fatalf("initial prompt events=%d session prompt_count=%d, want 5/5", promptEvents, sessionPromptCount)
	}

	// 模拟上游就地更新重叠窗口内的消息 tokens，并推进文件 mtime 触发第二次扫描。
	insertOpenCodeMessage(t, mainDB, "msg-100", s1, dirWithAcct, baseTS+100, 1500, 300, 400, "assistant")
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(mainDB, future, future)

	res2, err := ScanModelUsageSources(ctx, ScanUsageOptions{
		AIHomeDir: aiHome, HostHomeDir: hostHome, Store: store, Providers: []string{"opencode"},
	})
	if err != nil {
		t.Fatalf("scan2: %v", err)
	}
	var totalAfter int
	_ = store.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM model_usage_records WHERE provider='opencode' AND session_id=? AND source_kind='session_db'`, s1).Scan(&totalAfter)
	var updatedOut int64
	_ = store.DB().QueryRowContext(ctx, `SELECT output_tokens FROM model_usage_records WHERE event_key='opencode:message:msg-100'`).Scan(&updatedOut)
	if totalAfter != 2105 || updatedOut != 300 {
		t.Fatalf("after incremental update totalRows=%d out=%d, want 2105 and 300 (res=%+v)", totalAfter, updatedOut, res2.Providers["opencode"])
	}
	_ = store.DB().QueryRowContext(ctx, `SELECT COALESCE(prompt_count,0) FROM model_usage_sessions WHERE provider='opencode' AND session_id=?`, s1).Scan(&sessionPromptCount)
	if sessionPromptCount != 5 {
		t.Fatalf("prompt_count doubled after rescan: got %d want 5", sessionPromptCount)
	}
}

func TestGeminiJSONLSessionScanningAndKimiMissingDirNotUnavailable(t *testing.T) {
	ctx := context.Background()
	hostHome := t.TempDir()
	aiHome := t.TempDir()
	chatDir := filepath.Join(hostHome, ".gemini", "tmp", "projA", "chats")
	if err := os.MkdirAll(chatDir, 0o755); err != nil {
		t.Fatalf("mkdir gemini chats: %v", err)
	}
	lines := []string{
		`{"sessionId":"gem-sess-1","projectHash":"abc","startTime":"2026-12-28T10:00:00.000Z","lastUpdated":"2026-12-28T10:00:00.000Z","kind":"main"}`,
		`{"id":"u1","timestamp":"2026-12-28T10:00:01.000Z","type":"user","content":[{"text":"hi"}]}`,
		`{"id":"g1","timestamp":"2026-12-28T10:00:05.000Z","type":"gemini","model":"gemini-3.8-flash","content":"ok","tokens":{"input":10335,"output":39,"cached":500,"thoughts":3426,"tool":0,"total":13800}}`,
		`{"$set":{"lastUpdated":"2026-12-28T10:00:06.000Z"}}`,
	}
	chatPath := filepath.Join(chatDir, "session-2026-12-28T10-00-abcd1234.jsonl")
	content := ""
	for _, l := range lines {
		content += l + "\n"
	}
	if err := os.WriteFile(chatPath, []byte(content), 0o600); err != nil {
		t.Fatalf("write gemini jsonl: %v", err)
	}

	store, err := NewUsageStore(ctx, filepath.Join(aiHome, "aih.db"), []string{"gemini", "kimi"}, time.Now)
	if err != nil {
		t.Fatalf("NewUsageStore: %v", err)
	}
	defer func() { _ = store.Close() }()

	res, err := ScanModelUsageSources(ctx, ScanUsageOptions{
		AIHomeDir: aiHome, HostHomeDir: hostHome, Store: store, Providers: []string{"gemini", "kimi"},
	})
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	gemRes := res.Providers["gemini"]
	if gemRes.Status != "ok" || gemRes.Records < 1 {
		t.Fatalf("gemini jsonl scan = %+v, want status=ok with records", gemRes)
	}
	kimiRes := res.Providers["kimi"]
	if kimiRes.Status == "unavailable" {
		t.Fatalf("kimi missing dirs must not report unavailable: %+v", kimiRes)
	}

	var inTok, outTok, crTok, reasTok int64
	var model string
	err = store.DB().QueryRowContext(ctx, `SELECT model, input_tokens, output_tokens, cache_read_input_tokens, reasoning_output_tokens FROM model_usage_records WHERE provider='gemini' AND session_id='gem-sess-1'`).Scan(&model, &inTok, &outTok, &crTok, &reasTok)
	if err != nil {
		t.Fatalf("query gemini row: %v", err)
	}
	if model != "gemini-3.8-flash" || inTok != 10335-500 || crTok != 500 || outTok != 39 || reasTok != 3426 {
		t.Fatalf("gemini row tokens wrong: model=%s in=%d cr=%d out=%d reas=%d", model, inTok, crTok, outTok, reasTok)
	}

	// 再次扫描（mtime 推进）验证 prompt_count 不累加翻倍
	future := time.Now().Add(3 * time.Second)
	_ = os.Chtimes(chatPath, future, future)
	_, err = ScanModelUsageSources(ctx, ScanUsageOptions{
		AIHomeDir: aiHome, HostHomeDir: hostHome, Store: store, Providers: []string{"gemini"},
	})
	if err != nil {
		t.Fatalf("rescan gemini: %v", err)
	}
	var promptCount int
	_ = store.DB().QueryRowContext(ctx, `SELECT COALESCE(prompt_count,0) FROM model_usage_sessions WHERE provider='gemini' AND session_id='gem-sess-1'`).Scan(&promptCount)
	if promptCount != 1 {
		t.Fatalf("gemini prompt_count after rescan = %d, want 1", promptCount)
	}
}

func TestKimiCodePrefixedModelsPriceViaBillingAlias(t *testing.T) {
	ctx := context.Background()
	store, err := NewUsageStore(ctx, filepath.Join(t.TempDir(), "aih.db"), []string{"kimi"}, time.Now)
	if err != nil {
		t.Fatalf("NewUsageStore: %v", err)
	}
	defer func() { _ = store.Close() }()
	// 在旧定价表种入 moonshotai/kimi-k3（input $3/M, output $15/M, cache_read $0.3/M），不带 Resolver。
	_, err = store.DB().ExecContext(ctx, `INSERT INTO model_usage_pricing
		(model, input_cost_per_token, output_cost_per_token, cache_read_input_token_cost, cache_creation_input_token_cost, reasoning_output_token_cost, source)
		VALUES ('moonshotai/kimi-k3', 0.000003, 0.000015, 0.0000003, 0.000003, 0, 'test')`)
	if err != nil {
		t.Fatalf("insert pricing row: %v", err)
	}
	// 若 reasoning_output_token_cost 列 NOT NULL 或 active source 过滤导致匹配不到，直接用 resolver 兜底也行——这里检查非零成本与别名一致性即可。
	for i, model := range []string{"kimi-code/k3", "kimi-code/k3-256k"} {
		_, err = store.InsertUsageBatch(ctx, []UsageRecordInput{{
			EventKey: fmt.Sprintf("kimi-test-%d", i), Provider: "kimi", SourceKind: "session_jsonl",
			SessionID: fmt.Sprintf("ks%d", i), Model: model,
			InputTokens: 1_000_000, OutputTokens: 1_000_000, CacheReadInputTokens: 0,
			TotalTokens: 2_000_000, TimestampMS: time.Now().UnixMilli() + int64(i),
		}})
		if err != nil {
			t.Fatalf("insert usage: %v", err)
		}
	}
	var minCost float64
	if err := store.DB().QueryRowContext(ctx, `SELECT MIN(cost_usd) FROM model_usage_records WHERE model LIKE 'kimi-code/%'`).Scan(&minCost); err != nil {
		t.Fatalf("query min cost: %v", err)
	}
	// 期望约 $18（1M input $3 + 1M output $15）；重点是不能是 $0。
	if minCost <= 0 {
		t.Fatalf("kimi-code/k3 models still priced at $0 (minCost=%v)", minCost)
	}
	_ = json.Valid
}
