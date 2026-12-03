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
