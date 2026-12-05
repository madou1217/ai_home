//go:build windows

package remotefs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestWindowsFirstWriteBindingAcceptsReadAuthorityRetainedDirectory(t *testing.T) {
	base := t.TempDir()
	root := newWinPrivateTestDir(t, base, "workspace")
	state := newWinPrivateTestDir(t, base, "state")

	// This is the exact production order in Connector.Dial: the read authority
	// pins/creates namespace-retained before the experimental write plane binds.
	authority, err := NewAuthorityWithState(root, state)
	if err != nil {
		t.Fatal(err)
	}
	defer authority.Close()
	if _, err = os.Stat(filepath.Join(state, "namespace-retained")); err != nil {
		t.Fatalf("read authority did not create retained namespace: %v", err)
	}

	mutator, err := NewMutator(context.Background(), root, state, "windows-first-binding")
	if err != nil {
		t.Fatalf("first write binding rejected empty retained namespace: %v", err)
	}
	if err = mutator.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestWindowsFirstWriteBindingRejectsNonEmptyUnboundRetainedDirectory(t *testing.T) {
	base := t.TempDir()
	root := newWinPrivateTestDir(t, base, "workspace")
	state := newWinPrivateTestDir(t, base, "state")
	authority, err := NewAuthorityWithState(root, state)
	if err != nil {
		t.Fatal(err)
	}
	authority.Close()
	retained := filepath.Join(state, "namespace-retained")
	if err = os.WriteFile(filepath.Join(retained, "unclaimed"), []byte("evidence"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = NewMutator(context.Background(), root, state, "windows-first-binding"); !errors.Is(err, ErrBindingAdoptionRequired) {
		t.Fatalf("non-empty retained namespace error = %v, want explicit adoption", err)
	}
}

func TestWindowsFirstWriteBindingRejectsExistingUnboundJournal(t *testing.T) {
	base := t.TempDir()
	root := newWinPrivateTestDir(t, base, "workspace")
	state := newWinPrivateTestDir(t, base, "state")
	authority, err := NewAuthorityWithState(root, state)
	if err != nil {
		t.Fatal(err)
	}
	authority.Close()
	if err = os.WriteFile(filepath.Join(state, "operations.sqlite3"), []byte("unclaimed"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = NewMutator(context.Background(), root, state, "windows-first-binding"); !errors.Is(err, ErrBindingAdoptionRequired) {
		t.Fatalf("existing unbound journal error = %v, want explicit adoption", err)
	}
}
