package nativeagentrun

import (
	"context"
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
