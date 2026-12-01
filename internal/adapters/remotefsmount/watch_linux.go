//go:build linux

package remotefsmount

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

// WatchStatus is diagnostic evidence of cursor recovery and attempted kernel
// invalidation. Only identity-matched deletion has an explicit Linux
// kernel notification contract; the remaining remote events use invalidation.
type WatchStatus struct {
	VerifiedReadHits         atomic.Uint64
	VerifiedReadMisses       atomic.Uint64
	VerifiedReadBytesAvoided atomic.Uint64
	VerifiedReadFailures     atomic.Uint64
	LookupRPCs               atomic.Uint64
	LookupBatches            atomic.Uint64
	LookupBatchItems         atomic.Uint64
	LookupCoalesced          atomic.Uint64
	LookupBatchFailures      atomic.Uint64
	Events                   atomic.Uint64
	Resets                   atomic.Uint64
	Invalidations            atomic.Uint64
	DeleteNotifications      atomic.Uint64
	Failures                 atomic.Uint64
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
	return mount(ctx, client, writer, workspace, mountpoint, status, false, false)
}
func (root *node) watchLoop(ctx context.Context, cursor p.MountWatchResult, status *WatchStatus) {
	reset := func() {
		status.Resets.Add(1)
		invalidateTree(&root.Inode, status)
	}
	offline := false
	for ctx.Err() == nil {
		req := p.MountWatchRequest{Generation: cursor.Generation, After: cursor.Sequence, WaitMS: 1000}
		var response p.MountWatchResult
		err := root.v.client.MountRead(ctx, root.v.workspace, p.OperationMountWatch, req, &response)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			status.Failures.Add(1)
			// Invalidate caches once on transport loss, but preserve the last
			// acknowledged cursor. The surviving authority watch can replay
			// events when this same connector reconnects.
			if !offline {
				reset()
				offline = true
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(500 * time.Millisecond):
			}
			continue
		}
		offline = false
		if err := p.ValidateMountWatchResult(req, response); err != nil {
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
		if response.Reset {
			reset()
		} else {
			for _, event := range response.Events {
				status.Events.Add(1)
				if !root.invalidateEvent(ctx, event, status) {
					reset()
					break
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
func (root *node) invalidateEvent(ctx context.Context, event p.MountWatchEvent, status *WatchStatus) bool {
	path := event.Path
	if path == "" || path == "." {
		return false
	}
	parts := strings.Split(path, "/")
	parent := &root.Inode
	for i, name := range parts {
		if !validName(name) {
			return false
		}
		if i == len(parts)-1 {
			child := parent.GetChild(name)
			removed := event.Kind == "remove" || event.Kind == "rename"
			for _, kind := range event.Kinds {
				removed = removed || kind == "remove" || kind == "rename"
			}
			if removed && child != nil {
				// FUSE_NOTIFY_DELETE can deliver a kernel deletion event
				// when its child node ID still matches the cached dentry.
				// Do not synthesize one for a pathname already recreated.
				var md p.MountMetadata
				errno := root.v.call(ctx, p.OperationMountLookup, p.MountPathRequest{Path: path}, &md)
				if errno == syscall.ENOENT && parent.GetChild(name) == child {
					if parent.NotifyDelete(name, child) == 0 {
						status.DeleteNotifications.Add(1)
						status.Invalidations.Add(1)
						return true
					}
				}
			}
			if parent.NotifyEntry(name) == 0 {
				status.Invalidations.Add(1)
			}
			if child != nil {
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
	return mount(ctx, client, client, workspace, mountpoint, status, true, false)
}
