package nativeagentrun

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func pruneGen(r HistoryRecovery) string { return filepath.Base(filepath.Dir(r.Active)) }
func candidateFor(t *testing.T, p HistoryPrunePreview, id string) HistoryPruneCandidate {
	t.Helper()
	for _, c := range p.Candidates {
		if c.Generation == id {
			return c
		}
	}
	t.Fatalf("missing generation %s: %+v", id, p)
	return HistoryPruneCandidate{}
}
func TestHistoryPruneConfirmedInactiveGeneration(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	if err := Register(home, testRunID(1), "codex", testAccount, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := HistoryPage(ctx, home, ""); err != nil {
		t.Fatal(err)
	}
	original, err := os.ReadFile(originalHistoryPath(home))
	if err != nil {
		t.Fatal(err)
	}
	receipt := filepath.Join(base(home), testRunID(1), "launch.json")
	raw, err := os.ReadFile(receipt)
	if err != nil {
		t.Fatal(err)
	}
	one, err := RecoverHistoryIndex(ctx, home)
	if err != nil {
		t.Fatal(err)
	}
	two, err := RecoverHistoryIndex(ctx, home)
	if err != nil {
		t.Fatal(err)
	}
	old, active := pruneGen(one), pruneGen(two)
	p, err := PreviewHistoryPrune(ctx, home)
	if err != nil {
		t.Fatal(err)
	}
	c := candidateFor(t, p, old)
	if c.Status != "eligible" || len(c.Confirmation) != 64 || c.Files != 2 || p.Active != active || !p.OriginalPreserved {
		t.Fatalf("preview: %+v", p)
	}
	if candidateFor(t, p, active).Status != "active" {
		t.Fatal("active not protected")
	}
	if _, err = PruneHistoryGeneration(ctx, home, active, c.Confirmation); !errors.Is(err, ErrHistoryPruneProtected) {
		t.Fatalf("active prune: %v", err)
	}
	if _, err = PruneHistoryGeneration(ctx, home, old, strings.Repeat("0", 64)); !errors.Is(err, ErrHistoryPruneChanged) {
		t.Fatalf("wrong token: %v", err)
	}
	// Content modification invalidates a confirmation, even after physical damage.
	if err = os.WriteFile(one.Active, []byte("damaged index"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = PruneHistoryGeneration(ctx, home, old, c.Confirmation); !errors.Is(err, ErrHistoryPruneChanged) {
		t.Fatalf("stale token: %v", err)
	}
	p, err = PreviewHistoryPrune(ctx, home)
	if err != nil {
		t.Fatal(err)
	}
	c = candidateFor(t, p, old)
	if c.Status != "eligible" {
		t.Fatalf("owned damaged generation: %+v", c)
	}
	_, guard, err := pinHistoryIndex(home)
	if err != nil || guard == nil {
		t.Fatalf("guard: %v", err)
	}
	if _, err = PruneHistoryGeneration(ctx, home, old, c.Confirmation); !errors.Is(err, ErrHistoryRecoveryBusy) {
		t.Fatalf("reader exclusion: %v", err)
	}
	guard.Close()
	result, err := PruneHistoryGeneration(ctx, home, old, c.Confirmation)
	if err != nil || !result.Removed || result.RemovedFiles != c.Files || result.LogicalBytes != c.LogicalBytes {
		t.Fatalf("prune=%+v %v", result, err)
	}
	if _, err = os.Stat(filepath.Dir(one.Active)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("removed directory: %v", err)
	}
	for path, want := range map[string][]byte{originalHistoryPath(home): original, receipt: raw} {
		got, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("protected file changed: %s %v", path, err)
		}
	}
	page, err := HistoryPage(ctx, home, two.History.FirstCursor)
	if err != nil || len(page.Entries) != 1 {
		t.Fatalf("active cursor changed: %+v %v", page, err)
	}
}

func TestHistoryPruneProtectsUnknownAndLegacy(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	if err := Register(home, testRunID(1), "claude", testAccount, time.Now()); err != nil {
		t.Fatal(err)
	}
	legacy, err := RecoverHistoryIndex(ctx, home)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(filepath.Join(filepath.Dir(legacy.Active), historyOwnerName)); err != nil {
		t.Fatal(err)
	}
	foreign, err := RecoverHistoryIndex(ctx, home)
	if err != nil {
		t.Fatal(err)
	}
	unknown, err := RecoverHistoryIndex(ctx, home)
	if err != nil {
		t.Fatal(err)
	}
	_, err = RecoverHistoryIndex(ctx, home)
	if err != nil {
		t.Fatal(err)
	}
	// A foreign, valid SQLite header must not be accepted with a stale owner marker.
	data, err := os.ReadFile(foreign.Active)
	if err != nil {
		t.Fatal(err)
	}
	for i := 68; i < 72; i++ {
		data[i] = 0
	}
	if err = os.WriteFile(foreign.Active, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(filepath.Dir(unknown.Active), "unrelated"), []byte("preserve"), 0600); err != nil {
		t.Fatal(err)
	}
	p, err := PreviewHistoryPrune(ctx, home)
	if err != nil {
		t.Fatal(err)
	}
	if candidateFor(t, p, pruneGen(legacy)).Status != "eligible" {
		t.Fatalf("legacy: %+v", p)
	}
	for _, r := range []HistoryRecovery{foreign, unknown} {
		c := candidateFor(t, p, pruneGen(r))
		if c.Status != "protected" || c.Confirmation != "" {
			t.Fatalf("unknown candidate: %+v", c)
		}
		if _, err = PruneHistoryGeneration(ctx, home, pruneGen(r), strings.Repeat("0", 64)); !errors.Is(err, ErrHistoryPruneProtected) {
			t.Fatalf("protected: %v", err)
		}
	}
	c := candidateFor(t, p, pruneGen(legacy))
	if _, err = PruneHistoryGeneration(ctx, home, pruneGen(legacy), c.Confirmation); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(foreign.Active); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("foreign changed: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(filepath.Dir(unknown.Active), "unrelated")); err != nil || string(got) != "preserve" {
		t.Fatalf("unknown changed: %v", err)
	}
}

func TestHistoryPruneReleasesRecoverySlot(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	if err := Register(home, testRunID(1), "codex", testAccount, time.Now()); err != nil {
		t.Fatal(err)
	}
	var first HistoryRecovery
	for i := 0; i < historyRecoveryLimit; i++ {
		r, err := RecoverHistoryIndex(ctx, home)
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			first = r
		}
	}
	if _, err := RecoverHistoryIndex(ctx, home); !errors.Is(err, ErrHistoryRecoveryLimit) {
		t.Fatalf("expected cap: %v", err)
	}
	_, guard, err := pinHistoryIndex(home)
	if err != nil {
		t.Fatal(err)
	}
	preview, err := PreviewHistoryPrune(ctx, home)
	guard.Close()
	if err != nil {
		t.Fatal("read-only preview should coexist with query lease", err)
	}
	c := candidateFor(t, preview, pruneGen(first))
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err = PruneHistoryGeneration(cancelled, home, c.Generation, c.Confirmation); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel: %v", err)
	}
	if _, err = os.Stat(first.Active); err != nil {
		t.Fatal("cancelled operation removed file", err)
	}
	if _, err = PruneHistoryGeneration(ctx, home, c.Generation, c.Confirmation); err != nil {
		t.Fatal(err)
	}
	if _, err = RecoverHistoryIndex(ctx, home); err != nil {
		t.Fatal("freed slot not reusable", err)
	}
}
