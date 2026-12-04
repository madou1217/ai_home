//go:build linux

package remotefsmount

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"testing"

	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

type fuseRoundTripClient struct {
	root  p.MountMetadata
	file  p.MountMetadata
	mu    sync.Mutex
	calls []string
}

func (c *fuseRoundTripClient) MountRead(_ context.Context, _ string, op string, in, out any) error {
	c.mu.Lock()
	c.calls = append(c.calls, op)
	c.mu.Unlock()
	switch op {
	case p.OperationMountLookup:
		req := in.(p.MountPathRequest)
		if req.Path == "." {
			*out.(*p.MountMetadata) = c.root
			return nil
		}
		if req.Path == "hello.txt" {
			*out.(*p.MountMetadata) = c.file
			return nil
		}
		return &p.ProtocolError{Code: p.CodePathNotFound}
	case p.OperationMountList:
		*out.(*p.MountListResult) = p.MountListResult{
			Entries: []p.MountDirEntry{{Name: "hello.txt", Kind: "file"}},
			Next:    1, EOF: true, Revision: "fuse-test-revision",
		}
		return nil
	case p.OperationMountOpen:
		*out.(*p.MountOpenResult) = p.MountOpenResult{Handle: "fuse-test-handle", Metadata: c.file}
		return nil
	case p.OperationMountRead:
		req := in.(p.MountReadRequest)
		content := []byte("hello from remote workspace\n")
		if req.Offset < 0 || req.Offset > int64(len(content)) || req.Length < 0 {
			return errors.New("invalid positional read")
		}
		start := int(req.Offset)
		end := min(start+req.Length, len(content))
		*out.(*p.RemoteFSReadResult) = p.RemoteFSReadResult{Data: append([]byte(nil), content[start:end]...), EOF: end == len(content)}
		return nil
	case p.OperationMountFstat:
		*out.(*p.MountMetadata) = c.file
		return nil
	case p.OperationMountRelease:
		return nil
	default:
		return errors.New("unexpected FUSE test operation: " + op)
	}
}

// This opt-in test crosses the kernel FUSE boundary. Ordinary CI remains
// independent of /dev/fuse; run with AIH_TEST_FUSE_MOUNT=1 on a Linux host.
func TestReadOnlyFUSEMountRoundTrip(t *testing.T) {
	if os.Getenv("AIH_TEST_FUSE_MOUNT") != "1" {
		t.Skip("set AIH_TEST_FUSE_MOUNT=1 to exercise the kernel FUSE mount")
	}
	if info, err := os.Stat("/dev/fuse"); err != nil || info.Mode()&os.ModeCharDevice == 0 {
		t.Skip("/dev/fuse is unavailable")
	}

	client := &fuseRoundTripClient{
		root: p.MountMetadata{RemoteFSMetadata: p.RemoteFSMetadata{Kind: "directory", Mode: 0755, Size: 0}, Identity: "root-identity"},
		file: p.MountMetadata{RemoteFSMetadata: p.RemoteFSMetadata{Kind: "file", Mode: 0644, Size: int64(len("hello from remote workspace\n"))}, Identity: "file-identity"},
	}
	mountpoint := t.TempDir()
	server, err := Mount(context.Background(), client, "fuse-test-workspace", mountpoint)
	if err != nil {
		t.Fatalf("mount read-only RemoteFS: %v", err)
	}
	defer func() {
		if err := server.Unmount(); err != nil {
			t.Errorf("unmount RemoteFS: %v", err)
		}
		server.Wait()
	}()

	entries, err := os.ReadDir(mountpoint)
	if err != nil {
		t.Fatalf("read directory through kernel FUSE: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != "hello.txt" {
		t.Fatalf("FUSE directory entries = %v, want [hello.txt]", entries)
	}
	dir, err := os.Open(mountpoint)
	if err != nil {
		t.Fatalf("open FUSE directory for fsync: %v", err)
	}
	if err := dir.Sync(); err != nil {
		_ = dir.Close()
		t.Fatalf("fsync directory through kernel FUSE: %v", err)
	}
	if err := dir.Close(); err != nil {
		t.Fatalf("close FUSE directory: %v", err)
	}

	got, err := os.ReadFile(filepath.Join(mountpoint, "hello.txt"))
	if err != nil {
		client.mu.Lock()
		calls := append([]string(nil), client.calls...)
		client.mu.Unlock()
		t.Fatalf("read through kernel FUSE: %v; connector calls=%v", err, calls)
	}
	if want := "hello from remote workspace\n"; string(got) != want {
		t.Fatalf("FUSE read = %q, want %q", got, want)
	}
	if err := os.WriteFile(filepath.Join(mountpoint, "hello.txt"), []byte("must not write"), 0600); !errors.Is(err, syscall.EROFS) {
		t.Fatalf("read-only FUSE write error = %v, want EROFS", err)
	}
}

type fakeFileFsyncer struct {
	calls int
	errno syscall.Errno
}

func (f *fakeFileFsyncer) Fsync(context.Context, uint32) syscall.Errno {
	f.calls++
	return f.errno
}

func TestNodeFsyncDelegatesRegularFileHandle(t *testing.T) {
	client := &fuseRoundTripClient{
		root: p.MountMetadata{RemoteFSMetadata: p.RemoteFSMetadata{Kind: "directory", Mode: 0755}, Identity: "root-identity"},
		file: p.MountMetadata{RemoteFSMetadata: p.RemoteFSMetadata{Kind: "file", Mode: 0644}, Identity: "file-identity"},
	}
	n := &node{v: &volume{client: client, workspace: "workspace"}, path: "hello.txt", identity: "file-identity"}
	h := &fakeFileFsyncer{}
	if err := n.Fsync(context.Background(), h, 0x5); err != 0 {
		t.Fatalf("file fsync = %v, want success", err)
	}
	if h.calls != 1 {
		t.Fatalf("file fsync calls = %d, want 1", h.calls)
	}
	client.mu.Lock()
	lookupCalls := len(client.calls)
	client.mu.Unlock()
	if lookupCalls != 0 {
		t.Fatalf("file fsync unexpectedly bypassed file handle and performed %d lookups", lookupCalls)
	}
	h.errno = syscall.ESTALE
	if err := n.Fsync(context.Background(), h, 0); err != syscall.ESTALE {
		t.Fatalf("file fsync error = %v, want ESTALE", err)
	}
}

func TestDirectoryFsyncRevalidatesAuthorityIdentity(t *testing.T) {
	client := &fuseRoundTripClient{
		root: p.MountMetadata{RemoteFSMetadata: p.RemoteFSMetadata{Kind: "directory", Mode: 0755}, Identity: "root-identity"},
	}
	n := &node{v: &volume{client: client, workspace: "workspace"}, path: ".", identity: "root-identity"}
	if err := n.Fsync(context.Background(), nil, 0); err != 0 {
		t.Fatalf("directory fsync = %v, want success", err)
	}
	client.root.Identity = "replacement-identity"
	if err := n.Fsync(context.Background(), nil, 0); err != syscall.ESTALE {
		t.Fatalf("replaced directory fsync = %v, want ESTALE", err)
	}
}
