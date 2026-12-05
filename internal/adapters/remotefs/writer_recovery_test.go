//go:build darwin || linux

package remotefs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/madou1217/ai_home/internal/adapters/remotefs/journal"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

func newWriterRecoveryFixture(t *testing.T) (string, string, p.MountWriteOpenRequest) {
	t.Helper()
	dir := t.TempDir()
	root, state := filepath.Join(dir, "root"), filepath.Join(dir, "state")
	for _, name := range []string{root, state} {
		if err := os.Mkdir(name, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := newWriteMountGuard(root, state); errors.Is(err, ErrUnsupportedWritableStorage) {
		t.Skipf("native writer recovery fixture requires a supported local filesystem: %v", err)
	} else if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, "file.txt")
	if err := os.WriteFile(file, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	parent, err := os.Stat(root)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	return root, state, p.MountWriteOpenRequest{MountPathRequest: p.MountPathRequest{Path: "file.txt", ParentIdentity: fileIdentity(parent), Identity: fileIdentity(info)}, Expected: mountMetadata(info)}
}

func TestWriterGuardCleanCloseAndSessionReset(t *testing.T) {
	ctx := context.Background()
	root, state, request := newWriterRecoveryFixture(t)
	m, err := NewMutator(ctx, root, state, "guard-test")
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	first, err := m.OpenWritable(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	second, err := m.OpenWritable(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	guards, err := m.log.PendingWriterGuards(ctx)
	if err != nil || len(guards) != 2 {
		t.Fatalf("guards=%v err=%v", guards, err)
	}
	if err = m.ReleaseWriteHandle(p.MountHandleRequest{Handle: first.Handle}); err != nil {
		t.Fatal(err)
	}
	guards, err = m.log.PendingWriterGuards(ctx)
	if err != nil || len(guards) != 1 || guards[0].ID != second.Handle {
		t.Fatalf("remaining=%v err=%v", guards, err)
	}
	if err = m.ResetSession(); err != nil {
		t.Fatal(err)
	}
	if pending, err := m.log.HasWriterGuards(ctx); err != nil || pending {
		t.Fatalf("pending=%v err=%v", pending, err)
	}
	if err = m.Close(); err != nil {
		t.Fatal(err)
	}
	snapshot, err := journal.InspectBinding(ctx, state)
	if err != nil || snapshot.Version != 3 || snapshot.UnclosedWriters != 0 {
		t.Fatalf("binding=%+v err=%v", snapshot, err)
	}
	reopened, err := NewMutator(ctx, root, state, "guard-test")
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if err = reopened.WriteReady(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestWriterGuardInterruptedCloseRequiresOfflineReview(t *testing.T) {
	ctx := context.Background()
	root, state, request := newWriterRecoveryFixture(t)
	m, err := NewMutator(ctx, root, state, "guard-test")
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	opened, err := m.OpenWritable(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate loss of the process after native close but before durable
	// completion. Do not run the ordinary close protocol for this handle.
	m.mu.Lock()
	w := m.writers[opened.Handle]
	closeErr := w.file.Close()
	delete(m.writers, opened.Handle)
	m.mu.Unlock()
	if closeErr != nil {
		t.Fatal(closeErr)
	}
	if err = m.Close(); err != nil {
		t.Fatal(err)
	}
	m2, err := NewMutator(ctx, root, state, "guard-test")
	if err != nil {
		t.Fatal(err)
	}
	defer m2.Close()
	if err = m2.WriteReady(ctx); !errors.Is(err, journal.ErrUnresolved) {
		t.Fatalf("write ready=%v", err)
	}
	if _, err = m2.OpenWritable(ctx, request); !errors.Is(err, journal.ErrUnresolved) {
		t.Fatalf("open=%v", err)
	}
	observations, err := m2.InspectWriterRecovery(ctx)
	if err != nil || len(observations) != 1 {
		t.Fatalf("observations=%v err=%v", observations, err)
	}
	ob := observations[0]
	if ob.Guard.ID != opened.Handle || !ob.SameFileIdentity {
		t.Fatalf("unexpected observation %+v", ob)
	}
	if err = m2.AcknowledgeWriterRecovery(ctx, opened.Handle, "stale", "review"); err == nil {
		t.Fatal("stale acknowledgement accepted")
	}
	if err = m2.AcknowledgeWriterRecovery(ctx, opened.Handle, ob.ObservationSHA256, "offline review; durability not inferred"); err != nil {
		t.Fatal(err)
	}
	if err = m2.WriteReady(ctx); err != nil {
		t.Fatal(err)
	}
	audit, err := m2.InspectWriterRecoveryAudit(ctx, "", 100)
	if err != nil || len(audit) != 1 || audit[0].ID != opened.Handle {
		t.Fatalf("audit=%v err=%v", audit, err)
	}
	if err = m2.AcknowledgeWriterRecovery(ctx, opened.Handle, ob.ObservationSHA256, "second acknowledgement"); err == nil {
		t.Fatal("acknowledgement overwritten")
	}
}

func TestWriterGuardCloseFailureRetainsEvidence(t *testing.T) {
	ctx := context.Background()
	root, state, request := newWriterRecoveryFixture(t)
	m, err := NewMutator(ctx, root, state, "guard-test")
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	opened, err := m.OpenWritable(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	w := m.writers[opened.Handle]
	closeErr := w.file.Close()
	delete(m.writers, opened.Handle)
	err = m.finishWriterClose(opened.Handle, errors.Join(closeErr, errors.New("injected close error")))
	m.mu.Unlock()
	if !errors.Is(err, journal.ErrUnresolved) {
		t.Fatalf("close=%v", err)
	}
	if pending, err := m.log.HasWriterGuards(ctx); err != nil || !pending {
		t.Fatalf("pending=%v err=%v", pending, err)
	}
	if err = m.WriteReady(ctx); !errors.Is(err, journal.ErrUnresolved) {
		t.Fatalf("write ready=%v", err)
	}
}

func TestFirstWriteBindingAcceptsPrecreatedEmptyRetainedDirectory(t *testing.T) {
	root, state, _ := newWriterRecoveryFixture(t)
	retained := filepath.Join(state, "namespace-retained")
	if err := os.Mkdir(retained, 0700); err != nil {
		t.Fatal(err)
	}
	m, err := NewMutator(context.Background(), root, state, "guard-test")
	if err != nil {
		t.Fatalf("empty private retained directory should allow first binding: %v", err)
	}
	if err = m.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestFirstWriteBindingRejectsNonEmptyUnboundRetainedDirectory(t *testing.T) {
	root, state, _ := newWriterRecoveryFixture(t)
	retained := filepath.Join(state, "namespace-retained")
	if err := os.Mkdir(retained, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(retained, "unclaimed"), []byte("evidence"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewMutator(context.Background(), root, state, "guard-test"); !errors.Is(err, ErrBindingAdoptionRequired) {
		t.Fatalf("non-empty unbound retained directory error = %v, want explicit adoption", err)
	}
}

func TestFirstWriteBindingRejectsExistingUnboundJournal(t *testing.T) {
	root, state, _ := newWriterRecoveryFixture(t)
	if err := os.WriteFile(filepath.Join(state, "operations.sqlite3"), []byte("unclaimed"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewMutator(context.Background(), root, state, "guard-test"); !errors.Is(err, ErrBindingAdoptionRequired) {
		t.Fatalf("existing unbound journal error = %v, want explicit adoption", err)
	}
}
