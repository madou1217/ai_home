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

func pollWatchResult(t *testing.T, watch *Watch, cursor p.MountWatchResult) p.MountWatchResult {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
		result, err := watch.Poll(ctx, p.MountWatchRequest{Generation: cursor.Generation, After: cursor.Sequence, WaitMS: 500})
		cancel()
		if err != nil {
			t.Fatalf("poll watch: %v", err)
		}
		if result.Reset && result.ResetReason == "watch_unhealthy" {
			// Rebuild first invalidates the old source, then publishes the
			// completed reset. Do not mistake the in-progress fence for the
			// final topology-reset receipt.
			cursor = result
			continue
		}
		if result.Reset || len(result.Events) > 0 {
			if err := p.ValidateMountWatchResult(p.MountWatchRequest{Generation: cursor.Generation, After: cursor.Sequence}, result); err != nil {
				t.Fatalf("invalid watch result: %v; result=%+v", err, result)
			}
			return result
		}
		cursor = result
	}
	t.Fatal("timed out waiting for native watch result")
	return p.MountWatchResult{}
}

func TestWatchNativeMutationAndTopologyReset(t *testing.T) {
	watch, cursor := newTestWatch(t)
	root := watch.root

	file := filepath.Join(root, "note.txt")
	if err := os.WriteFile(file, []byte("first"), 0o600); err != nil {
		t.Fatal(err)
	}
	mutation := pollWatchResult(t, watch, cursor)
	if mutation.Reset {
		t.Fatalf("ordinary file creation must not reset the watch: %+v", mutation)
	}
	found := false
	for _, event := range mutation.Events {
		if event.Path == "note.txt" && (event.Kind == "create" || event.Kind == "write" || containsWatchKind(event.Kinds, "create") || containsWatchKind(event.Kinds, "write")) {
			found = true
		}
	}
	if !found {
		t.Fatalf("file creation/write was not surfaced: %+v", mutation.Events)
	}

	if err := os.Mkdir(filepath.Join(root, "nested"), 0o700); err != nil {
		t.Fatal(err)
	}
	topology := pollWatchResult(t, watch, mutation)
	if !topology.Reset || topology.ResetReason != "topology_changed" {
		t.Fatalf("directory topology change must require a rescan reset: %+v", topology)
	}

	child := filepath.Join(root, "nested", "child.txt")
	if err := os.WriteFile(child, []byte("after-rescan"), 0o600); err != nil {
		t.Fatal(err)
	}
	afterReset := pollWatchResult(t, watch, topology)
	if afterReset.Reset {
		t.Fatalf("watch should resume after topology reset: %+v", afterReset)
	}
	found = false
	for _, event := range afterReset.Events {
		if event.Path == "nested/child.txt" {
			found = true
		}
	}
	if !found {
		t.Fatalf("new directory was not watched after reset: %+v", afterReset.Events)
	}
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
