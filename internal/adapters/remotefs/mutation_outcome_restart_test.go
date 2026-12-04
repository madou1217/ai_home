//go:build darwin || linux

package remotefs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/madou1217/ai_home/internal/adapters/remotefs/journal"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

func TestMutationOutcomeAndReplaySurviveAuthorityRestartAfterLostResponse(t *testing.T) {
	ctx := context.Background()
	root, state, opened := newWriterRecoveryFixture(t)
	first, err := NewMutator(ctx, root, state, "authority-restart-test")
	if err != nil {
		t.Fatal(err)
	}

	id := uuid.NewString()
	request := p.MutationRequest{
		ID: id, Operation: p.MutationWrite, Path: opened.Path,
		ParentIdentity: opened.ParentIdentity, Expected: &opened.Expected,
		Offset: 0, Data: []byte("committed-once"),
	}
	committed, err := first.Execute(ctx, request)
	if err != nil || committed.ID != id || committed.State != "committed" || committed.Written != len(request.Data) {
		t.Fatalf("first authority mutation = (%+v, %v), want committed receipt", committed, err)
	}
	filePath := filepath.Join(root, opened.Path)
	actual, err := os.ReadFile(filePath)
	if err != nil {
		t.Fatal(err)
	}
	if string(actual) != string(request.Data) {
		t.Fatalf("first authority write = %q, want %q", actual, request.Data)
	}

	// Deliberately discard the successful response: this is the authority-side
	// state after the transport lost the response to the caller.
	if err = first.Close(); err != nil {
		t.Fatalf("close first authority: %v", err)
	}

	// Change the file after the authority restart. A duplicate execution of
	// the old write would overwrite this marker; a receipt-only replay must not.
	if err = os.WriteFile(filePath, []byte("external-change"), 0600); err != nil {
		t.Fatal(err)
	}

	second, err := NewMutator(ctx, root, state, "authority-restart-test")
	if err != nil {
		t.Fatalf("reopen authority: %v", err)
	}
	defer second.Close()

	outcome, err := second.MutationOutcome(ctx, p.MountMutationOutcomeRequest{ID: id})
	if err != nil || outcome.ID != id || outcome.State != "committed" || outcome.Written != len(request.Data) {
		t.Fatalf("outcome after restart = (%+v, %v), want the persisted committed receipt", outcome, err)
	}

	replayed, err := second.Execute(ctx, request)
	if err != nil || replayed.ID != id || replayed.State != "committed" || replayed.Written != len(request.Data) {
		t.Fatalf("same-ID replay after restart = (%+v, %v), want original committed result", replayed, err)
	}
	actual, err = os.ReadFile(filePath)
	if err != nil {
		t.Fatal(err)
	}
	if string(actual) != "external-change" {
		t.Fatalf("same-ID replay re-executed the mutation: file=%q", actual)
	}

	changed := request
	changed.Data = []byte("different-payload")
	if _, err = second.Execute(ctx, changed); !errors.Is(err, journal.ErrIdentityConflict) {
		t.Fatalf("same ID with changed payload = %v, want ErrIdentityConflict", err)
	}
	actual, err = os.ReadFile(filePath)
	if err != nil {
		t.Fatal(err)
	}
	if string(actual) != "external-change" {
		t.Fatalf("conflicting replay changed authority data: file=%q", actual)
	}
}
