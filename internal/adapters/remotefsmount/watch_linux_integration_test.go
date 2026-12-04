//go:build linux

package remotefsmount

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"testing"
	"time"

	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

// watchedFUSEClient is a deterministic remote authority. The test still crosses
// the real Linux FUSE kernel boundary; only the remote transport is simulated.
type watchedFUSEClient struct {
	mu             sync.Mutex
	files          map[string][]byte
	handles        map[string]string
	events         chan p.MountWatchResult
	watchStarted   chan struct{}
	watchStartOnce sync.Once
}

func newWatchedFUSEClient() *watchedFUSEClient {
	return &watchedFUSEClient{
		files:        map[string][]byte{"hello.txt": []byte("before watch event\n")},
		handles:      make(map[string]string),
		events:       make(chan p.MountWatchResult, 8),
		watchStarted: make(chan struct{}),
	}
}

func (c *watchedFUSEClient) put(name string, data []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.files[name] = append([]byte(nil), data...)
}

func (c *watchedFUSEClient) remove(name string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.files, name)
}

func (c *watchedFUSEClient) metadata(name string, data []byte) p.MountMetadata {
	return p.MountMetadata{
		RemoteFSMetadata: p.RemoteFSMetadata{Kind: "file", Mode: 0644, Size: int64(len(data)), ModifiedNS: time.Now().UnixNano()},
		Identity:         "file-identity:" + name,
	}
}

func (c *watchedFUSEClient) MountRead(ctx context.Context, _ string, op string, in, out any) error {
	switch op {
	case p.OperationMountWatch:
		req := in.(p.MountWatchRequest)
		if req.Generation == "" {
			*out.(*p.MountWatchResult) = p.MountWatchResult{Source: p.WatchSourceDarwin, Generation: "fuse-watch-generation", Reset: true, ResetReason: "generation_changed"}
			return nil
		}
		c.watchStartOnce.Do(func() { close(c.watchStarted) })
		select {
		case <-ctx.Done():
			return ctx.Err()
		case result := <-c.events:
			*out.(*p.MountWatchResult) = result
			return nil
		}
	case p.OperationMountLookup:
		req := in.(p.MountPathRequest)
		if req.Path == "." {
			*out.(*p.MountMetadata) = p.MountMetadata{RemoteFSMetadata: p.RemoteFSMetadata{Kind: "directory", Mode: 0755, Size: 0}, Identity: "root-identity"}
			return nil
		}
		c.mu.Lock()
		data, ok := c.files[req.Path]
		data = append([]byte(nil), data...)
		c.mu.Unlock()
		if !ok {
			return &p.ProtocolError{Code: p.CodePathNotFound}
		}
		*out.(*p.MountMetadata) = c.metadata(req.Path, data)
		return nil
	case p.OperationMountList:
		c.mu.Lock()
		names := make([]string, 0, len(c.files))
		for name := range c.files {
			names = append(names, name)
		}
		c.mu.Unlock()
		sort.Strings(names)
		entries := make([]p.MountDirEntry, 0, len(names))
		for _, name := range names {
			entries = append(entries, p.MountDirEntry{Name: name, Kind: "file"})
		}
		*out.(*p.MountListResult) = p.MountListResult{Entries: entries, Next: len(entries), EOF: true, Revision: "fuse-watch-revision"}
		return nil
	case p.OperationMountOpen:
		req := in.(p.MountPathRequest)
		c.mu.Lock()
		data, ok := c.files[req.Path]
		data = append([]byte(nil), data...)
		if ok {
			handle := "fuse-watch-handle:" + req.Path
			c.handles[handle] = req.Path
			c.mu.Unlock()
			*out.(*p.MountOpenResult) = p.MountOpenResult{Handle: handle, Metadata: c.metadata(req.Path, data)}
			return nil
		}
		c.mu.Unlock()
		return &p.ProtocolError{Code: p.CodePathNotFound}
	case p.OperationMountRead:
		req := in.(p.MountReadRequest)
		c.mu.Lock()
		name, handleOK := c.handles[req.Handle]
		data, fileOK := c.files[name]
		data = append([]byte(nil), data...)
		c.mu.Unlock()
		if !handleOK || !fileOK {
			return &p.ProtocolError{Code: p.CodePathNotFound}
		}
		if req.Offset < 0 || req.Offset > int64(len(data)) || req.Length < 0 {
			return errors.New("invalid FUSE positional read")
		}
		start := int(req.Offset)
		end := min(start+req.Length, len(data))
		*out.(*p.RemoteFSReadResult) = p.RemoteFSReadResult{Data: append([]byte(nil), data[start:end]...), EOF: end == len(data)}
		return nil
	case p.OperationMountFstat:
		req := in.(p.MountHandleRequest)
		c.mu.Lock()
		name, handleOK := c.handles[req.Handle]
		data, fileOK := c.files[name]
		data = append([]byte(nil), data...)
		c.mu.Unlock()
		if !handleOK || !fileOK {
			return &p.ProtocolError{Code: p.CodePathNotFound}
		}
		*out.(*p.MountMetadata) = c.metadata(name, data)
		return nil
	case p.OperationMountRelease:
		return nil
	default:
		return fmt.Errorf("unexpected FUSE operation: %s", op)
	}
}

func waitForWatchStatus(t *testing.T, timeout time.Duration, status *WatchStatus, ready func() bool, description string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if ready() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s (events=%d invalidations=%d deleteNotifications=%d failures=%d resets=%d)", description, status.Events.Load(), status.Invalidations.Load(), status.DeleteNotifications.Load(), status.Failures.Load(), status.Resets.Load())
}

// This opt-in test verifies actual kernel notification delivery, not just the
// in-memory Watch cursor. Ordinary CI does not require /dev/fuse.
func TestWatchedFUSEKernelInvalidationRoundTrip(t *testing.T) {
	if os.Getenv("AIH_TEST_FUSE_MOUNT") != "1" {
		t.Skip("set AIH_TEST_FUSE_MOUNT=1 to exercise kernel FUSE watch notifications")
	}
	if info, err := os.Stat("/dev/fuse"); err != nil || info.Mode()&os.ModeCharDevice == 0 {
		t.Skip("/dev/fuse is unavailable")
	}

	client := newWatchedFUSEClient()
	status := &WatchStatus{}
	mountpoint := t.TempDir()
	server, err := MountExperimentalWatched(context.Background(), client, nil, "watch-test-workspace", mountpoint, status)
	if err != nil {
		t.Fatalf("mount watched RemoteFS: %v", err)
	}
	defer func() {
		if err := server.Unmount(); err != nil {
			t.Errorf("unmount watched RemoteFS: %v", err)
		}
		server.Wait()
	}()

	// Populate a real kernel dentry and read the original remote contents.
	got, err := os.ReadFile(filepath.Join(mountpoint, "hello.txt"))
	if err != nil {
		t.Fatalf("initial FUSE read: %v", err)
	}
	if string(got) != "before watch event\n" {
		t.Fatalf("initial contents = %q", got)
	}
	select {
	case <-client.watchStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("watch loop did not start polling")
	}

	// Existing file content mutation: the remote watch event must trigger a
	// successful kernel content/entry invalidation for the cached inode.
	before := status.Invalidations.Load()
	client.put("hello.txt", []byte("after watch event\n"))
	client.events <- p.MountWatchResult{Source: p.WatchSourceDarwin, Generation: "fuse-watch-generation", Sequence: 1, Events: []p.MountWatchEvent{{Sequence: 1, Path: "hello.txt", Kind: "write", Kinds: []string{"write"}}}}
	waitForWatchStatus(t, 3*time.Second, status, func() bool { return status.Events.Load() >= 1 && status.Invalidations.Load() > before }, "kernel content invalidation")
	got, err = os.ReadFile(filepath.Join(mountpoint, "hello.txt"))
	if err != nil {
		t.Fatalf("read after remote content invalidation: %v", err)
	}
	if string(got) != "after watch event\n" {
		t.Fatalf("contents after remote write = %q", got)
	}

	// Create: notify the kernel that a previously absent directory entry exists.
	// Prime the negative dentry before the remote create so the invalidation
	// exercises an actual cached absence rather than a path never looked up.
	if _, err := os.Stat(filepath.Join(mountpoint, "created.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("pre-create stat error = %v, want not-exist", err)
	}
	before = status.Invalidations.Load()
	client.put("created.txt", []byte("created remotely\n"))
	client.events <- p.MountWatchResult{Source: p.WatchSourceDarwin, Generation: "fuse-watch-generation", Sequence: 2, Events: []p.MountWatchEvent{{Sequence: 2, Path: "created.txt", Kind: "create", Kinds: []string{"create"}}}}
	waitForWatchStatus(t, 3*time.Second, status, func() bool { return status.Events.Load() >= 2 && status.Invalidations.Load() > before }, "kernel entry invalidation for create")
	got, err = os.ReadFile(filepath.Join(mountpoint, "created.txt"))
	if err != nil {
		t.Fatalf("read remotely created file: %v", err)
	}
	if string(got) != "created remotely\n" {
		t.Fatalf("created file contents = %q", got)
	}

	// Delete: populate the child inode, remove it at the authority, then verify
	// FUSE_NOTIFY_DELETE is accepted by the kernel for that exact cached inode.
	before = status.DeleteNotifications.Load()
	client.remove("created.txt")
	client.events <- p.MountWatchResult{Source: p.WatchSourceDarwin, Generation: "fuse-watch-generation", Sequence: 3, Events: []p.MountWatchEvent{{Sequence: 3, Path: "created.txt", Kind: "remove", Kinds: []string{"remove"}}}}
	waitForWatchStatus(t, 3*time.Second, status, func() bool { return status.Events.Load() >= 3 && status.DeleteNotifications.Load() > before }, "kernel delete notification")
	if _, err := os.Stat(filepath.Join(mountpoint, "created.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("deleted remote file stat error = %v, want not-exist", err)
	}

	if status.Failures.Load() != 0 {
		t.Fatalf("watch loop reported %d failures", status.Failures.Load())
	}
}
