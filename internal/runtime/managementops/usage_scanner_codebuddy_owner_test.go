package managementops

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/sessionownership"
)

func writeCodebuddyJSONLFixture(t *testing.T, hostHome, sid string, messageID string) string {
	t.Helper()
	dir := filepath.Join(hostHome, ".codebuddy", "projects", "proj")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	p := filepath.Join(dir, sid+".jsonl")
	entry := map[string]any{
		"type":      "message",
		"role":      "assistant",
		"id":        messageID,
		"sessionId": sid,
		"timestamp": time.Now().Add(-time.Minute).UnixMilli(),
		"cwd":       "/repo/ai_home",
		"providerData": map[string]any{
			"model": "deepseek-v4.1-flash",
			"rawUsage": map[string]any{
				"prompt_tokens":           1000,
				"completion_tokens":       100,
				"prompt_cache_hit_tokens": 800,
			},
		},
	}
	raw, _ := json.Marshal(entry)
	f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatalf("open jsonl: %v", err)
	}
	_, _ = f.Write(append(raw, '\n'))
	_ = f.Close()
	return p
}

func TestCodebuddyScannerAttributesSharedRootSessionsAndReconcilesWithoutRebuild(t *testing.T) {
	ctx := context.Background()
	hostHome := t.TempDir()
	aiHome := t.TempDir()
	// 模拟真实布局：~/.codebuddy-cn/projects 是指向 ~/.codebuddy/projects 的软链（共享物理根）。
	if err := os.Symlink(filepath.Join(hostHome, ".codebuddy", "projects"), filepath.Join(hostHome, ".codebuddy-cn", "projects")); err != nil {
		if err := os.MkdirAll(filepath.Join(hostHome, ".codebuddy-cn"), 0o755); err != nil {
			t.Fatal(err)
		}
		_ = os.Remove(filepath.Join(hostHome, ".codebuddy-cn", "projects"))
		if err := os.Symlink(filepath.Join(hostHome, ".codebuddy", "projects"), filepath.Join(hostHome, ".codebuddy-cn", "projects")); err != nil {
			t.Fatalf("symlink projects: %v", err)
		}
	}

	store, err := NewUsageStore(ctx, filepath.Join(t.TempDir(), "aih.db"), []string{"codebuddy", "codebuddycn"}, time.Now)
	if err != nil {
		t.Fatalf("NewUsageStore: %v", err)
	}
	defer func() { _ = store.Close() }()

	// 建一个最小 accounts 表供真实站点映射（loadCodebuddyAccountProviders）。
	if _, err := store.DB().ExecContext(ctx, `CREATE TABLE IF NOT EXISTS accounts (account_ref TEXT PRIMARY KEY, provider_id TEXT NOT NULL)`); err != nil {
		t.Fatalf("create accounts table: %v", err)
	}
	refCN := "acct_11111111111111111111"
	refIntl := "acct_22222222222222222222"
	if _, err := store.DB().ExecContext(ctx, `INSERT INTO accounts (account_ref, provider_id) VALUES (?, 'codebuddycn'), (?, 'codebuddy')`, refCN, refIntl); err != nil {
		t.Fatalf("insert accounts: %v", err)
	}

	// 会话 1：位于共享物理根（file.Provider 会是 codebuddy），持久化文件以 snake_case 记录属于 codebuddycn 账号。
	sid1 := "01a20000-0000-7000-8000-000000000001"
	writeCodebuddyJSONLFixture(t, hostHome, sid1, "msg-cb-1")
	writeCodebuddyJSONLFixture(t, hostHome, sid1, "msg-cb-1b")
	writeFileMkdir(t, filepath.Join(aiHome, "run", "persistent-sessions", "p1.json"),
		`{"provider":"codebuddycn","account_ref":"`+refCN+`","native_id":"`+sid1+`"}`)

	res, err := ScanModelUsageSources(ctx, ScanUsageOptions{
		AIHomeDir: aiHome, HostHomeDir: hostHome, Store: store, Providers: []string{"codebuddy"},
	})
	if err != nil {
		t.Fatalf("first scan: %v", err)
	}
	if res.Providers["codebuddy"].Status != "ok" {
		t.Fatalf("codebuddy scan status = %+v, want ok", res.Providers["codebuddy"])
	}
	assertSessionOwnerInDB(t, ctx, store, sid1, "codebuddycn", refCN, 2)

	// 会话 2：首次扫描时尚无归属（account_ref 为空、provider 为物理根 codebuddy）。
	sid2 := "01a20000-0000-7000-8000-000000000002"
	writeCodebuddyJSONLFixture(t, hostHome, sid2, "msg-cb-2")
	if _, err := ScanModelUsageSources(ctx, ScanUsageOptions{
		AIHomeDir: aiHome, HostHomeDir: hostHome, Store: store, Providers: []string{"codebuddy"},
	}); err != nil {
		t.Fatalf("second scan: %v", err)
	}
	assertSessionOwnerInDB(t, ctx, store, sid2, "codebuddy", "", 1)

	// 后补 hook 归属文件（且 hook 传错了 provider="codebuddy"），扫描后旧行应被 SQL 就地纠偏而不重置 offset。
	if err := sessionownership.Write(aiHome, "codebuddy", sid2, refCN, false, time.Now()); err != nil {
		t.Fatalf("write owner: %v", err)
	}
	if _, err := ScanModelUsageSources(ctx, ScanUsageOptions{
		AIHomeDir: aiHome, HostHomeDir: hostHome, Store: store, Providers: []string{"codebuddy"},
	}); err != nil {
		t.Fatalf("third scan: %v", err)
	}
	assertSessionOwnerInDB(t, ctx, store, sid2, "codebuddycn", refCN, 1)

	// 会话 3：只在账号投影 sessions/<pid>.json 中（运行中 CLI 写入），扫描应读取并持久化到 owner 文件。
	sid3 := "01a20000-0000-7000-8000-000000000003"
	writeCodebuddyJSONLFixture(t, hostHome, sid3, "msg-cb-3")
	writeFileMkdir(t,
		filepath.Join(aiHome, "run", "auth-projections", "codebuddycn", refCN, ".codebuddy-cn", "sessions", "7777.json"),
		`{"pid":7777,"sessionId":"`+sid3+`"}`)
	if _, err := ScanModelUsageSources(ctx, ScanUsageOptions{
		AIHomeDir: aiHome, HostHomeDir: hostHome, Store: store, Providers: []string{"codebuddy"},
	}); err != nil {
		t.Fatalf("fourth scan: %v", err)
	}
	assertSessionOwnerInDB(t, ctx, store, sid3, "codebuddycn", refCN, 1)
	persisted := sessionownership.LoadAll(aiHome)
	if persisted["codebuddycn"][sid3] != refCN {
		t.Fatalf("live projection session was not persisted to provider-session-owners: %+v", persisted)
	}

	// 幂等检查：再扫一次，总行数不变。
	var totalRows int
	_ = store.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM model_usage_records WHERE source_kind='session_jsonl'`).Scan(&totalRows)
	if _, err := ScanModelUsageSources(ctx, ScanUsageOptions{
		AIHomeDir: aiHome, HostHomeDir: hostHome, Store: store, Providers: []string{"codebuddy", "codebuddycn"},
	}); err != nil {
		t.Fatalf("fifth scan: %v", err)
	}
	var totalAfter int
	_ = store.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM model_usage_records WHERE source_kind='session_jsonl'`).Scan(&totalAfter)
	if totalRows != 4 || totalAfter != 4 {
		t.Fatalf("row count changed unexpectedly: before=%d after=%d want 4", totalRows, totalAfter)
	}

	_ = refIntl
}

func assertSessionOwnerInDB(t *testing.T, ctx context.Context, store *UsageStore, sessionID, wantProvider, wantRef string, wantCount int) {
	t.Helper()
	rows, err := store.DB().QueryContext(ctx, `
		SELECT provider, account_ref, input_tokens, output_tokens, cache_read_input_tokens, total_tokens
		FROM model_usage_records WHERE session_id = ? AND source_kind = 'session_jsonl'`, sessionID)
	if err != nil {
		t.Fatalf("query rows: %v", err)
	}
	defer func() { _ = rows.Close() }()
	n := 0
	for rows.Next() {
		var prov, ref string
		var inTok, outTok, crTok, tot int64
		if sErr := rows.Scan(&prov, &ref, &inTok, &outTok, &crTok, &tot); sErr != nil {
			t.Fatalf("scan: %v", sErr)
		}
		if prov != wantProvider || ref != wantRef {
			t.Fatalf("row for %s = (provider=%q, account_ref=%q), want (%q, %q)", sessionID, prov, ref, wantProvider, wantRef)
		}
		if inTok != 200 || outTok != 100 || crTok != 800 || tot != 1100 {
			t.Fatalf("tokens = in=%d out=%d cr=%d tot=%d, want 200/100/800/1100", inTok, outTok, crTok, tot)
		}
		n++
	}
	if n != wantCount {
		t.Fatalf("session %s row count = %d, want %d", sessionID, n, wantCount)
	}
}
