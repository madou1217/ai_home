package managementops

import (
	"context"
	"database/sql"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/madou1217/ai_home/contracts/modelpricing"
	modelsdevpricing "github.com/madou1217/ai_home/internal/adapters/modelpricing/modelsdev"
	"github.com/madou1217/ai_home/internal/runtime/pricingresolver"
	"github.com/madou1217/ai_home/internal/runtime/sessionownership"
	_ "modernc.org/sqlite"
)

func agyPBVarint(v uint64) []byte {
	var buf [binary.MaxVarintLen64]byte
	n := binary.PutUvarint(buf[:], v)
	return buf[:n]
}

func agyPBVar(num int, v uint64) []byte {
	out := agyPBVarint(uint64(num << 3))
	return append(out, agyPBVarint(v)...)
}

func agyPBBytes(num int, payload []byte) []byte {
	out := agyPBVarint(uint64(num<<3 | 2))
	out = append(out, agyPBVarint(uint64(len(payload)))...)
	return append(out, payload...)
}

func agyPBStr(num int, s string) []byte { return agyPBBytes(num, []byte(s)) }

func agyPBJoin(parts ...[]byte) []byte {
	var out []byte
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

func agyTestTimestamp(sec int64) []byte {
	return agyPBVar(1, uint64(sec))
}

func agyTestGenRow(model string, input, outTotal, cacheRead, thinking uint64, steps ...uint64) []byte {
	usage := agyPBJoin(
		agyPBVar(2, input),
		agyPBVar(3, outTotal),
		agyPBVar(5, cacheRead),
		agyPBStr(7, "req-agy-test"),
		agyPBVar(9, thinking),
	)
	chat := agyPBJoin(
		agyPBVar(3, 1559),
		agyPBBytes(4, usage),
		agyPBStr(19, model),
	)
	var packed []byte
	for _, s := range steps {
		packed = append(packed, agyPBVarint(s)...)
	}
	return agyPBJoin(agyPBBytes(1, chat), agyPBBytes(2, packed))
}

type agyFixtureSpec struct {
	sessionID string
	gens      []struct {
		idx   int64
		model string
		in    uint64
		out   uint64
		cr    uint64
		th    uint64
	}
}

func writeAgyConversationDB(t *testing.T, dir string, spec agyFixtureSpec) string {
	t.Helper()
	dbPath := filepath.Join(dir, spec.sessionID+".db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("sql.Open agy db: %v", err)
	}
	defer func() { _ = db.Close() }()
	if _, err = db.Exec(`
		CREATE TABLE IF NOT EXISTS gen_metadata (idx INTEGER PRIMARY KEY, data BLOB, size INTEGER NOT NULL DEFAULT 0);
		CREATE TABLE IF NOT EXISTS steps (idx INTEGER PRIMARY KEY, step_type INTEGER NOT NULL DEFAULT 0, metadata BLOB, step_payload BLOB);
		CREATE TABLE IF NOT EXISTS trajectory_metadata_blob (id TEXT PRIMARY KEY, data BLOB);
	`); err != nil {
		t.Fatalf("create agy tables: %v", err)
	}
	for i, g := range spec.gens {
		stepIdx := int64(i)*2 + 1
		meta := agyPBBytes(1, agyTestTimestamp(1798500000+int64(i)*10)) // created_at
		meta = agyPBBytes(8, agyTestTimestamp(1798500005+int64(i)*10))  // completed_at
		if _, err = db.Exec(`INSERT OR REPLACE INTO steps (idx, step_type, metadata) VALUES (?, 15, ?)`, stepIdx, meta); err != nil {
			t.Fatalf("insert step: %v", err)
		}
		blob := agyTestGenRow(g.model, g.in, g.out, g.cr, g.th, uint64(stepIdx))
		if _, err = db.Exec(`INSERT OR REPLACE INTO gen_metadata (idx, data) VALUES (?, ?)`, g.idx, blob); err != nil {
			t.Fatalf("insert gen: %v", err)
		}
	}
	// 一条用户输入 step_type=14
	userMeta := agyPBBytes(1, agyTestTimestamp(1798500001))
	if _, err = db.Exec(`INSERT OR REPLACE INTO steps (idx, step_type, metadata) VALUES (?, 14, ?)`, int64(len(spec.gens))*10+1, userMeta); err != nil {
		t.Fatalf("insert user step: %v", err)
	}
	if _, err = db.Exec(`INSERT OR REPLACE INTO trajectory_metadata_blob (id, data) VALUES ('main', ?)`,
		agyPBStr(7, "file:///work/ai_home")); err != nil {
		t.Fatalf("insert cwd: %v", err)
	}
	return dbPath
}

func TestScanModelUsageSourcesRecordsAgyNativeConversations(t *testing.T) {
	ctx := context.Background()
	hostHome := t.TempDir()
	aiHome := t.TempDir()
	convDir := filepath.Join(hostHome, ".gemini", "antigravity-cli", "conversations")
	if err := os.MkdirAll(convDir, 0o755); err != nil {
		t.Fatalf("mkdir convDir: %v", err)
	}
	sessionID := "11111111-2222-3333-4444-555555555555"
	accountRef := "acct_0123456789abcdef0123"
	dbPath := writeAgyConversationDB(t, convDir, agyFixtureSpec{
		sessionID: sessionID,
		gens: []struct {
			idx   int64
			model string
			in    uint64
			out   uint64
			cr    uint64
			th    uint64
		}{
			{idx: 0, model: "gemini-4-hydrogen-tiered-high", in: 1_000_000, out: 1_000_000, cr: 2_000_000, th: 400_000},
			{idx: 1, model: "gemini-4-neon", in: 1_000_000, out: 500_000, cr: 0, th: 200_000},
			{idx: 2, model: "gemini-4-helium", in: 1_000_000, out: 1_000_000, cr: 1_000_000, th: 0},
		},
	})

	usageStore, err := NewUsageStore(ctx, filepath.Join(t.TempDir(), "aih.db"), []string{"agy"}, time.Now)
	if err != nil {
		t.Fatalf("NewUsageStore: %v", err)
	}
	defer func() { _ = usageStore.Close() }()

	// 注入真实 models.dev 目录的 Resolver（不依赖外部网络与旧定价表）。
	adapter, err := modelsdevpricing.New()
	if err != nil {
		t.Fatalf("modelsdevpricing.New: %v", err)
	}
	usageStore.SetPricingResolver(pricingresolver.New([]modelpricing.QuoteSource{adapter.QuoteSource()}, nil))

	// 归属文件先于首次扫描存在。
	if err := sessionownership.Write(aiHome, "agy", sessionID, accountRef, false, time.Now()); err != nil {
		t.Fatalf("sessionownership.Write: %v", err)
	}

	res, err := ScanModelUsageSources(ctx, ScanUsageOptions{
		AIHomeDir:   aiHome,
		HostHomeDir: hostHome,
		Store:       usageStore,
		Providers:   []string{"agy"},
	})
	if err != nil {
		t.Fatalf("ScanModelUsageSources() error = %v", err)
	}
	agyRes := res.Providers["agy"]
	if agyRes.Status != "ok" || agyRes.Records != 3 {
		t.Fatalf("agy scan result = %+v, want status=ok records=3 (旧代码返回 unavailable/0)", agyRes)
	}

	type row struct {
		in, out, cr, reas, tot int64
		cost                   float64
		model                  string
	}
	queryRows := func() map[string]row {
		rows, qErr := usageStore.DB().QueryContext(ctx, `
			SELECT event_key, model, input_tokens, output_tokens, cache_read_input_tokens, reasoning_output_tokens, total_tokens, cost_usd, account_ref
			FROM model_usage_records WHERE provider = 'agy' AND source_kind = 'session_db'`)
		if qErr != nil {
			t.Fatalf("query model_usage_records: %v", qErr)
		}
		defer func() { _ = rows.Close() }()
		out := make(map[string]row)
		for rows.Next() {
			var r row
			var key, ref string
			if sErr := rows.Scan(&key, &r.model, &r.in, &r.out, &r.cr, &r.reas, &r.tot, &r.cost, &ref); sErr != nil {
				t.Fatalf("scan row: %v", sErr)
			}
			if ref != accountRef {
				t.Fatalf("account_ref = %q, want %q", ref, accountRef)
			}
			out[key] = r
		}
		return out
	}

	rows := queryRows()
	if len(rows) != 3 {
		t.Fatalf("persisted agy rows = %d, want 3", len(rows))
	}
	r0 := rows["agy:gen:"+sessionID+":0"]
	// hydrogen: input $1.5/M, output $7.5/M (非推理 output = 1M-0.4M=0.6M), cache read $0.075/M, reasoning $7.5/M
	wantCost0 := 1.5 + 0.6*7.5 + 2*0.075 + 0.4*7.5
	if r0.in != 1_000_000 || r0.out != 600_000 || r0.reas != 400_000 || r0.cr != 2_000_000 || r0.tot != 4_000_000 {
		t.Fatalf("row0 tokens = %+v, want disjoint in=1M out=0.6M reas=0.4M cr=2M total=4M", r0)
	}
	if r0.cost < wantCost0-1e-6 || r0.cost > wantCost0+1e-6 {
		t.Fatalf("row0 cost = %v, want %v (model gemini-4-hydrogen 计费回退失败?)", r0.cost, wantCost0)
	}
	r1 := rows["agy:gen:"+sessionID+":1"]
	wantCost1 := 3.0 + (500_000.0-200_000.0)/1e6*15.0 + 200_000.0/1e6*15.0
	if r1.cost < wantCost1-1e-6 || r1.cost > wantCost1+1e-6 {
		t.Fatalf("row1 cost = %v, want %v (gemini-4-neon)", r1.cost, wantCost1)
	}
	r2 := rows["agy:gen:"+sessionID+":2"]
	wantCost2 := 1.5 + 7.5 + 0.075
	if r2.cost < wantCost2-1e-6 || r2.cost > wantCost2+1e-6 {
		t.Fatalf("row2 cost = %v, want %v (gemini-4-helium -> gemini-helium)", r2.cost, wantCost2)
	}

	// prompt 事件与 session 计数只记一次
	var promptEvents, sessionPromptCount int
	if err := usageStore.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM model_usage_prompt_events WHERE provider = 'agy' AND session_id = ?`, sessionID).Scan(&promptEvents); err != nil {
		t.Fatalf("count prompts: %v", err)
	}
	if err := usageStore.DB().QueryRowContext(ctx, `SELECT prompt_count FROM model_usage_sessions WHERE provider = 'agy' AND session_id = ?`, sessionID).Scan(&sessionPromptCount); err != nil {
		t.Fatalf("read session prompt_count: %v", err)
	}
	if promptEvents != 1 || sessionPromptCount != 1 {
		t.Fatalf("prompt events/count = %d/%d, want 1/1", promptEvents, sessionPromptCount)
	}

	// 增量重扫（文件无变化）不得新增或重复计数；随后就地更新最后一行 token 再扫应 upsert 原行。
	if _, err := ScanModelUsageSources(ctx, ScanUsageOptions{AIHomeDir: aiHome, HostHomeDir: hostHome, Store: usageStore, Providers: []string{"agy"}}); err != nil {
		t.Fatalf("second scan: %v", err)
	}
	if len(queryRows()) != 3 {
		t.Fatalf("idempotent scan duplicated rows: got %d", len(queryRows()))
	}

	// 模拟 agy 就地更新最后一行 usage（重开写连接改最后一行，确保 size+mtime 指纹变化）
	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open agy db rw: %v", err)
	}
	updatedBlob := agyTestGenRow("gemini-4-neon", 2_000_000, 800_000, 0, 300_000, 3)
	if _, err = rawDB.Exec(`INSERT OR REPLACE INTO gen_metadata (idx, data) VALUES (?, ?)`, 1, updatedBlob); err != nil {
		_ = rawDB.Close()
		t.Fatalf("update gen row: %v", err)
	}
	_ = rawDB.Close()
	// WAL checkpoint 后强制推进 mtime，避免与上次扫描同一毫秒指纹相等。
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(dbPath, future, future)

	if _, err = ScanModelUsageSources(ctx, ScanUsageOptions{AIHomeDir: aiHome, HostHomeDir: hostHome, Store: usageStore, Providers: []string{"agy"}}); err != nil {
		t.Fatalf("third scan: %v", err)
	}
	rows = queryRows()
	if len(rows) != 3 || rows["agy:gen:"+sessionID+":1"].in != 2_000_000 {
		t.Fatalf("in-place update not upserted: rows=%d in=%d", len(rows), rows["agy:gen:"+sessionID+":1"].in)
	}

	// 模拟 agy 回退删除尾部代次（删掉 idx=2）→ 扫描后陈旧行被清理。
	rawDB, _ = sql.Open("sqlite", dbPath)
	_, _ = rawDB.Exec(`DELETE FROM gen_metadata WHERE idx >= 2`)
	_ = rawDB.Close()
	future2 := time.Now().Add(5 * time.Second)
	_ = os.Chtimes(dbPath, future2, future2)
	if _, err = ScanModelUsageSources(ctx, ScanUsageOptions{AIHomeDir: aiHome, HostHomeDir: hostHome, Store: usageStore, Providers: []string{"agy"}}); err != nil {
		t.Fatalf("fourth scan: %v", err)
	}
	if len(queryRows()) != 2 {
		t.Fatalf("stale reverted row not removed, remaining=%d want 2", len(queryRows()))
	}
}
