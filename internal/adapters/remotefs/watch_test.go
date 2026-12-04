package remotefs

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

func newTestWatch(t *testing.T) (*Watch, p.MountWatchResult) {
	t.Helper()
	if !MountSupported() {
		t.Skip("native RemoteFS authority is unsupported on this platform")
	}
	root := t.TempDir()
	watch, err := NewWatch(root)
	if err != nil {
		t.Fatalf("NewWatch: %v", err)
	}
	t.Cleanup(watch.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	initial, err := watch.Poll(ctx, p.MountWatchRequest{})
	if err != nil {
		t.Fatalf("initial watch cursor: %v", err)
	}
	if !initial.Reset || initial.Generation == "" {
		t.Fatalf("initial poll must establish a reset cursor: %+v", initial)
	}
	if err := p.ValidateMountWatchResult(p.MountWatchRequest{}, initial); err != nil {
		t.Fatalf("invalid initial cursor: %v", err)
	}
	return watch, initial
}

func pollWatchUntil(t *testing.T, watch *Watch, cursor p.MountWatchResult, match func(p.MountWatchResult) bool) p.MountWatchResult {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
		request := p.MountWatchRequest{Generation: cursor.Generation, After: cursor.Sequence, WaitMS: 500}
		result, err := watch.Poll(ctx, request)
		cancel()
		if err != nil {
			t.Fatalf("poll watch: %v", err)
		}
		if result.Reset && result.ResetReason == "watch_unhealthy" {
			// Rebuild first fences the old source, then publishes the completed
			// reset. Continue from the fence until the final reset is visible.
			cursor = result
			continue
		}
		if result.Reset || len(result.Events) > 0 {
			if err := p.ValidateMountWatchResult(request, result); err != nil {
				t.Fatalf("invalid watch result: %v; result=%+v", err, result)
			}
			if match(result) {
				return result
			}
			cursor = result
			continue
		}
		cursor = result
	}
	t.Fatal("timed out waiting for expected native watch result")
	return p.MountWatchResult{}
}

func TestWatchNativeMutationAndTopologyReset(t *testing.T) {
	watch, cursor := newTestWatch(t)
	root := watch.root

	file := filepath.Join(root, "note.txt")
	if err := os.WriteFile(file, []byte("first"), 0o600); err != nil {
		t.Fatal(err)
	}
	mutation := pollWatchUntil(t, watch, cursor, func(result p.MountWatchResult) bool {
		if result.Reset {
			t.Fatalf("ordinary file creation must not reset the watch: %+v", result)
		}
		for _, event := range result.Events {
			if event.Path == "note.txt" && (event.Kind == "create" || event.Kind == "write" || containsWatchKind(event.Kinds, "create") || containsWatchKind(event.Kinds, "write")) {
				return true
			}
		}
		return false
	})

	if err := os.Mkdir(filepath.Join(root, "nested"), 0o700); err != nil {
		t.Fatal(err)
	}
	topology := pollWatchUntil(t, watch, mutation, func(result p.MountWatchResult) bool {
		if !result.Reset {
			return false
		}
		if result.ResetReason != "topology_changed" {
			t.Fatalf("directory topology change returned unexpected reset: %+v", result)
		}
		return true
	})

	child := filepath.Join(root, "nested", "child.txt")
	if err := os.WriteFile(child, []byte("after-rescan"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = pollWatchUntil(t, watch, topology, func(result p.MountWatchResult) bool {
		if result.Reset {
			t.Fatalf("watch should resume after topology reset: %+v", result)
		}
		for _, event := range result.Events {
			if event.Path == "nested/child.txt" {
				return true
			}
		}
		return false
	})
}

func TestWatchRingOverflowRequiresRescanAndRetainsContiguousTail(t *testing.T) {
	watch, cursor := newTestWatch(t)
	mask := uint32(0)
	if runtime.GOOS == "linux" {
		mask = 0x00000002 // IN_MODIFY; native metadata is required for inotify.
	}
	for i := 0; i < watchRingLimit+1; i++ {
		watch.publish("note.txt", "write", []string{"write"}, nativeWatchEvent{
			Event: fsnotify.Event{Name: "note.txt", Op: fsnotify.Write},
			mask:  mask,
		})
	}

	reset, err := watch.Poll(context.Background(), p.MountWatchRequest{Generation: cursor.Generation, After: cursor.Sequence})
	if err != nil {
		t.Fatal(err)
	}
	if !reset.Reset || reset.ResetReason != "ring_overflow" {
		t.Fatalf("overflow must require a whole-tree rescan: %+v", reset)
	}
	if err := p.ValidateMountWatchResult(p.MountWatchRequest{Generation: cursor.Generation, After: cursor.Sequence}, reset); err != nil {
		t.Fatalf("invalid overflow reset: %v", err)
	}

	watch.mu.Lock()
	floor := watch.floor
	watch.mu.Unlock()
	tail, err := watch.Poll(context.Background(), p.MountWatchRequest{Generation: cursor.Generation, After: floor})
	if err != nil {
		t.Fatal(err)
	}
	if tail.Reset || len(tail.Events) != p.RemoteWatchMaxEvents {
		t.Fatalf("expected bounded contiguous tail after the acknowledged floor: %+v", tail)
	}
	if err := p.ValidateMountWatchResult(p.MountWatchRequest{Generation: cursor.Generation, After: floor}, tail); err != nil {
		t.Fatalf("invalid post-overflow tail: %v", err)
	}
}

func TestWatchRejectsReplacedAuthorityRoot(t *testing.T) {
	if !MountSupported() {
		t.Skip("native RemoteFS authority is unsupported on this platform")
	}
	parent := t.TempDir()
	root := filepath.Join(parent, "workspace")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	watch, err := NewWatch(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(watch.Close)
	identity, err := watchRootIdentity(watch)
	if err != nil {
		t.Fatal(err)
	}
	if err := watch.ValidateAuthority(identity); err != nil {
		t.Fatalf("original root identity should validate: %v", err)
	}
	if err := os.Rename(root, filepath.Join(parent, "old-workspace")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := watch.ValidateAuthority(identity); err == nil {
		t.Fatal("replaced path must not inherit the old watch authority")
	}
	if _, err := watch.Poll(context.Background(), p.MountWatchRequest{Generation: watch.generation}); err == nil {
		t.Fatal("poll against a replaced root must fail closed")
	}
}

func containsWatchKind(kinds []string, want string) bool {
	for _, kind := range kinds {
		if kind == want {
			return true
		}
	}
	return false
}
