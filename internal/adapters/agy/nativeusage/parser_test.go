package nativeusage

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/binary"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

func pbVarint(v uint64) []byte {
	var buf [binary.MaxVarintLen64]byte
	n := binary.PutUvarint(buf[:], v)
	return buf[:n]
}

func pbVarField(num int, v uint64) []byte {
	return append(pbVarint(uint64(num<<3)), pbVarint(v)...)
}

func pbBytesField(num int, payload []byte) []byte {
	out := pbVarint(uint64(num<<3 | 2))
	out = append(out, pbVarint(uint64(len(payload)))...)
	return append(out, payload...)
}

func pbStrField(num int, s string) []byte {
	return pbBytesField(num, []byte(s))
}

func pbConcat(parts ...[]byte) []byte {
	return bytes.Join(parts, nil)
}

func pbTimestamp(sec uint64, nsec uint64) []byte {
	return pbConcat(pbVarField(1, sec), pbVarField(2, nsec))
}

func buildTestGenMetadata(t *testing.T, model string, input, outputTotal, cacheRead, thinking uint64, stepIndices []uint64) []byte {
	t.Helper()
	usage := pbConcat(
		pbVarField(2, input),
		pbVarField(3, outputTotal),
		pbVarField(5, cacheRead),
		pbStrField(7, "msg-test-1"),
		pbVarField(9, thinking),
	)
	var packed []byte
	for _, si := range stepIndices {
		packed = append(packed, pbVarint(si)...)
	}
	chat := pbConcat(
		pbVarField(3, 1559),
		pbBytesField(4, usage),
		pbStrField(19, model),
	)
	return pbConcat(pbBytesField(1, chat), pbBytesField(2, packed))
}

func TestParseGeneratorMetadataExtractsDisjointUsage(t *testing.T) {
	data := buildTestGenMetadata(t, "gemini-4-helium", 2694, 4302, 311415, 987, []uint64{230, 231})
	gen, err := ParseGeneratorMetadata(67, data)
	if err != nil {
		t.Fatalf("ParseGeneratorMetadata() error = %v", err)
	}
	if gen.GenIndex != 67 || gen.Model != "gemini-4-helium" || gen.RequestID != "msg-test-1" {
		t.Fatalf("identity mismatch: %+v", gen)
	}
	if gen.InputTokens != 2694 || gen.CacheReadTokens != 311415 || gen.CacheWriteTokens != 0 {
		t.Fatalf("input/cache mismatch: %+v", gen)
	}
	// output_tokens=4302 含 thinking=987，非推理输出必须是 3315，不能重复计 987。
	if gen.OutputTokens != 3315 || gen.ReasoningTokens != 987 {
		t.Fatalf("disjoint output mismatch: got out=%d reasoning=%d, want 3315/987", gen.OutputTokens, gen.ReasoningTokens)
	}
	if len(gen.StepIndices) != 2 || gen.StepIndices[0] != 230 || gen.StepIndices[1] != 231 {
		t.Fatalf("step indices = %v, want [230 231]", gen.StepIndices)
	}
}

func TestParseWorkspaceCWDDecodesFileURI(t *testing.T) {
	blob := pbStrField(7, "file:///Users/model/my%20project")
	if got := ParseWorkspaceCWD(blob); got != "/Users/model/my project" {
		t.Fatalf("ParseWorkspaceCWD() = %q, want %q", got, "/Users/model/my project")
	}
}

func TestReadConversationSQLite(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := dir + "/conv.db"
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("sql.Open() error = %v", err)
	}
	defer func() { _ = raw.Close() }()

	_, err = raw.Exec(`
		CREATE TABLE gen_metadata (idx INTEGER PRIMARY KEY, data BLOB, size INTEGER NOT NULL DEFAULT 0);
		CREATE TABLE steps (idx INTEGER PRIMARY KEY, step_type INTEGER NOT NULL DEFAULT 0, metadata BLOB, step_payload BLOB);
		CREATE TABLE trajectory_metadata_blob (id TEXT PRIMARY KEY, data BLOB);
	`)
	if err != nil {
		t.Fatalf("create tables error = %v", err)
	}
	// user input step idx=0 at t=1000s, planner steps 1 & 2 with completions.
	_, err = raw.Exec(`INSERT INTO steps (idx, step_type, metadata) VALUES (?, ?, ?)`,
		0, 14, pbBytesField(1, pbTimestamp(1000, 0)))
	if err != nil {
		t.Fatalf("insert user step error = %v", err)
	}
	step1Meta := pbConcat(pbBytesField(1, pbTimestamp(1001, 0)), pbBytesField(8, pbTimestamp(1002, 500_000_000)))
	step2Meta := pbConcat(pbBytesField(1, pbTimestamp(1003, 0)), pbBytesField(8, pbTimestamp(1004, 0)))
	if _, err = raw.Exec(`INSERT INTO steps (idx, step_type, metadata) VALUES (?, ?, ?), (?, ?, ?)`,
		1, 15, step1Meta, 2, 15, step2Meta); err != nil {
		t.Fatalf("insert planner steps error = %v", err)
	}
	g1 := buildTestGenMetadata(t, "gemini-4-neon", 500, 300, 1000, 100, []uint64{1})
	g2 := buildTestGenMetadata(t, "gemini-4-hydrogen-tiered-high", 600, 400, 2000, 150, []uint64{2})
	if _, err = raw.Exec(`INSERT INTO gen_metadata (idx, data) VALUES (?, ?), (?, ?)`, 0, g1, 1, g2); err != nil {
		t.Fatalf("insert gen_metadata error = %v", err)
	}
	if _, err = raw.Exec(`INSERT INTO trajectory_metadata_blob (id, data) VALUES ('main', ?)`,
		pbStrField(7, "file:///work/ai_home")); err != nil {
		t.Fatalf("insert trajectory_metadata_blob error = %v", err)
	}

	summary, err := ReadSummary(ctx, raw)
	if err != nil {
		t.Fatalf("ReadSummary() error = %v", err)
	}
	if summary.GenCount != 2 || summary.MaxGenIndex != 1 || summary.MaxPromptStep != 0 {
		t.Fatalf("summary = %+v, want GenCount=2 MaxGenIndex=1 MaxPromptStep=0", summary)
	}
	gens, err := ReadGenerations(ctx, raw, 0, time.Now().UnixMilli())
	if err != nil || len(gens) != 2 {
		t.Fatalf("ReadGenerations() = (%d, %v), want 2 gens", len(gens), err)
	}
	if gens[0].TimestampMS != 1002500 || gens[1].TimestampMS != 1004000 {
		t.Fatalf("gen timestamps = (%d, %d), want completion times", gens[0].TimestampMS, gens[1].TimestampMS)
	}
	prompts, err := ReadPrompts(ctx, raw, 0)
	if err != nil || len(prompts) != 1 || prompts[0].TimestampMS != 1000000 {
		t.Fatalf("ReadPrompts() = (%+v, %v)", prompts, err)
	}
	if cwd := ReadCWD(ctx, raw); cwd != "/work/ai_home" {
		t.Fatalf("ReadCWD() = %q, want /work/ai_home", cwd)
	}
}
