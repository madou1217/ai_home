package sqliteaccount

import (
	"context"
	"testing"
	"time"

	accountcore "github.com/madou1217/ai_home/core/accounts"
	"github.com/madou1217/ai_home/core/providers"
	"github.com/madou1217/ai_home/core/usageledger"
)

func TestQueryAccountTokenUsageIncludesSessionDBAndHighReasoningRows(t *testing.T) {
	ctx := context.Background()
	catalog, err := providers.NewCatalog(providers.BuiltinManifest())
	if err != nil {
		t.Fatalf("NewCatalog: %v", err)
	}
	store, err := Open(ctx, OpenOptions{AIHomeDir: t.TempDir(), Catalog: catalog})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer store.Close()

	if _, err := store.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS model_usage_records (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		provider TEXT NOT NULL, model TEXT NOT NULL, session_id TEXT NOT NULL,
		timestamp_ms INTEGER NOT NULL, input_tokens INTEGER NOT NULL, output_tokens INTEGER NOT NULL,
		cache_read_input_tokens INTEGER NOT NULL, cache_creation_input_tokens INTEGER NOT NULL,
		reasoning_output_tokens INTEGER NOT NULL, account_ref TEXT NOT NULL, source_kind TEXT NOT NULL
	)`); err != nil {
		t.Fatalf("create model_usage_records: %v", err)
	}

	ref, _ := accountcore.ParseAccountRef("acct_0123456789abcdef0123")
	base := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC).UnixMilli()

	type seed struct {
		sourceKind, model     string
		acct                  string
		in, out, cr, cw, reas int64
	}
	seeds := []seed{
		// agy / opencode 用的 session_db：且 reasoning(500) > output(10)，旧代码会在这里报 NewUsage 错误把整行丢掉
		{"session_db", "gemini-4-helium", ref.String(), 100, 10, 200, 0, 500},
		{"session_db", "gpt-oc-test", ref.String(), 50, 20, 0, 0, 0},
		// cline / qoder 的本地扫描来源
		{"session_messages_json", "cline-model", ref.String(), 30, 5, 0, 0, 0},
		{"session_jsonl_estimated", "qoder-model", ref.String(), 40, 10, 0, 0, 0},
		// 以下行必须被排除：网关来源（由 usage_ledger 记账，防重复）、生命周期标记、空归属、他人账号
		{"server_go_gateway", "gateway-model", ref.String(), 9999, 1, 0, 0, 0},
		{"native_session_done", "done-model", ref.String(), 0, 0, 0, 0, 0},
		{"session_db", "unowned-model", "", 8888, 1, 0, 0, 0},
		{"session_db", "other-acct-model", "acct_99999999999999999999", 7777, 1, 0, 0, 0},
	}
	wantTotal := uint64(0)
	for i, s := range seeds {
		_, err := store.db.ExecContext(ctx, `INSERT INTO model_usage_records
			(provider, model, session_id, timestamp_ms, input_tokens, output_tokens, cache_read_input_tokens, cache_creation_input_tokens, reasoning_output_tokens, account_ref, source_kind)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			"agy", s.model, "sess", base+int64(i), s.in, s.out, s.cr, s.cw, s.reas, s.acct, s.sourceKind)
		if err != nil {
			t.Fatalf("insert seed %d: %v", i, err)
		}
		if s.acct == ref.String() && (s.sourceKind == "session_db" || s.sourceKind == "session_messages_json" || s.sourceKind == "session_jsonl_estimated") {
			// 每条记录的 canonical total = input+cached+cw + output+reasoning = 各列之和
			wantTotal += uint64(s.in + s.out + s.cr + s.cw + s.reas)
		}
	}

	q := usageledger.Query{
		AccountRef: ref,
		From:       time.UnixMilli(base - 3600*1000).UTC(),
		To:         time.UnixMilli(base + 3600*1000).UTC(),
	}
	usage, err := store.QueryAccountTokenUsage(ctx, q, 0)
	if err != nil {
		t.Fatalf("QueryAccountTokenUsage: %v", err)
	}
	if usage.Total != wantTotal {
		t.Fatalf("usage.Total = %d, want %d (session_db 漏计、reasoning>output 被丢弃、或网关行重复计入)", usage.Total, wantTotal)
	}
}
