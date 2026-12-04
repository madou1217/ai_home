package nativeagentrun

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestHistoryLaunchEventsFastPathAndPeriodicRevalidation(t *testing.T) {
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
		t.Fatalf("initial page: %+v %v", first, err)
	}
	db, err := openHistoryIndex(ctx, home, true)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var before int64
	if err = db.QueryRowContext(ctx, "SELECT built_at_ms FROM native_history_state").Scan(&before); err != nil {
		t.Fatal(err)
	}
	if err = Register(home, testRunID(32), "claude", testAccount, at.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	var events int
	if err = db.QueryRowContext(ctx, "SELECT count(*) FROM native_history_launch_events").Scan(&events); err != nil || events != 1 {
		t.Fatalf("events=%d err=%v", events, err)
	}
	refreshed, err := HistoryPage(ctx, home, "")
	if err != nil || len(refreshed.Entries) != 30 || refreshed.Entries[0].RunID != testRunID(32) || refreshed.FirstCursor == first.FirstCursor {
		t.Fatalf("refresh: %+v %v", refreshed, err)
	}
	var after int64
	if err = db.QueryRowContext(ctx, "SELECT built_at_ms FROM native_history_state").Scan(&after); err != nil || after != before {
		t.Fatalf("fast path must retain full scan timestamp: before=%d after=%d err=%v", before, after, err)
	}
	if err = db.QueryRowContext(ctx, "SELECT count(*) FROM native_history_launch_events").Scan(&events); err != nil || events != 0 {
		t.Fatalf("events not consumed: %d %v", events, err)
	}
	if _, err = HistoryPage(ctx, home, first.NextCursor); !errors.Is(err, ErrHistoryChanged) {
		t.Fatalf("previous cursor: %v", err)
	}
	if _, err = db.ExecContext(ctx, "UPDATE native_history_state SET built_at_ms=1"); err != nil {
		t.Fatal(err)
	}
	if err = Register(home, testRunID(33), "codex", testAccount, at.Add(2*time.Second)); err != nil {
		t.Fatal(err)
	}
	periodic, err := HistoryPage(ctx, home, "")
	if err != nil || periodic.Entries[0].RunID != testRunID(33) {
		t.Fatalf("periodic: %+v %v", periodic, err)
	}
	if err = db.QueryRowContext(ctx, "SELECT built_at_ms FROM native_history_state").Scan(&after); err != nil || after <= 1 {
		t.Fatalf("periodic full validation not performed: %d %v", after, err)
	}
}

func TestHistoryLaunchEventsMissingHintFallsBack(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	at := time.UnixMilli(1700000000000)
	if err := Register(home, testRunID(1), "codex", testAccount, at); err != nil {
		t.Fatal(err)
	}
	if _, err := HistoryPage(ctx, home, ""); err != nil {
		t.Fatal(err)
	}
	db, err := openHistoryIndex(ctx, home, true)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = Register(home, testRunID(2), "codex", testAccount, at.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if err = Register(home, testRunID(3), "codex", testAccount, at.Add(2*time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(ctx, "DELETE FROM native_history_launch_events WHERE run_id=?", testRunID(2)); err != nil {
		t.Fatal(err)
	}
	page, err := HistoryPage(ctx, home, "")
	if err != nil || len(page.Entries) != 3 || page.Entries[0].RunID != testRunID(3) || page.Entries[1].RunID != testRunID(2) {
		t.Fatalf("lost hint not reconciled: %+v %v", page, err)
	}
}

func TestHistoryLaunchEventsDoNotRequireIndex(t *testing.T) {
	home := t.TempDir()
	at := time.Now()
	if err := Register(home, testRunID(1), "codex", testAccount, at); err != nil {
		t.Fatal(err)
	}
	path := base(home) + ".history.sqlite"
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("launcher created cache: %v", err)
	}
	original := []byte("foreign or corrupted file")
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	if err := Register(home, testRunID(2), "claude", testAccount, at); err != nil {
		t.Fatalf("cache failure blocked launch: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != string(original) {
		t.Fatalf("cache modified: %q %v", got, err)
	}
	if _, err = Lookup(home, testRunID(2)); err != nil {
		t.Fatal(err)
	}
	// An unavailable cache must not prevent registration or create a replacement.
	if err = os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(filepath.Join(base(home), testRunID(1), "launch.json"), path); err != nil {
		t.Fatal(err)
	}
	if err = Register(home, testRunID(3), "codex", testAccount, at); err != nil {
		t.Fatal(err)
	}
	if _, err = Lookup(home, testRunID(3)); err != nil {
		t.Fatal(err)
	}
}

func TestHistoryLaunchEventsWithUnchangedDirectoryStamp(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	at := time.Now()
	if err := Register(home, testRunID(1), "codex", testAccount, at); err != nil {
		t.Fatal(err)
	}
	first, err := HistoryPage(ctx, home, "")
	if err != nil {
		t.Fatal(err)
	}
	if err = Register(home, testRunID(2), "codex", testAccount, at.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	root, err := open(home, false)
	if err != nil {
		t.Fatal(err)
	}
	stamp, err := registryStamp(root)
	root.Close()
	if err != nil {
		t.Fatal(err)
	}
	db, err := openHistoryIndex(ctx, home, true)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	// Simulate a timestamp collision without depending on filesystem precision.
	if _, err = db.ExecContext(ctx, "UPDATE native_history_state SET root_stamp=?", stamp); err != nil {
		t.Fatal(err)
	}
	page, err := HistoryPage(ctx, home, "")
	if err != nil || len(page.Entries) != 2 || page.Entries[0].RunID != testRunID(2) || page.FirstCursor == first.FirstCursor {
		t.Fatalf("event lost on timestamp collision: %+v %v", page, err)
	}
}
