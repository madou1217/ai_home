package nativeagentrun

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRecoverHistoryIndexPreservesDamagedDatabase(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	at := time.Now()
	for i := 0; i < 35; i++ {
		if err := Register(home, testRunID(i), "codex", testAccount, at); err != nil {
			t.Fatal(err)
		}
	}
	first, err := HistoryPage(ctx, home, "")
	if err != nil || first.NextCursor == "" {
		t.Fatalf("first: %+v %v", first, err)
	}
	original := originalHistoryPath(home)
	damaged := []byte("physically damaged SQLite header")
	if err = os.WriteFile(original, damaged, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = HistoryPage(ctx, home, ""); err == nil {
		t.Fatal("ordinary history should not replace unknown bytes")
	}
	// Simulate retained auxiliary files. Recovery never opens the damaged index.
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if err = os.WriteFile(original+suffix, []byte(suffix), 0600); err != nil {
			t.Fatal(err)
		}
	}
	r, err := RecoverHistoryIndex(ctx, home)
	if err != nil {
		t.Fatal(err)
	}
	if r.Previous != original || r.Active == original || len(r.History.Entries) != 30 || r.History.IndexSkipped != 0 || r.History.FirstCursor == first.FirstCursor {
		t.Fatalf("recovery: %+v", r)
	}
	for suffix, want := range map[string][]byte{"": damaged, "-wal": []byte("-wal"), "-shm": []byte("-shm"), "-journal": []byte("-journal")} {
		got, err := os.ReadFile(original + suffix)
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("old index modified %s: %q %v", suffix, got, err)
		}
	}
	if _, err = HistoryPage(ctx, home, first.NextCursor); !errors.Is(err, ErrHistoryChanged) {
		t.Fatalf("old cursor: %v", err)
	}
	page, err := HistoryPage(ctx, home, r.History.NextCursor)
	if err != nil || len(page.Entries) != 5 {
		t.Fatalf("continuation: %+v %v", page, err)
	}
	if err = Register(home, testRunID(35), "claude", testAccount, at.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	page, err = HistoryPage(ctx, home, "")
	if err != nil || page.Entries[0].RunID != testRunID(35) {
		t.Fatalf("launch after recovery: %+v %v", page, err)
	}
	if _, err = Lookup(home, testRunID(0)); err != nil {
		t.Fatal(err)
	}
	report, err := InspectStorage(ctx, home, at.UnixMilli())
	if err != nil || report.Valid != 36 || report.Index.Files < 1 || report.Index.Incomplete || report.PreservedIndex.Files != 4 || report.RecoveryGenerations != 1 {
		t.Fatalf("report: %+v %v", report, err)
	}
	// Recover again without touching the previously active generation.
	if err = os.WriteFile(r.Active, damaged, 0600); err != nil {
		t.Fatal(err)
	}
	r2, err := RecoverHistoryIndex(ctx, home)
	if err != nil || r2.Previous != r.Active || r2.Active == r.Active {
		t.Fatalf("second recovery: %+v %v", r2, err)
	}
	got, err := os.ReadFile(r.Active)
	if err != nil || !bytes.Equal(got, damaged) {
		t.Fatalf("previous generation modified: %q %v", got, err)
	}
}

func TestRecoverHistoryIndexBoundaries(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	if err := Register(home, testRunID(1), "codex", testAccount, time.Now()); err != nil {
		t.Fatal(err)
	}
	first, err := HistoryPage(ctx, home, "")
	if err != nil {
		t.Fatal(err)
	}
	root, err := openRecoveryRoot(home, true)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	lock, err := openRecoveryLock(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = RecoverHistoryIndex(ctx, home); !errors.Is(err, ErrHistoryRecoveryBusy) {
		t.Fatalf("concurrent recovery: %v", err)
	}
	lock.Close()
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err = RecoverHistoryIndex(cancelled, home); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel: %v", err)
	}
	same, err := HistoryPage(ctx, home, first.FirstCursor)
	if err != nil || same.FirstCursor != first.FirstCursor {
		t.Fatalf("old generation changed: %+v %v", same, err)
	}
	unknown := []byte("unknown pointer")
	marker := filepath.Join(recoveryBase(home), "active")
	if err = os.WriteFile(marker, unknown, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = RecoverHistoryIndex(ctx, home); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unknown marker: %v", err)
	}
	got, err := os.ReadFile(marker)
	if err != nil || !bytes.Equal(got, unknown) {
		t.Fatalf("marker modified: %q %v", got, err)
	}
	if err = os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < historyRecoveryLimit; i++ {
		if err = root.Mkdir(testRunID(i)[3:], 0700); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = RecoverHistoryIndex(ctx, home); !errors.Is(err, ErrHistoryRecoveryLimit) {
		t.Fatalf("limit: %v", err)
	}
	if _, err = os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected marker: %v", err)
	}
}

func TestRecoveryRefusesSymlinkPaths(t *testing.T) {
	home := t.TempDir()
	ctx := context.Background()
	if err := Register(home, testRunID(1), "codex", testAccount, time.Now()); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.Symlink(outside, recoveryBase(home)); err != nil {
		t.Skipf("symlink: %v", err)
	}
	if _, err := RecoverHistoryIndex(ctx, home); !errors.Is(err, ErrInvalid) {
		t.Fatalf("symlink recovery: %v", err)
	}
	if _, err := HistoryPage(ctx, home, ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("symlink query: %v", err)
	}
	entries, err := os.ReadDir(outside)
	if err != nil || len(entries) != 0 {
		t.Fatalf("external directory changed: %v %v", entries, err)
	}
	if err = os.Remove(recoveryBase(home)); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(filepath.Join(outside, "journal"), originalHistoryPath(home)+"-journal"); err != nil {
		t.Fatal(err)
	}
	if _, err = HistoryPage(ctx, home, ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unsafe sidecar: %v", err)
	}
}
