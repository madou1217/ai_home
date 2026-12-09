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
const (
	watchEventLookupTimeout = time.Second
	watchBatchLookupLimit   = 16
	watchBatchLookupBudget  = 2 * time.Second
)

type watchLookupBudget struct {
	remaining int
	deadline  time.Time
}

func nextWatchResetBackoff(consecutiveResets int) time.Duration {
	switch {
	case consecutiveResets <= 0:
		return 0
	case consecutiveResets == 1:
		return 250 * time.Millisecond
	case consecutiveResets == 2:
		return time.Second
	case consecutiveResets == 3:
		return 5 * time.Second
	default:
		return 15 * time.Second
	}
}

func isCaseInsensitiveWatchSource(source string) bool {
	return source == p.WatchSourceDarwin || source == p.WatchSourceWindows
}

func (root *node) readCache() *verifiedReadCache {
	if root == nil || root.v == nil {
		return nil
	}
	if lc, ok := root.v.client.(*leasedClient); ok {
		return lc.cache
	}
	return nil
}

func waitWatchDelay(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func isWatchRemovalEvent(event p.MountWatchEvent) bool {
	if event.Kind == "remove" || event.Kind == "rename" {
		return true
	}
	for _, kind := range event.Kinds {
		if kind == "remove" || kind == "rename" {
			return true
		}
	}
	return false
}

func (root *node) watchLoop(ctx context.Context, cursor p.MountWatchResult, status *WatchStatus) {
	reset := func() {
		status.Resets.Add(1)
		if root.v != nil && root.v.metaCache != nil {
			root.v.metaCache.InvalidateAll()
		}
		if cache := root.readCache(); cache != nil {
			cache.InvalidateAll()
		}
		invalidateTree(&root.Inode, status)
	}
	offline := false
	consecutiveResets := 0
	caseInsensitive := isCaseInsensitiveWatchSource(cursor.Source)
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
				if root.v != nil && root.v.metaCache != nil {
					root.v.metaCache.SetOnline(false)
				}
				reset()
				offline = true
			}
			if !waitWatchDelay(ctx, 500*time.Millisecond) {
				return
			}
			continue
		}
		offline = false
		if err := p.ValidateMountWatchResult(req, response); err != nil {
			status.Failures.Add(1)
			consecutiveResets++
			reset()
			cursor = p.MountWatchResult{}
			if !waitWatchDelay(ctx, nextWatchResetBackoff(consecutiveResets)) {
				return
			}
			continue
		}
		if response.Source != "" {
			caseInsensitive = isCaseInsensitiveWatchSource(response.Source)
			if root.v != nil && root.v.metaCache != nil {
				root.v.metaCache.SetCaseInsensitive(caseInsensitive)
			}
		}
		if response.Reset {
			consecutiveResets++
			reset()
		} else {
			consecutiveResets = 0
			deleteCount := 0
			for _, event := range response.Events {
				if isWatchRemovalEvent(event) {
					deleteCount++
				}
			}
			budget := watchLookupBudget{
				remaining: watchBatchLookupLimit,
				deadline:  time.Now().Add(watchBatchLookupBudget),
			}
			// Bulk delete bursts skip synchronous per-file lookup RPCs and
			// fall back directly to NotifyEntry/NotifyContent so watchLoop
			// keeps draining ahead of the 2048-event ring.
			if deleteCount > watchBatchLookupLimit {
				budget.remaining = 0
			}
			for _, event := range response.Events {
				status.Events.Add(1)
				if !root.invalidateEventWithOptions(ctx, event, status, caseInsensitive, &budget) {
					reset()
					break
				}
			}
		}
		cursor = response
		if root.v != nil && root.v.metaCache != nil {
			root.v.metaCache.SetOnline(true)
		}
		if response.Reset && len(response.Events) == 0 {
			if !waitWatchDelay(ctx, nextWatchResetBackoff(consecutiveResets)) {
				return
			}
		}
	}
}

func lookupWatchChild(parent *fs.Inode, name string, caseInsensitive bool) (string, *fs.Inode) {
	if child := parent.GetChild(name); child != nil {
		return name, child
	}
	if !caseInsensitive {
		return name, nil
	}
	for childName, child := range parent.Children() {
		if strings.EqualFold(childName, name) {
			return childName, child
		}
	}
	return name, nil
}

func (root *node) invalidateEvent(ctx context.Context, event p.MountWatchEvent, status *WatchStatus) bool {
	budget := watchLookupBudget{remaining: 1, deadline: time.Now().Add(watchEventLookupTimeout)}
	return root.invalidateEventWithOptions(ctx, event, status, false, &budget)
}

func (root *node) invalidateEventWithOptions(ctx context.Context, event p.MountWatchEvent, status *WatchStatus, caseInsensitive bool, budget *watchLookupBudget) bool {
	eventPath := strings.TrimPrefix(strings.ReplaceAll(event.Path, "\\", "/"), "./")
	if eventPath == "" || eventPath == "." {
		return false
	}
	if root.v != nil && root.v.metaCache != nil {
		root.v.metaCache.InvalidatePath(eventPath, caseInsensitive)
	}
	if cache := root.readCache(); cache != nil {
		cache.InvalidatePath(eventPath)
	}
	parts := strings.Split(eventPath, "/")
	parent := &root.Inode
	for i, name := range parts {
		if !validName(name) {
			return false
		}
		if i == len(parts)-1 {
			matchedName, child := lookupWatchChild(parent, name, caseInsensitive)
			removed := isWatchRemovalEvent(event)
			dirStillExists := false
			if removed && child != nil && budget != nil && budget.remaining > 0 {
				remainingBudget := time.Until(budget.deadline)
				if remainingBudget > 0 {
					budget.remaining--
					lookupTimeout := min(watchEventLookupTimeout, remainingBudget)
					lookupCtx, cancel := context.WithTimeout(ctx, lookupTimeout)
					// FUSE_NOTIFY_DELETE can deliver a kernel deletion event
					// when its child node ID still matches the cached dentry.
					// Do not synthesize one for a pathname already recreated.
					var md p.MountMetadata
					errno := root.v.call(lookupCtx, p.OperationMountLookup, p.MountPathRequest{Path: eventPath}, &md)
					cancel()
					if errno == 0 && md.Kind == "directory" {
						if cn, ok := child.Operations().(*node); !ok || md.Identity == cn.identity {
							dirStillExists = true
						}
					}
					if errno == syscall.ENOENT && parent.GetChild(matchedName) == child {
						if parent.NotifyDelete(matchedName, child) == 0 {
							status.DeleteNotifications.Add(1)
							status.Invalidations.Add(1)
							if matchedName != name {
								if parent.NotifyEntry(name) == 0 {
									status.Invalidations.Add(1)
								}
							}
							return true
						}
					}
				}
			}
			// Never send FUSE_NOTIFY_INVAL_ENTRY for a live existing directory
			// dentry: Linux d_invalidate unhashes the dentry and causes getcwd()
			// to fail with ENOENT for processes whose cwd is inside it (e.g. git).
			// With zero EntryTimeout, lookups already revalidate on demand.
			liveDirChild := child != nil && child.Mode()&syscall.S_IFDIR != 0 && (!removed || dirStillExists)
			if !liveDirChild {
				if parent.NotifyEntry(matchedName) == 0 {
					status.Invalidations.Add(1)
				}
				if matchedName != name {
					if parent.NotifyEntry(name) == 0 {
						status.Invalidations.Add(1)
					}
				}
			}
			if child != nil {
				if child.NotifyContent(0, 0) == 0 {
					status.Invalidations.Add(1)
				}
			}
			if caseInsensitive {
				for childName, other := range parent.Children() {
					if childName == matchedName || !strings.EqualFold(childName, name) {
						continue
					}
					otherLiveDir := other != nil && other.Mode()&syscall.S_IFDIR != 0 && !removed
					if !otherLiveDir {
						if parent.NotifyEntry(childName) == 0 {
							status.Invalidations.Add(1)
						}
					}
					if other != nil && other.NotifyContent(0, 0) == 0 {
						status.Invalidations.Add(1)
					}
				}
			}
			return true
		}
		_, nextParent := lookupWatchChild(parent, name, caseInsensitive)
		if nextParent == nil {
			return true
		}
		parent = nextParent
	}
	return true
}
func invalidateTree(root *fs.Inode, status *WatchStatus) {
	if root != nil {
		if n, ok := root.Operations().(*node); ok {
			if n.v != nil && n.v.metaCache != nil {
				n.v.metaCache.InvalidateAll()
			}
			if cache := n.readCache(); cache != nil {
				cache.InvalidateAll()
			}
		}
	}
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
			// Preserve live directory dentries on watch reset so active
			// processes with cwd inside subdirectories do not fail getcwd()
			// with ENOENT; EntryTimeout=0 still revalidates lookups on demand.
			if child == nil || child.Mode()&syscall.S_IFDIR == 0 {
				if n.NotifyEntry(name) == 0 {
					status.Invalidations.Add(1)
				}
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
