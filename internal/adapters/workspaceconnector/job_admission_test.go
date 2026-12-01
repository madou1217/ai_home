package workspaceconnector

import (
	"os"
	"path/filepath"
	"testing"
)

func TestOwnedJobSpoolPublishesCompleteMetadata(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	manager := &jobManager{stateDir: root}
	meta := jobMeta{ID: "job-0123456789abcdef01", Executable: "echo", Cwd: root, CreatedAt: 1}
	dir, err := manager.publishJobSpool(meta)
	if err != nil {
		t.Fatal(err)
	}
	got, err := readJSONMeta(filepath.Join(dir, "meta.json"))
	if err != nil || got.ID != meta.ID || got.Executable != meta.Executable {
		t.Fatalf("metadata=%+v err=%v", got, err)
	}
	if _, err = os.Stat(filepath.Join(dir, "heartbeat")); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Lstat(stagedJobDir(root, meta.ID)); !os.IsNotExist(err) {
		t.Fatalf("stage still exists: %v", err)
	}
	if _, err = manager.publishJobSpool(meta); err == nil {
		t.Fatal("duplicate publication admitted")
	}
	if ok, _ := manager.stagedJobNeverPublished(meta.ID); ok {
		t.Fatal("published job declared never dispatched")
	}
}

func TestIncompleteOwnedJobStageIsPositiveNoLaunchEvidence(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	manager := &jobManager{stateDir: root}
	id := "job-0123456789abcdef0123456789abcdef"
	if ok, _ := manager.stagedJobNeverPublished(id); ok {
		t.Fatal("absence alone accepted")
	}
	stage := stagedJobDir(root, id)
	if err := os.Mkdir(stage, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stage, "meta.json"), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if ok, err := manager.stagedJobNeverPublished(id); !ok || err != nil {
		t.Fatalf("partial stage rejected: %v", err)
	}
	if count := manager.running(); count != 0 {
		t.Fatalf("staging directory counted as live job: %d", count)
	}
	if err := os.Mkdir(filepath.Join(root, id), 0700); err != nil {
		t.Fatal(err)
	}
	if ok, _ := manager.stagedJobNeverPublished(id); ok {
		t.Fatal("contradictory final directory ignored")
	}
	if err := os.Remove(filepath.Join(root, id)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stage, "runner.claim"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if ok, _ := manager.stagedJobNeverPublished(id); ok {
		t.Fatal("contradictory runner claim ignored")
	}
}
