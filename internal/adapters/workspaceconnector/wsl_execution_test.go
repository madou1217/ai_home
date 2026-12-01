package workspaceconnector

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/madou1217/ai_home/internal/remoteconnector"
	"github.com/madou1217/ai_home/internal/runtime/wslhost"
)

func legacyWSLFixture(t *testing.T) (jobMeta, *jobManager, string, []byte, []byte) {
	t.Helper()
	identity := "test-authority-identity"
	meta := jobMeta{
		ID: "job-0123456789abcdef01", Backend: "wsl", CreatedAt: time.Now().UnixMilli(),
		Args: []string{"-c", "print('legacy')"}, TimeoutMS: 5000,
		Cwd:             `C:\workspace`,
		WSLDistribution: "Ubuntu", WSLStateRoot: "/home/test/.local/state/aih-wsl-supervisor-v3",
		WSLWorkspaceRoot: "/mnt/c/workspace",
		WSLExecutionRoot: "/home/test/.local/state/aih-wsl-supervisor-v3/mount-0123456789abcdef",
		WSLWorkspaceID:   "workspace-id", WSLStateDirLinux: "/mnt/c/workspace/.aih-state",
		WSLWindowsRoot: `C:\workspace`, WSLWindowsState: `C:\workspace\.aih-state`,
		WSLAuthorityIdentity: identity, WSLCwd: "/workspace", WSLExecutable: "/usr/bin/python3",
	}
	spec, err := wslSpecFromMeta(meta)
	if err != nil {
		t.Fatal(err)
	}
	meta.WSLFingerprint, err = wslhost.ExecutionFingerprint(spec, identity)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err = os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	stdout := []byte("legacy stdout\n")
	stderr := []byte("legacy stderr\n")
	if err = os.WriteFile(filepath.Join(dir, "stdout.log"), stdout, 0o600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "stderr.log"), stderr, 0o600); err != nil {
		t.Fatal(err)
	}
	started := time.Now().Add(-time.Second).UnixMilli()
	status := jobStatus{
		FamilyConfirmed: true, State: remoteconnector.JobExited, ExitCode: 0,
		StartedAt: started, EndedAt: started + 500,
		StdoutBytes: int64(len(stdout)), StderrBytes: int64(len(stderr)),
		WSLProofVersion: wslReceiptVersionLegacy, WSLFingerprint: meta.WSLFingerprint,
	}
	if err = writeJSONFile(filepath.Join(dir, "status.json"), status); err != nil {
		t.Fatal(err)
	}
	if err = syncOwnedJobDir(dir); err != nil {
		t.Fatal(err)
	}
	manager := &jobManager{isolationIdentity: identity}
	return meta, manager, dir, stdout, stderr
}

func TestConfirmedWSLStatusRequiresMetadataBoundReceiptVersion(t *testing.T) {
	meta, _, _, _, _ := legacyWSLFixture(t)
	legacy := jobStatus{
		FamilyConfirmed: true, State: remoteconnector.JobExited,
		StartedAt: 10, EndedAt: 20, WSLProofVersion: wslReceiptVersionLegacy,
		WSLFingerprint: meta.WSLFingerprint,
	}
	if !confirmedWSLStatus(meta, legacy) {
		t.Fatal("legacy v3 receipt was rejected")
	}
	legacy.WSLProofVersion = wslReceiptVersion
	if confirmedWSLStatus(meta, legacy) {
		t.Fatal("v4 receipt was accepted for legacy v3 metadata")
	}
	meta.WSLProtocolVersion = wslReceiptVersion
	spec, err := wslSpecFromMeta(meta)
	if err != nil {
		t.Fatal(err)
	}
	meta.WSLFingerprint, err = wslhost.ExecutionFingerprint(spec, meta.WSLAuthorityIdentity)
	if err != nil {
		t.Fatal(err)
	}
	current := jobStatus{
		FamilyConfirmed: true, State: remoteconnector.JobExited,
		StartedAt: 10, EndedAt: 20, WSLProofVersion: wslReceiptVersion,
		WSLFingerprint: meta.WSLFingerprint,
	}
	if !confirmedWSLStatus(meta, current) {
		t.Fatal("v4 receipt was rejected for v4 metadata")
	}
	current.WSLProofVersion = wslReceiptVersionLegacy
	if confirmedWSLStatus(meta, current) {
		t.Fatal("v3 receipt was accepted for v4 metadata")
	}
}

func TestSnapshotWSLReadsCompleteLegacyTerminalWithoutGuest(t *testing.T) {
	meta, manager, dir, wantOut, wantErr := legacyWSLFixture(t)
	request := remoteconnector.WatchJobRequest{JobID: meta.ID}
	got, more, err := manager.snapshotWSL(meta, dir, request)
	if err != nil {
		t.Fatal(err)
	}
	if !more || got.State != remoteconnector.JobExited || got.EndedAt == 0 {
		t.Fatalf("unexpected legacy terminal snapshot: more=%v result=%+v", more, got)
	}
	out, err := base64.StdEncoding.DecodeString(got.Stdout)
	if err != nil || string(out) != string(wantOut) {
		t.Fatalf("stdout=%q err=%v", out, err)
	}
	stderr, err := base64.StdEncoding.DecodeString(got.Stderr)
	if err != nil || string(stderr) != string(wantErr) {
		t.Fatalf("stderr=%q err=%v", stderr, err)
	}
	request.StdoutOffset = int64(len(wantOut))
	request.StderrOffset = int64(len(wantErr))
	got, more, err = manager.snapshotWSL(meta, dir, request)
	if err != nil {
		t.Fatal(err)
	}
	if more || got.State != remoteconnector.JobExited || got.Stdout != "" || got.Stderr != "" {
		t.Fatalf("unexpected drained legacy snapshot: more=%v result=%+v", more, got)
	}
}

func TestWSLSpecRequiresExplicitV4ProtocolVersion(t *testing.T) {
	meta, manager, _, _, _ := legacyWSLFixture(t)
	manager.wsl = &wslExecutionConfig{
		Distribution: meta.WSLDistribution, StateRoot: meta.WSLStateRoot,
		WorkspaceRootLinux: meta.WSLWorkspaceRoot, WorkspaceID: meta.WSLWorkspaceID,
		StateDirLinux: meta.WSLStateDirLinux, WindowsRoot: meta.WSLWindowsRoot,
		WindowsState: meta.WSLWindowsState, AuthorityIdentity: meta.WSLAuthorityIdentity,
	}
	if _, err := manager.wslSpec(meta); err == nil {
		t.Fatal("legacy v3 job was routed into the v4 guest execution directory")
	}
	legacy, err := manager.wslLegacySpec(meta)
	if err != nil || legacy.ProtocolVersion != wslReceiptVersionLegacy {
		t.Fatalf("legacy v3 compatibility spec failed: spec=%+v err=%v", legacy, err)
	}
	meta.WSLProtocolVersion = wslReceiptVersion
	spec, err := wslSpecFromMeta(meta)
	if err != nil {
		t.Fatal(err)
	}
	meta.WSLFingerprint, err = wslhost.ExecutionFingerprint(spec, meta.WSLAuthorityIdentity)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.wslSpec(meta); err != nil {
		t.Fatalf("v4 job rejected: %v", err)
	}
}

func TestCancelWSLReturnsExistingLegacyTerminalWithoutGuest(t *testing.T) {
	meta, manager, dir, _, _ := legacyWSLFixture(t)
	got, err := manager.cancelWSL(meta, dir)
	if err != nil {
		t.Fatal(err)
	}
	if got.JobID != meta.ID || got.State != remoteconnector.JobExited {
		t.Fatalf("unexpected legacy cancellation result: %+v", got)
	}
}
