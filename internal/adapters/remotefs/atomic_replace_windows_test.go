//go:build windows

package remotefs

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/madou1217/ai_home/internal/adapters/remotefs/journal"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
	"golang.org/x/sys/windows"
)

func windowsRootDiagnostic(root *winRoot) string {
	if root == nil {
		return "<nil>"
	}
	pinned, _, pinnedErr := winMeta(root.file)
	access := root.dirAccess
	if access == 0 {
		access = winDirAccess
	}
	pathFile, openErr := winOpenAbsolute(root.name, access, winSharePinned)
	var reopened p.MountMetadata
	var reopenedErr error
	if openErr == nil {
		reopened, _, reopenedErr = winMeta(pathFile)
		_ = pathFile.Close()
	}
	return fmt.Sprintf("name=%q expectedIdentity=%q valid=%v pinnedIdentity=%q pinnedErr=%v reopenedIdentity=%q reopenErr=%v openErr=%v",
		root.name, root.identity, root.valid(), pinned.Identity, pinnedErr, reopened.Identity, reopenedErr, openErr)
}

func windowsFileDiagnostic(name string) string {
	f, err := winOpenAbsolute(name, winAttrAccess, winShareAll)
	if err != nil {
		return fmt.Sprintf("path=%q openErr=%v", name, err)
	}
	md, links, metaErr := winMeta(f)
	closeErr := f.Close()
	return fmt.Sprintf("path=%q identity=%q links=%d metaErr=%v closeErr=%v", name, md.Identity, links, metaErr, closeErr)
}

func TestWindowsRenameInfoExVersionGate(t *testing.T) {
	for _, tc := range []struct {
		major, build uint32
		want         bool
	}{
		{6, 3, false}, {10, 10240, false}, {10, 14392, false}, {10, 14393, true}, {10, 22631, true}, {11, 1, true},
	} {
		if got := winSupportsRenameInfoExVersion(tc.major, tc.build); got != tc.want {
			t.Fatalf("version %d.%d support=%v want=%v", tc.major, tc.build, got, tc.want)
		}
	}
}

func TestWindowsAtomicReplaceKeepsReadersAndBackup(t *testing.T) {
	if !winAtomicReplaceSupported() {
		t.Skip("FileRenameInfoEx requires Windows 10 build 14393 or later")
	}
	base := t.TempDir()
	rootPath, statePath := filepath.Join(base, "workspace"), filepath.Join(base, "state")
	rootPath = newWinPrivateTestDir(t, base, "workspace")
	statePath = newWinPrivateTestDir(t, base, "state")
	if err := os.WriteFile(filepath.Join(rootPath, "target.txt"), []byte("old-target"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rootPath, "source.txt"), []byte("new-source"), 0600); err != nil {
		t.Fatal(err)
	}
	a, err := NewAuthorityWithState(rootPath, statePath)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	root, err := openWinRootForMutation(rootPath)
	if err != nil {
		t.Fatal(err)
	}
	defer root.close()
	id := uuid.NewString()
	oldRead, oldMD, err := a.open(p.MountPathRequest{Path: "target.txt"}, windows.FILE_GENERIC_READ, windows.FILE_NON_DIRECTORY_FILE)
	if err != nil {
		t.Fatalf("initial target read open: %v; authorityRoot={%s}; mutationRoot={%s}; target={%s}",
			err, windowsRootDiagnostic(a.root), windowsRootDiagnostic(root), windowsFileDiagnostic(filepath.Join(rootPath, "target.txt")))
	}
	defer oldRead.Close()
	oldLock, err := winOpenAt(root.file, "target.txt", winAttrAccess|windows.DELETE, windows.FILE_SHARE_READ|windows.FILE_SHARE_DELETE, windows.FILE_OPEN, windows.FILE_NON_DIRECTORY_FILE)
	if err != nil {
		t.Fatal(err)
	}
	defer oldLock.Close()
	source, err := winOpenAt(root.file, "source.txt", windows.FILE_GENERIC_READ|windows.FILE_GENERIC_WRITE|windows.DELETE, windows.FILE_SHARE_READ, windows.FILE_OPEN, windows.FILE_NON_DIRECTORY_FILE|windows.FILE_WRITE_THROUGH)
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	if err = winLink(oldLock, a.quarantine.file, id); err != nil {
		t.Fatal(err)
	}
	if !winQuarantineLinkMatches(a.quarantine, oldMD.Identity) {
		t.Fatal("private backup hard link was not recognized")
	}
	// During the backup phase, the public destination remains the old file
	// and the read authority permits only this exact private second link.
	visible, visibleMD, err := a.open(p.MountPathRequest{Path: "target.txt"}, windows.FILE_GENERIC_READ, windows.FILE_NON_DIRECTORY_FILE)
	if err != nil {
		t.Fatalf("read during retained-link phase: %v", err)
	}
	before, err := io.ReadAll(visible)
	closeErr := visible.Close()
	if err != nil || closeErr != nil || string(before) != "old-target" || visibleMD.Identity != oldMD.Identity {
		t.Fatalf("pre-publish read=%q metadata=%+v err=%v close=%v", before, visibleMD, err, closeErr)
	}
	if _, err = os.Stat(filepath.Join(rootPath, "target.txt")); err != nil {
		t.Fatalf("destination disappeared before atomic rename: %v", err)
	}
	// The retained hard link now pins the displaced object. Release the
	// temporary metadata/delete handle so it cannot impose a conflicting
	// share mode on the kernel's replacement open.
	if err = oldLock.Close(); err != nil {
		t.Fatal(err)
	}
	if err = winRenameReplace(source, root.file, "target.txt"); err != nil {
		t.Fatal(err)
	}
	// A pre-existing reader still refers to the displaced object, while new
	// pathname opens resolve to the source object after the one-step rename.
	oldBytes, err := io.ReadAll(oldRead)
	if err != nil || string(oldBytes) != "old-target" {
		t.Fatalf("retained read=%q err=%v", oldBytes, err)
	}
	fresh, freshMD, err := a.open(p.MountPathRequest{Path: "target.txt"}, windows.FILE_GENERIC_READ, windows.FILE_NON_DIRECTORY_FILE)
	if err != nil {
		t.Fatal(err)
	}
	newBytes, readErr := io.ReadAll(fresh)
	freshCloseErr := fresh.Close()
	if readErr != nil || freshCloseErr != nil || string(newBytes) != "new-source" || freshMD.Identity == oldMD.Identity {
		t.Fatalf("published read=%q metadata=%+v err=%v close=%v", newBytes, freshMD, readErr, freshCloseErr)
	}
	backup, err := winOpenAt(a.quarantine.file, id, winAttrAccess, winShareAll, windows.FILE_OPEN, windows.FILE_NON_DIRECTORY_FILE)
	if err != nil {
		t.Fatal(err)
	}
	backupMD, links, metaErr := winMeta(backup)
	backupCloseErr := backup.Close()
	if metaErr != nil || backupCloseErr != nil || links != 1 || backupMD.Identity != oldMD.Identity {
		t.Fatalf("backup metadata=%+v links=%d err=%v close=%v", backupMD, links, metaErr, backupCloseErr)
	}
	if _, err = os.Stat(filepath.Join(rootPath, "source.txt")); !os.IsNotExist(err) {
		t.Fatalf("source path still exists: %v", err)
	}
}

func TestWindowsAtomicReplaceMutationJournalPhases(t *testing.T) {
	if !winAtomicReplaceSupported() {
		t.Skip("FileRenameInfoEx requires Windows 10 build 14393 or later")
	}
	base := t.TempDir()
	rootPath, statePath := filepath.Join(base, "workspace"), filepath.Join(base, "state")
	rootPath = newWinPrivateTestDir(t, base, "workspace")
	statePath = newWinPrivateTestDir(t, base, "state")
	if err := os.WriteFile(filepath.Join(rootPath, "source.txt"), []byte("replacement"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rootPath, "target.txt"), []byte("displaced"), 0600); err != nil {
		t.Fatal(err)
	}
	root, err := openWinRoot(rootPath)
	if err != nil {
		t.Fatal(err)
	}
	source, err := winLookupAt(root.file, "source.txt")
	if err != nil {
		root.close()
		t.Fatal(err)
	}
	dest, err := winLookupAt(root.file, "target.txt")
	root.close()
	if err != nil {
		t.Fatal(err)
	}
	m, err := NewMutator(context.Background(), rootPath, statePath, "atomic-replace-test")
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	if !containsFeature(m.WriteFeatures(), p.WriteFeatureReplaceAtomicDestination) {
		t.Fatal("atomic replacement capability not advertised on a supported NTFS host")
	}
	id := uuid.NewString()
	out, err := m.Execute(context.Background(), p.MutationRequest{ID: id, Operation: p.MutationRename, Path: "source.txt", ParentIdentity: sourceParentIdentity(t, rootPath), Expected: &source, Destination: "target.txt", DestinationParentIdentity: sourceParentIdentity(t, rootPath), DestinationExpected: &dest, ReplaceMode: p.ReplaceAtomicDestination})
	if err != nil || out.State != string(journal.Committed) || out.Metadata == nil || out.Metadata.Identity != source.Identity {
		audit, auditErr := m.InspectNamespacePhases(context.Background(), id)
		t.Fatalf("result=%+v err=%v audit=%+v auditErr=%v", out, err, audit, auditErr)
	}
	audit, err := m.InspectNamespacePhases(context.Background(), id)
	if err != nil || len(audit.Phases) != 4 || audit.Phases[0].Phase != journal.PhaseRetainStarted || audit.Phases[1].Phase != journal.PhaseRetained || audit.Phases[2].Phase != journal.PhasePublishStarted || audit.Phases[3].Phase != journal.PhasePublished {
		t.Fatalf("namespace audit=%+v err=%v", audit, err)
	}
}

func containsFeature(features []string, want string) bool {
	for _, feature := range features {
		if feature == want {
			return true
		}
	}
	return false
}

func sourceParentIdentity(t *testing.T, rootPath string) string {
	t.Helper()
	root, err := openWinRoot(rootPath)
	if err != nil {
		t.Fatal(err)
	}
	defer root.close()
	return root.identity
}

func TestWindowsDiscardAtomicBackupPreservesOriginalAndAcknowledges(t *testing.T) {
	if !winAtomicReplaceSupported() {
		t.Skip("FileRenameInfoEx requires Windows 10 build 14393 or later")
	}
	base := t.TempDir()
	rootPath, statePath := filepath.Join(base, "workspace"), filepath.Join(base, "state")
	rootPath = newWinPrivateTestDir(t, base, "workspace")
	statePath = newWinPrivateTestDir(t, base, "state")
	if err := os.WriteFile(filepath.Join(rootPath, "source.txt"), []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rootPath, "target.txt"), []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	root, err := openWinRoot(rootPath)
	if err != nil {
		t.Fatal(err)
	}
	defer root.close()
	source, err := winLookupAt(root.file, "source.txt")
	if err != nil {
		t.Fatal(err)
	}
	dest, err := winLookupAt(root.file, "target.txt")
	if err != nil {
		t.Fatal(err)
	}
	m, err := NewMutator(context.Background(), rootPath, statePath, "atomic-discard-test")
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	id := uuid.NewString()
	req := p.MutationRequest{ID: id, Operation: p.MutationRename, Path: "source.txt", ParentIdentity: root.identity, Expected: &source, Destination: "target.txt", DestinationParentIdentity: root.identity, DestinationExpected: &dest, ReplaceMode: p.ReplaceAtomicDestination}
	if _, err = m.log.BeginWithEvidence(context.Background(), id, p.MutationRename, req, evidence(req)); err != nil {
		t.Fatal(err)
	}
	if err = m.recordWinNamespacePhase(context.Background(), id, journal.PhaseRetainStarted, dest); err != nil {
		t.Fatal(err)
	}
	old, err := winOpenAt(root.file, "target.txt", winAttrAccess|windows.DELETE, windows.FILE_SHARE_READ, windows.FILE_OPEN, windows.FILE_NON_DIRECTORY_FILE)
	if err != nil {
		t.Fatal(err)
	}
	if err = winLink(old, m.quarantine.file, id); err != nil {
		_ = old.Close()
		t.Fatal(err)
	}
	if err = flushWinDir(m.quarantine.file); err != nil {
		_ = old.Close()
		t.Fatal(err)
	}
	backup, err := winOpenAt(m.quarantine.file, id, winAttrAccess, winShareAll, windows.FILE_OPEN, windows.FILE_NON_DIRECTORY_FILE)
	if err != nil {
		_ = old.Close()
		t.Fatal(err)
	}
	backupMD, links, metaErr := winMeta(backup)
	closeBackupErr := backup.Close()
	if metaErr != nil || closeBackupErr != nil || links != 2 {
		_ = old.Close()
		t.Fatalf("backup links=%d err=%v close=%v", links, metaErr, closeBackupErr)
	}
	if err = m.recordWinNamespacePhase(context.Background(), id, journal.PhaseRetained, backupMD); err != nil {
		_ = old.Close()
		t.Fatal(err)
	}
	if err = m.recordWinNamespacePhase(context.Background(), id, journal.PhasePublishStarted, source); err != nil {
		_ = old.Close()
		t.Fatal(err)
	}
	if err = old.Close(); err != nil {
		t.Fatal(err)
	}
	pending, err := m.InspectUnresolved(context.Background())
	if err != nil || len(pending) != 1 || pending[0].AtomicReplacement != "backup_linked_destination_present" {
		t.Fatalf("pending=%+v err=%v", pending, err)
	}
	if err := m.AcknowledgeUnresolved(context.Background(), id, pending[0].ObservationSHA256, "must not reopen with live duplicate link"); err == nil {
		t.Fatal("generic ack reopened authority with a live duplicate backup")
	}
	reader, err := winOpenAt(root.file, "target.txt", windows.FILE_GENERIC_READ, winShareAll, windows.FILE_OPEN, windows.FILE_NON_DIRECTORY_FILE)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	out, err := m.DiscardAtomicBackup(context.Background(), id, pending[0].ObservationSHA256, "discard only the duplicate NTFS backup link; original target is unchanged", true)
	if err != nil {
		t.Fatal(err)
	}
	if out.AtomicReplacement != "backup_discarded_destination_unchanged" || out.Quarantine == nil || out.Quarantine.Status != "missing" || out.Destination == nil || out.Destination.LinkCount != 1 {
		t.Fatalf("post-discard observation=%+v", out)
	}
	if raw, err := io.ReadAll(reader); err != nil || string(raw) != "old" {
		t.Fatalf("existing reader after backup discard=%q err=%v", raw, err)
	}
	acknowledged, err := m.log.IsAcknowledged(context.Background(), id)
	if err != nil || !acknowledged {
		t.Fatalf("acknowledged=%v err=%v", acknowledged, err)
	}
	if got, err := os.ReadFile(filepath.Join(rootPath, "target.txt")); err != nil || string(got) != "old" {
		t.Fatalf("target=%q err=%v", got, err)
	}
	if got, err := os.ReadFile(filepath.Join(rootPath, "source.txt")); err != nil || string(got) != "new" {
		t.Fatalf("source=%q err=%v", got, err)
	}
	if _, err := os.Stat(filepath.Join(statePath, "namespace-retained", id)); !os.IsNotExist(err) {
		t.Fatalf("backup link still exists: %v", err)
	}
}
