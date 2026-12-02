//go:build linux

package workspaceconnector

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

func requireLinuxCgroupAdmission(t *testing.T) {
	t.Helper()
	if err := preflightLinuxRunnerCgroup(); err != nil {
		t.Skipf("no writable delegated cgroup-v2 subtree: %v", err)
	}
}

func linuxCommandFixture(t *testing.T) (jobMeta, string) {
	t.Helper()
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	meta := jobMeta{ID: newJobID(), Executable: "/bin/sh", Cwd: root, CreatedAt: time.Now().UnixMilli()}
	manager := &jobManager{stateDir: root}
	dir, err := manager.publishJobSpool(meta)
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := readJSONMeta(dir + string(os.PathSeparator) + "meta.json")
	if err != nil {
		t.Fatal(err)
	}
	if loaded.RunnerProtocolVersion != 2 || loaded.Backend != "" {
		t.Fatalf("unexpected Linux native runner metadata: %+v", loaded)
	}
	return loaded, dir
}

func waitLinuxProcessRetired(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		_, state, err := linuxStartTicks(pid)
		if errors.Is(err, os.ErrNotExist) {
			return
		}
		if err == nil && (state == 'Z' || state == 'X') {
			return
		}
		if err != nil {
			t.Fatalf("cannot verify descendant PID %d: %v", pid, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("descendant PID %d remained alive after cgroup cleanup", pid)
}

func TestLinuxCgroupCommandGatesDispatchAndKillsDescendants(t *testing.T) {
	requireLinuxCgroupAdmission(t)
	meta, dir := linuxCommandFixture(t)
	var stdout bytes.Buffer
	cmd := exec.CommandContext(context.Background(), "/bin/sh", "-c", "sleep 30 & child=$!; echo $child; cat /proc/self/cgroup; exec /bin/true")
	cmd.Stdout = &stdout
	got := runLinuxCgroupCommand(context.Background(), cmd, meta.ID, dir)
	if !got.Started || !got.Confirmed || got.ExitCode != 0 || got.Err != nil {
		t.Fatalf("completion=%+v stdout=%q", got, stdout.String())
	}
	lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	if len(lines) != 2 || !strings.Contains(lines[1], "aih-"+meta.ID+"-") {
		t.Fatalf("command was not dispatched from its assigned cgroup: %q", stdout.String())
	}
	pid, err := strconv.Atoi(strings.TrimSpace(lines[0]))
	if err != nil || pid <= 0 {
		t.Fatalf("invalid descendant PID %q: %v", stdout.String(), err)
	}
	waitLinuxProcessRetired(t, pid)
}

func TestLinuxCgroupCommandCancellationKillsDescendants(t *testing.T) {
	requireLinuxCgroupAdmission(t)
	meta, dir := linuxCommandFixture(t)
	var stdout bytes.Buffer
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", "sleep 30 & echo $!; wait")
	cmd.Stdout = &stdout
	got := runLinuxCgroupCommand(ctx, cmd, meta.ID, dir)
	if !got.Started || !got.Confirmed {
		t.Fatalf("cancellation completion=%+v stdout=%q", got, stdout.String())
	}
	pid, err := strconv.Atoi(strings.TrimSpace(stdout.String()))
	if err != nil || pid <= 0 {
		t.Fatalf("invalid descendant PID %q: %v", stdout.String(), err)
	}
	waitLinuxProcessRetired(t, pid)
}
