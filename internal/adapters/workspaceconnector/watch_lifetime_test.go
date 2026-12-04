//go:build unix

package workspaceconnector

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

func watchTestRootIdentity(t *testing.T, root string) string {
	t.Helper()
	info, err := os.Lstat(root)
	if err != nil {
		t.Fatal(err)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		t.Fatal("test root does not expose native device/inode identity")
	}
	return fmt.Sprintf("%x:%x", stat.Dev, stat.Ino)
}

func pollWatchEvent(t *testing.T, watch watchPlane, request p.MountWatchRequest) p.MountWatchResult {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		result, err := watch.Poll(ctx, request)
		cancel()
		if err != nil {
			t.Fatalf("poll native watch: %v", err)
		}
		if err := p.ValidateMountWatchResult(request, result); err != nil {
			t.Fatalf("invalid native watch result: %v; result=%+v", err, result)
		}
		if result.Reset {
			t.Fatalf("unexpected reset while source should be continuous: %+v", result)
		}
		if len(result.Events) > 0 {
			return result
		}
		request.Generation, request.After = result.Generation, result.Sequence
	}
	t.Fatal("timed out waiting for native watch event")
	return p.MountWatchResult{}
}

func TestWatchLifetimeRetainsCursorAcrossSocketReplacement(t *testing.T) {
	root := t.TempDir()
	identity := watchTestRootIdentity(t, root)
	lifetime := &watchLifetime{}
	defer lifetime.Close()

	first, err := lifetime.bind(root, "workspace-1", identity)
	if err != nil {
		t.Fatalf("bind initial connector session: %v", err)
	}
	initial, err := first.Poll(context.Background(), p.MountWatchRequest{})
	if err != nil {
		t.Fatalf("establish initial watch generation: %v", err)
	}
	if err := p.ValidateMountWatchResult(p.MountWatchRequest{}, initial); err != nil || !initial.Reset || initial.Generation == "" {
		t.Fatalf("initial cursor must require a rescan: result=%+v err=%v", initial, err)
	}

	if err := os.WriteFile(filepath.Join(root, "before-reconnect.txt"), []byte("first"), 0600); err != nil {
		t.Fatal(err)
	}
	firstBatch := pollWatchEvent(t, first, p.MountWatchRequest{Generation: initial.Generation, After: initial.Sequence, WaitMS: 500})
	if firstBatch.Generation != initial.Generation || firstBatch.Sequence <= initial.Sequence {
		t.Fatalf("first event did not advance original cursor: initial=%+v result=%+v", initial, firstBatch)
	}

	// A socket/session close must not close the lifetime-owned native watcher.
	first.Close()
	second, err := lifetime.bind(root, "workspace-1", identity)
	if err != nil {
		t.Fatalf("rebind replacement connector session: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "after-reconnect.txt"), []byte("second"), 0600); err != nil {
		t.Fatal(err)
	}
	secondBatch := pollWatchEvent(t, second, p.MountWatchRequest{Generation: firstBatch.Generation, After: firstBatch.Sequence, WaitMS: 500})
	if secondBatch.Generation != firstBatch.Generation || secondBatch.Sequence <= firstBatch.Sequence {
		t.Fatalf("reconnect must retain generation and monotonic cursor: first=%+v second=%+v", firstBatch, secondBatch)
	}

	if _, err := lifetime.bind(root, "workspace-2", identity); err == nil {
		t.Fatal("same root must not be rebound to another workspace identity")
	}
	if _, err := lifetime.bind(root, "workspace-1", identity+":substituted"); err == nil {
		t.Fatal("watch must reject a different authority root identity")
	}
}

func TestWatchLifetimeRejectsReplacedRootAndClosedLifetime(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "workspace")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	identity := watchTestRootIdentity(t, root)
	lifetime := &watchLifetime{}
	if _, err := lifetime.bind(root, "workspace-1", identity); err != nil {
		t.Fatalf("bind native watch: %v", err)
	}
	if err := os.Rename(root, filepath.Join(parent, "old-workspace")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := lifetime.bind(root, "workspace-1", identity); err == nil {
		t.Fatal("replaced root path must not inherit the previous authority identity")
	}
	lifetime.Close()
	if _, err := lifetime.bind(root, "workspace-1", identity); err == nil {
		t.Fatal("closed watch lifetime must reject all new connector sessions")
	}
}
