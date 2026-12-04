package nativeagentrun

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/madou1217/ai_home/core/usageledger"
)

// Opt-in full-limit acceptance: keep ordinary test runs lightweight.
// Uses an isolated temporary registry, never real usage or session data.
func TestHistoryIndexAtScale(t *testing.T) {
	if os.Getenv("AIH_NATIVE_HISTORY_SCALE_TEST") != "1" {
		t.Skip("set AIH_NATIVE_HISTORY_SCALE_TEST=1 to run full-limit disk acceptance")
	}
	home := t.TempDir()
	at := time.UnixMilli(1700000000000)
	started := time.Now()
	for i := 1; i < historyIndexLimit; i++ {
		if err := Register(home, testRunID(i), "codex", testAccount, at); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("generated %d launch receipts in %v", historyIndexLimit-1, time.Since(started))
	query := func(name, cursor string, budget time.Duration) usageledger.RunHistory {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), budget)
		defer cancel()
		start := time.Now()
		page, err := HistoryPage(ctx, home, cursor)
		t.Logf("%s elapsed=%v budget=%v examined=%d entries=%d truncated=%v skipped=%d", name, time.Since(start), budget, page.Examined, len(page.Entries), page.IndexTruncated, page.IndexSkipped)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return page
	}
	first := query("cold full build", "", 15*time.Second)
	if len(first.Entries) != usageledger.RunHistoryLimit || first.Entries[0].RunID != testRunID(historyIndexLimit-1) || first.NextCursor == "" || first.IndexTruncated || first.IndexSkipped != 0 {
		t.Fatalf("invalid cold page: %+v", first)
	}
	second := query("indexed next page", first.NextCursor, 5*time.Second)
	if len(second.Entries) != usageledger.RunHistoryLimit || second.Entries[0].RunID != testRunID(historyIndexLimit-1-usageledger.RunHistoryLimit) {
		t.Fatalf("invalid second page: %+v", second)
	}
	warm := query("unchanged first page", "", 15*time.Second)
	if warm.FirstCursor != first.FirstCursor {
		t.Fatal("warm refresh invalidated unchanged generation")
	}
	if err := Register(home, testRunID(historyIndexLimit), "claude", testAccount, at.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	full := query("single event at capacity", "", 15*time.Second)
	if full.IndexTruncated || full.IndexSkipped != 0 || full.Entries[0].RunID != testRunID(historyIndexLimit) || full.FirstCursor == first.FirstCursor {
		t.Fatalf("invalid capacity page: %+v", full)
	}
	if _, err := HistoryPage(context.Background(), home, first.NextCursor); !errors.Is(err, ErrHistoryChanged) {
		t.Fatalf("old generation: %v", err)
	}
	if err := Register(home, testRunID(historyIndexLimit+1), "codex", testAccount, at.Add(2*time.Second)); err != nil {
		t.Fatal(err)
	}
	overflow := query("overflow bounded scan", "", 15*time.Second)
	if !overflow.IndexTruncated || overflow.IndexSkipped != 0 || len(overflow.Entries) != usageledger.RunHistoryLimit {
		t.Fatalf("invalid overflow page: %+v", overflow)
	}
	// Verify the original receipt remains addressable even outside the
	// discoverable bounded subset.
	if _, err := Lookup(home, testRunID(historyIndexLimit+1)); err != nil {
		t.Fatal(err)
	}
}
