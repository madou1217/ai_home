package journal

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
)

func openRestartTestJournal(t *testing.T, dir string) *Journal {
	t.Helper()
	j, err := Open(context.Background(), dir, "workspace-restart-test", "authority-restart-test")
	if err != nil {
		t.Fatalf("open journal: %v", err)
	}
	return j
}

func TestUnresolvedIntentSurvivesProcessRestartAndBlocksWrites(t *testing.T) {
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "state")
	payload := map[string]any{"path": "file.txt", "offset": 0, "length": 7, "dataSha256": "9a1f..."}
	id := uuid.NewString()

	first := openRestartTestJournal(t, dir)
	instance := first.Instance()
	decision, err := first.Begin(ctx, id, "write", payload)
	if err != nil || !decision.Execute || decision.Ticket.id == "" {
		t.Fatalf("begin = (%+v, %v), want a new executable intent", decision, err)
	}
	if err = first.Close(); err != nil {
		t.Fatal(err)
	}

	// Reopening the same private journal models a connector process restart
	// after the intent was durably recorded but before Finish was committed.
	second := openRestartTestJournal(t, dir)
	defer second.Close()
	if second.Instance() != instance {
		t.Fatalf("journal instance changed across restart: %q -> %q", instance, second.Instance())
	}
	pending, err := second.Pending(ctx)
	if err != nil || len(pending) != 1 || pending[0].ID != id || pending[0].State != Intent {
		t.Fatalf("pending after restart = (%+v, %v), want the original unresolved intent", pending, err)
	}
	if _, err = second.Begin(ctx, id, "write", payload); !errors.Is(err, ErrUnresolved) {
		t.Fatalf("same operation after restart = %v, want ErrUnresolved (never replay)", err)
	}
	if _, err = second.Begin(ctx, uuid.NewString(), "write", map[string]any{"path": "other.txt"}); !errors.Is(err, ErrUnresolved) {
		t.Fatalf("different write after restart = %v, want global write gate", err)
	}
	if _, err = second.Begin(ctx, id, "write", map[string]any{"path": "changed.txt"}); !errors.Is(err, ErrIdentityConflict) {
		t.Fatalf("reused operation ID with changed payload = %v, want ErrIdentityConflict", err)
	}
}

func TestTerminalMutationReplayReturnsRecordedOutcomeAfterRestart(t *testing.T) {
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "state")
	payload := map[string]any{"path": "file.txt", "offset": 0, "length": 7}
	id := uuid.NewString()

	first := openRestartTestJournal(t, dir)
	decision, err := first.Begin(ctx, id, "write", payload)
	if err != nil || !decision.Execute {
		t.Fatalf("begin = (%+v, %v)", decision, err)
	}
	wantResult := map[string]any{"written": 7, "sha256": "recorded-result"}
	if err = first.Finish(ctx, decision.Ticket, Committed, wantResult); err != nil {
		t.Fatalf("finish committed: %v", err)
	}
	if err = first.Close(); err != nil {
		t.Fatal(err)
	}

	second := openRestartTestJournal(t, dir)
	defer second.Close()
	replay, err := second.Begin(ctx, id, "write", payload)
	if err != nil || replay.Execute || replay.Outcome.State != Committed {
		t.Fatalf("replay = (%+v, %v), want recorded committed outcome without execution", replay, err)
	}
	var got map[string]any
	if err = json.Unmarshal(replay.Outcome.Result, &got); err != nil {
		t.Fatalf("decode recorded result: %v", err)
	}
	if got["written"] != float64(7) || got["sha256"] != wantResult["sha256"] {
		t.Fatalf("replayed result = %#v, want %#v", got, wantResult)
	}
	pending, err := second.Pending(ctx)
	if err != nil || len(pending) != 0 {
		t.Fatalf("pending after terminal replay = (%+v, %v), want none", pending, err)
	}
}

func TestAmbiguousMutationSurvivesRestartAndRemainsWriteGate(t *testing.T) {
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "state")
	id := uuid.NewString()

	first := openRestartTestJournal(t, dir)
	decision, err := first.Begin(ctx, id, "rename", map[string]any{"source": "a", "destination": "b"})
	if err != nil || !decision.Execute {
		t.Fatalf("begin = (%+v, %v)", decision, err)
	}
	if err = first.Finish(ctx, decision.Ticket, Ambiguous, map[string]any{"reason": "response lost"}); err != nil {
		t.Fatalf("finish ambiguous: %v", err)
	}
	if err = first.Close(); err != nil {
		t.Fatal(err)
	}

	second := openRestartTestJournal(t, dir)
	defer second.Close()
	pending, err := second.Pending(ctx)
	if err != nil || len(pending) != 1 || pending[0].ID != id || pending[0].State != Ambiguous {
		t.Fatalf("pending after restart = (%+v, %v), want the ambiguous operation", pending, err)
	}
	if _, err = second.Begin(ctx, uuid.NewString(), "write", map[string]any{"path": "later.txt"}); !errors.Is(err, ErrUnresolved) {
		t.Fatalf("new write after ambiguous restart = %v, want ErrUnresolved", err)
	}
}

func TestJournalRestartRejectsDifferentWorkspaceAuthority(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	first := openRestartTestJournal(t, dir)
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(context.Background(), dir, "different-workspace", "authority-restart-test"); !errors.Is(err, ErrScopeConflict) {
		t.Fatalf("open with different workspace = %v, want ErrScopeConflict", err)
	}
	if _, err := Open(context.Background(), dir, "workspace-restart-test", "different-authority"); !errors.Is(err, ErrScopeConflict) {
		t.Fatalf("open with different authority = %v, want ErrScopeConflict", err)
	}
}
