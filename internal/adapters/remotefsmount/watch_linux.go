//go:build linux

package remotefsmount

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"time"

	"github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

// WatchStatus is diagnostic evidence of cursor recovery and attempted kernel
// invalidation. A kernel notification is not an inotify event.
type WatchStatus struct {
	Events        atomic.Uint64
	Resets        atomic.Uint64
	Invalidations atomic.Uint64
	Failures      atomic.Uint64
}

// ExperimentalWatched mounts with explicit watch negotiation and optional
// experimental write access. It retains zero TTL and direct I/O until cache
// correctness and native consumer behavior are independently validated.
func MountExperimentalWatched(ctx context.Context, client Client, writer WriteClient, workspace, mountpoint string, status *WatchStatus) (*fuse.Server, error) {
	if status == nil {
		return nil, errors.New("watch status required")
	}
	if writer != nil {
		var ready struct{ Ready bool }
		if err := writer.MountWrite(ctx, workspace, p.OperationMountWriteStatus, struct{}{}, &ready); err != nil {
			return nil, err
		}
		if !ready.Ready {
			return nil, errors.New("experimental write plane not ready")
		}
	}
	return mount(ctx, client, writer, workspace, mountpoint, status, false)
}
func (root *node) watchLoop(ctx context.Context, cursor p.MountWatchResult, status *WatchStatus) {
	reset := func() {
		status.Resets.Add(1)
		invalidateTree(&root.Inode, status)
	}
	for ctx.Err() == nil {
		req := p.MountWatchRequest{Generation: cursor.Generation, After: cursor.Sequence, WaitMS: 1000}
		var response p.MountWatchResult
		err := root.v.client.MountRead(ctx, root.v.workspace, p.OperationMountWatch, req, &response)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			status.Failures.Add(1)
			reset()
			cursor = p.MountWatchResult{}
			select {
			case <-ctx.Done():
				return
			case <-time.After(500 * time.Millisecond):
			}
			continue
		}
		if response.Generation == "" {
			status.Failures.Add(1)
			reset()
			cursor = p.MountWatchResult{}
			continue
		}
		if response.Reset || response.Generation != cursor.Generation || response.Sequence < cursor.Sequence {
			reset()
		} else {
			next := cursor.Sequence
			valid := true
			for _, event := range response.Events {
				if event.Sequence != next+1 {
					valid = false
					break
				}
				next = event.Sequence
			}
			if next != response.Sequence {
				valid = false
			}
			if !valid {
				status.Failures.Add(1)
				reset()
			} else {
				for _, event := range response.Events {
					status.Events.Add(1)
					if !invalidatePath(&root.Inode, event.Path, status) {
						reset()
					}
				}
			}
		}
		cursor = response
		if response.Reset && len(response.Events) == 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(100 * time.Millisecond):
			}
		}
	}
}
func invalidatePath(root *fs.Inode, path string, status *WatchStatus) bool {
	if path == "" || path == "." {
		return false
	}
	parts := strings.Split(path, "/")
	parent := root
	for i, name := range parts {
		if !validName(name) {
			return false
		}
		if i == len(parts)-1 {
			if parent.NotifyEntry(name) == 0 {
				status.Invalidations.Add(1)
			}
			if child := parent.GetChild(name); child != nil {
				if child.NotifyContent(0, 0) == 0 {
					status.Invalidations.Add(1)
				}
			}
			return true
		}
		parent = parent.GetChild(name)
		if parent == nil {
			return true
		}
	}
	return true
}
func invalidateTree(root *fs.Inode, status *WatchStatus) {
	// All cached nodes reachable from root. With zero TTL and direct I/O,
	// an orphaned handle is independently validated by its authority.
	stack := []*fs.Inode{root}
	seen := make(map[*fs.Inode]bool)
	for len(stack) > 0 {
		i := len(stack) - 1
		n := stack[i]
		stack = stack[:i]
		if seen[n] {
			continue
		}
		seen[n] = true
		if n.NotifyContent(0, 0) == 0 {
			status.Invalidations.Add(1)
		}
		for name, child := range n.Children() {
			if n.NotifyEntry(name) == 0 {
				status.Invalidations.Add(1)
			}
			stack = append(stack, child)
		}
	}
}

// MountExperimentalRecovering enables version-checked descriptor rebinding.
// A mutation with uncertain outcome still poisons the mount; no stale bytes
// or write requests are replayed after an ambiguous transport failure.
func MountExperimentalRecovering(ctx context.Context, client WriteClient, workspace, mountpoint string, status *WatchStatus) (*fuse.Server, error) {
	if client == nil || status == nil {
		return nil, errors.New("write client and watch status required")
	}
	var ready struct{ Ready bool }
	if err := client.MountWrite(ctx, workspace, p.OperationMountWriteStatus, struct{}{}, &ready); err != nil {
		return nil, err
	}
	if !ready.Ready {
		return nil, errors.New("experimental write plane not ready")
	}
	return mount(ctx, client, client, workspace, mountpoint, status, true)
}
