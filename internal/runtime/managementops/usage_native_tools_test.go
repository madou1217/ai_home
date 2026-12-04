package managementops

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/madou1217/ai_home/core/usageledger"
)

// Reproduce the identity sequence emitted by Claude Code 2.1.336 for
// an actual Read of a missing file: PreToolUse then PostToolUseFailure.
func TestNativeToolFailureEvidence(t *testing.T) {
	ctx := context.Background()
	store, err := NewUsageStore(ctx, filepath.Join(t.TempDir(), "aih.db"), []string{"codex", "claude"}, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	e := usageledger.NativeToolEvent{
		RunID: "ar_0123456789abcdef0123456789abcdef", Provider: "claude",
		AccountRef: "acct_0123456789abcdef0123",
		SessionID:  "12345678-1234-4234-8234-123456789abc",
		TaskID:     "22345678-1234-4234-8234-123456789abc",
		CallID:     "toolu_fixture_1", Name: "Read", Event: "PostToolUseFailure",
	}
	if recorded, err := store.RecordNativeToolEvent(ctx, e); err != nil || recorded {
		t.Fatalf("unclaimed tool: %v %v", recorded, err)
	}
	if err = store.RecordNativeTurnClaim(ctx, e.RunID, e.Provider, e.SessionID, e.TaskID, e.AccountRef); err != nil {
		t.Fatal(err)
	}
	record := func(event string) {
		t.Helper()
		e.Event = event
		ok, err := store.RecordNativeToolEvent(ctx, e)
		if err != nil || !ok {
			t.Fatalf("record %s: %v %v", event, ok, err)
		}
	}
	check := func(want usageledger.NativeToolUsage) {
		t.Helper()
		got, err := store.QueryNativeRunClaudeUsage(ctx, e.RunID, e.AccountRef)
		if err != nil || got.Tools == nil || *got.Tools != want || len(got.Models) != 0 || got.ClaimedTurns != 1 {
			t.Fatalf("usage=%+v tools=%+v err=%v", got, got.Tools, err)
		}
	}
	record("PreToolUse")
	check(usageledger.NativeToolUsage{Observed: 1, PreOnly: 1})
	record("PostToolUseFailure")
	record("PostToolUseFailure")
	record("PreToolUse")
	check(usageledger.NativeToolUsage{Observed: 1, Failed: 1})
	record("PostToolUse")
	check(usageledger.NativeToolUsage{Observed: 1, Conflicted: 1})
	var n int
	if err = store.DB().QueryRowContext(ctx, "SELECT count(*) FROM model_usage_records").Scan(&n); err != nil || n != 0 {
		t.Fatalf("tool evidence created token usage: %d %v", n, err)
	}
}
