package workspaceconnector

import (
	"os"
	"path/filepath"
	"sync"
	"testing"

	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

func runnerAdmissionFixture(t *testing.T) (jobMeta, string) {
	t.Helper()
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	meta := jobMeta{ID: "job-0123456789abcdef0123456789abcdef", Executable: "echo", Cwd: root, CreatedAt: 1}
	manager := &jobManager{stateDir: root}
	dir, err := manager.publishJobSpool(meta)
	if err != nil {
		t.Fatal(err)
	}
	return meta, dir
}

func TestRunnerAdmissionCancellationWinsAndRecoversReceipt(t *testing.T) {
	meta, dir := runnerAdmissionFixture(t)
	if ok, err := fenceUnclaimedRunner(meta, dir, true); !ok || err != nil {
		t.Fatalf("fence=%v err=%v", ok, err)
	}
	if err := claimStructuredRunner(dir); err == nil {
		t.Fatal("delayed runner obtained cancelled claim")
	}
	// Simulate cancellation process death after claim, before status publish.
	if _, err := os.Lstat(filepath.Join(dir, "status.json")); !os.IsNotExist(err) {
		t.Fatalf("unexpected terminal file: %v", err)
	}
	manager := &jobManager{stateDir: filepath.Dir(dir)}
	got, _, err := manager.snapshot(meta, dir, p.WatchJobRequest{JobID: meta.ID})
	if err != nil || got.State != p.JobInterrupted || got.ExitCode != -1 || got.EndedAt < got.StartedAt {
		t.Fatalf("snapshot=%+v err=%v", got, err)
	}
	before, _ := readJSONStatus(filepath.Join(dir, "status.json"))
	if ok, err := recoverNativeNoLaunch(meta, dir, false); !ok || err != nil {
		t.Fatalf("recovery=%v err=%v", ok, err)
	}
	after, _ := readJSONStatus(filepath.Join(dir, "status.json"))
	if before != after {
		t.Fatal("retry changed terminal receipt")
	}
	if got := manager.running(); got != 0 {
		t.Fatalf("cancelled job occupies %d slots", got)
	}
}

func TestRunnerAdmissionExistingRunnerCannotBeFenced(t *testing.T) {
	meta, dir := runnerAdmissionFixture(t)
	if err := claimStructuredRunner(dir); err != nil {
		t.Fatal(err)
	}
	if ok, err := recoverNativeNoLaunch(meta, dir, true); ok || err != nil {
		t.Fatalf("existing runner fenced=%v err=%v", ok, err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "status.json")); !os.IsNotExist(err) {
		t.Fatal("fabricated terminal receipt")
	}
}

func TestRunnerAdmissionRaceHasSingleWinner(t *testing.T) {
	meta, dir := runnerAdmissionFixture(t)
	start := make(chan struct{})
	var wg sync.WaitGroup
	var runnerErr, fenceErr error
	var fenced bool
	wg.Add(2)
	go func() { defer wg.Done(); <-start; runnerErr = claimStructuredRunner(dir) }()
	go func() { defer wg.Done(); <-start; fenced, fenceErr = fenceUnclaimedRunner(meta, dir, true) }()
	close(start)
	wg.Wait()
	if fenceErr != nil {
		t.Fatal(fenceErr)
	}
	if (runnerErr == nil) == fenced {
		t.Fatalf("nonexclusive admission: runner=%v fenced=%v", runnerErr, fenced)
	}
}

func TestRunnerAdmissionRejectsContradictoryOutput(t *testing.T) {
	meta, dir := runnerAdmissionFixture(t)
	if ok, err := fenceUnclaimedRunner(meta, dir, true); !ok || err != nil {
		t.Fatalf("fence=%v err=%v", ok, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "stdout.log"), []byte("unexpected"), 0600); err != nil {
		t.Fatal(err)
	}
	if ok, err := recoverNativeNoLaunch(meta, dir, false); ok || err == nil {
		t.Fatalf("conflicting output accepted: %v %v", ok, err)
	}
}
