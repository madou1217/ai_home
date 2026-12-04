package nativeagentrun

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestHistoryPageGenerationAndCorruptReceipt(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	at := time.UnixMilli(1700000000000)
	for i := 0; i < 62; i++ {
		if err := Register(home, testRunID(i), "codex", testAccount, at); err != nil {
			t.Fatal(err)
		}
	}
	first, err := HistoryPage(ctx, home, "")
	if err != nil || len(first.Entries) != 30 || first.NextCursor == "" || first.IndexSkipped != 0 {
		t.Fatalf("first page: %+v %v", first, err)
	}
	// Corruption after indexing must not turn cached metadata into a valid claim.
	damaged := filepath.Join(base(home), testRunID(30), "launch.json")
	if err := os.WriteFile(damaged, []byte("{broken"), 0600); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	cursor := first.FirstCursor
	for {
		page, err := HistoryPage(ctx, home, cursor)
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range page.Entries {
			if entry.RunID == testRunID(30) || seen[entry.RunID] {
				t.Fatalf("invalid or duplicate run: %s", entry.RunID)
			}
			seen[entry.RunID] = true
		}
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}
	if len(seen) != 61 {
		t.Fatalf("expected 61 valid receipts, got %d", len(seen))
	}
	if err := Register(home, testRunID(62), "claude", testAccount, at.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	refreshed, err := HistoryPage(ctx, home, "")
	if err != nil || len(refreshed.Entries) != 30 || refreshed.Entries[0].RunID != testRunID(62) || refreshed.IndexSkipped != 1 {
		t.Fatalf("refresh: %+v %v", refreshed, err)
	}
	if _, err = HistoryPage(ctx, home, first.NextCursor); !errors.Is(err, ErrHistoryChanged) {
		t.Fatalf("old cursor should be rejected: %v", err)
	}
	if b, err := os.ReadFile(damaged); err != nil || string(b) != "{broken" {
		t.Fatalf("corruption evidence modified: %q %v", b, err)
	}
}

func TestHistoryIndexForeignDatabasePreserved(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	if err := Register(home, testRunID(1), "codex", testAccount, time.Now()); err != nil {
		t.Fatal(err)
	}
	path := base(home) + ".history.sqlite"
	db, err := openHistoryIndex(ctx, home, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(ctx, "CREATE TABLE unrelated(data TEXT); INSERT INTO unrelated VALUES ('preserve')"); err != nil {
		db.Close()
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := HistoryPage(ctx, home, ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("foreign database not rejected: %v", err)
	}
	after, err := os.ReadFile(path)
	if err != nil || string(before) != string(after) {
		t.Fatalf("foreign database changed: %v", err)
	}
	if _, err := Lookup(home, testRunID(1)); err != nil {
		t.Fatalf("receipt lost: %v", err)
	}
}

func TestHistoryReconcileUnchangedGenerationAndDeltaWrites(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	at := time.UnixMilli(1700000000000)
	for i := 1; i <= 31; i++ {
		if err := Register(home, testRunID(i), "codex", testAccount, at); err != nil {
			t.Fatal(err)
		}
	}
	first, err := HistoryPage(ctx, home, "")
	if err != nil || first.NextCursor == "" {
		t.Fatalf("first: %+v %v", first, err)
	}
	db, err := openHistoryIndex(ctx, home, true)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	// Detect unnecessary persistent writes, even if the resulting row is identical.
	for _, sql := range []string{
		"CREATE TRIGGER protect_existing_update BEFORE UPDATE ON native_history_entries WHEN old.run_id='" + testRunID(1) + "' BEGIN SELECT RAISE(ABORT,'unchanged row rewritten'); END",
		"CREATE TRIGGER protect_existing_delete BEFORE DELETE ON native_history_entries WHEN old.run_id='" + testRunID(1) + "' BEGIN SELECT RAISE(ABORT,'unchanged row deleted'); END",
		"UPDATE native_history_state SET built_at_ms=1",
	} {
		if _, err := db.ExecContext(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	same, err := HistoryPage(ctx, home, "")
	if err != nil || same.FirstCursor != first.FirstCursor || same.NextCursor != first.NextCursor {
		t.Fatalf("unchanged refresh: %+v %v", same, err)
	}
	if _, err := HistoryPage(ctx, home, first.NextCursor); err != nil {
		t.Fatalf("old cursor failed after identical refresh: %v", err)
	}
	// Reconcile one addition, one changed receipt, and one deletion.
	if err := Register(home, testRunID(32), "claude", testAccount, at.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(base(home), testRunID(2))); err != nil {
		t.Fatal(err)
	}
	changed, err := Lookup(home, testRunID(3))
	if err != nil {
		t.Fatal(err)
	}
	changed.Launch.StartedAtMS = at.Add(2 * time.Second).UnixMilli()
	raw, err := json.Marshal(changed.Launch)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base(home), testRunID(3), "launch.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	next, err := HistoryPage(ctx, home, "")
	if err != nil || next.FirstCursor == first.FirstCursor || len(next.Entries) != 30 || next.Entries[0].RunID != testRunID(3) || next.Entries[1].RunID != testRunID(32) {
		t.Fatalf("delta refresh: %+v %v", next, err)
	}
	if _, err := HistoryPage(ctx, home, first.NextCursor); !errors.Is(err, ErrHistoryChanged) {
		t.Fatalf("stale cursor: %v", err)
	}
	var count int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM native_history_entries").Scan(&count); err != nil || count != 31 {
		t.Fatalf("rows=%d err=%v", count, err)
	}
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM native_history_entries WHERE run_id=?", testRunID(2)).Scan(&count); err != nil || count != 0 {
		t.Fatalf("deleted rows=%d err=%v", count, err)
	}
}

func TestHistoryReconcileRecoversOwnedLogicalDamage(t *testing.T) {
	for _, tc := range []struct{ name, sql string }{
		{"invalid generation", "UPDATE native_history_state SET generation='broken'"},
		{"invalid truncation", "UPDATE native_history_state SET truncated=2"},
		{"missing state", "DROP TABLE native_history_state"},
		{"missing entries", "DROP TABLE native_history_entries"},
		{"missing ordering index", "DROP INDEX native_history_order"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			home := t.TempDir()
			if err := Register(home, testRunID(1), "codex", testAccount, time.Now()); err != nil {
				t.Fatal(err)
			}
			first, err := HistoryPage(ctx, home, "")
			if err != nil {
				t.Fatal(err)
			}
			db, err := openHistoryIndex(ctx, home, true)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := db.ExecContext(ctx, tc.sql); err != nil {
				db.Close()
				t.Fatal(err)
			}
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			repaired, err := HistoryPage(ctx, home, "")
			if err != nil || len(repaired.Entries) != 1 || repaired.Entries[0].RunID != testRunID(1) || repaired.FirstCursor == first.FirstCursor {
				t.Fatalf("repair: %+v %v", repaired, err)
			}
			if _, err := HistoryPage(ctx, home, first.FirstCursor); !errors.Is(err, ErrHistoryChanged) {
				t.Fatalf("previous cursor: %v", err)
			}
			if _, err := Lookup(home, testRunID(1)); err != nil {
				t.Fatalf("receipt lost: %v", err)
			}
		})
	}
}

func TestHistoryReconcileDoesNotOverwriteUnknownPhysicalDamage(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	if err := Register(home, testRunID(1), "codex", testAccount, time.Now()); err != nil {
		t.Fatal(err)
	}
	path := base(home) + ".history.sqlite"
	raw := []byte("not a SQLite database; preserve for diagnosis")
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := HistoryPage(ctx, home, ""); err == nil {
		t.Fatal("expected damaged database error")
	}
	actual, err := os.ReadFile(path)
	if err != nil || string(actual) != string(raw) {
		t.Fatalf("damaged file overwritten: %q %v", actual, err)
	}
	if _, err := Lookup(home, testRunID(1)); err != nil {
		t.Fatalf("receipt lost: %v", err)
	}
}
