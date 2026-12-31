package pluginhost

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"

	"github.com/madou1217/ai_home/internal/pluginerr"
)

// Four original reads globally, including late or UNKNOWN reads. No arbitrary
// path, polling watcher, last-good credential cache, or unbounded retry queue.
var processBridgeEntryReads = struct {
	sync.Mutex
	owners [4]*processBridgeEntryRead
}{}

type processBridgeEntryRead struct {
	admission     *processBridgeAdmission
	admitted      func() bool // Exact published service identity; called without locks.
	ctx           context.Context
	done          chan struct{}
	slot          int
	roots         [3]*os.Root // Original home -> run -> proxy directory handles.
	rootDone      [3]bool
	file          *os.File
	fileDone      bool
	directory     *os.File
	directoryDone bool
	rawFD         int
	rawDone       bool
	body          [processBridgeManagedEntryLimit + 1]byte
	used          int
	upstream      processBridgeUpstream
	err           error
	closeErr      error // Original Close errors remain private and reachable.
}

func beginProcessBridgeEntryRead(ctx context.Context, admission *processBridgeAdmission, admitted func() bool) (*processBridgeEntryRead, error) {
	if !processBridgeEntryReadSupported() {
		return nil, pluginerr.New("plugin_proxy_bridge_platform_unavailable", "本平台尚未接通受管入口安全读取")
	}
	if ctx == nil || ctx.Err() != nil || admission == nil || admitted == nil ||
		!admission.ceiling.AllowsManagedRef("proxy.serve.current") || admission.config.upstreamRef != "proxy.serve.current" ||
		!filepath.IsAbs(admission.artifact.home) || !admitted() {
		return nil, brokerError("plugin_host_parent_expired")
	}
	processBridgeEntryReads.Lock()
	slot := -1
	for i, original := range processBridgeEntryReads.owners {
		if original == nil {
			slot = i
			break
		}
	}
	if slot < 0 {
		processBridgeEntryReads.Unlock()
		return nil, brokerError("plugin_host_broker_busy")
	}
	// Allocate only after reserving one finite original read owner.
	a := &processBridgeEntryRead{ctx: ctx, admission: admission, admitted: admitted, done: make(chan struct{}), slot: slot, rawFD: -1}
	processBridgeEntryReads.owners[slot] = a
	processBridgeEntryReads.Unlock()
	go a.run()
	return a, nil
}

// Wait is a bounded observation, not a new read or a substitute Close. A late
// native operation keeps its same global owner, descriptors and original done.
func (a *processBridgeEntryRead) wait(ctx context.Context) (processBridgeUpstream, error) {
	select {
	case <-a.done:
		if a.closeErr != nil {
			return processBridgeUpstream{}, brokerError("plugin_host_broker_retirement_unknown")
		}
		return a.upstream, a.err
	case <-ctx.Done():
		return processBridgeUpstream{}, brokerError("plugin_host_broker_retirement_unknown")
	}
}

func (a *processBridgeEntryRead) collected() bool {
	return channelDone(a.done) && a.closeErr == nil
}

func (a *processBridgeEntryRead) allowed() bool {
	return a.ctx.Err() == nil && a.admitted()
}

func (a *processBridgeEntryRead) run() {
	defer func() {
		clear(a.body[:]) // Best effort; no secret-erasure guarantee.
		// No host/runtime/state/global-owner mutex while native Close runs.
		if a.file != nil {
			err := a.file.Close() // Same file, once; no reopen or repeated Close.
			a.fileDone = err == nil
			a.closeErr = errors.Join(a.closeErr, err)
		}
		if a.rawFD >= 0 {
			err := processBridgeEntryCloseFD(a.rawFD)
			a.rawDone = err == nil
			a.closeErr = errors.Join(a.closeErr, err)
		}
		if a.directory != nil {
			err := a.directory.Close()
			a.directoryDone = err == nil
			a.closeErr = errors.Join(a.closeErr, err)
		}
		for i := len(a.roots) - 1; i >= 0; i-- {
			if a.roots[i] != nil {
				err := a.roots[i].Close()
				a.rootDone[i] = err == nil
				a.closeErr = errors.Join(a.closeErr, err)
			}
		}
		// UNKNOWN Close retains this original object in the global finite set.
		// Its error/done remain observable; no nil wrapper or timeout frees it.
		if a.closeErr == nil {
			processBridgeEntryReads.Lock()
			if processBridgeEntryReads.owners[a.slot] == a {
				processBridgeEntryReads.owners[a.slot] = nil
			}
			processBridgeEntryReads.Unlock()
		}
		close(a.done)
	}()
	a.err = a.read()
	if a.err != nil {
		a.upstream = processBridgeUpstream{}
	}
}

func (a *processBridgeEntryRead) read() error {
	if !a.allowed() {
		return brokerError("plugin_host_parent_expired")
	}
	var err error
	a.roots[0], err = os.OpenRoot(a.admission.artifact.home)
	if err != nil {
		return managedBridgeEntryError()
	}
	info, err := a.roots[0].Stat(".")
	if err != nil || !processBridgeEntryPrivate(info, false) {
		return managedBridgeEntryError()
	}
	for i, name := range [...]string{"run", "proxy"} {
		if !a.allowed() {
			return brokerError("plugin_host_parent_expired")
		}
		parent := a.roots[i]
		before, statErr := parent.Lstat(name)
		if statErr != nil || !processBridgeEntryPrivate(before, false) {
			return managedBridgeEntryError()
		}
		child, openErr := parent.OpenRoot(name)
		// Ownership is stored even when the following identity check fails.
		a.roots[i+1] = child
		if openErr != nil {
			return managedBridgeEntryError()
		}
		actual, actualErr := child.Stat(".")
		after, afterErr := parent.Lstat(name)
		if actualErr != nil || afterErr != nil || !processBridgeEntryPrivate(actual, false) || !processBridgeEntryPrivate(after, false) ||
			!os.SameFile(before, actual) || !os.SameFile(actual, after) {
			return managedBridgeEntryError()
		}
	}
	if !a.allowed() {
		return brokerError("plugin_host_parent_expired")
	}
	parent := a.roots[2]
	before, err := parent.Lstat("entry.json")
	if err != nil || !processBridgeEntryPrivate(before, true) || before.Size() < 1 || before.Size() > processBridgeManagedEntryLimit {
		return managedBridgeEntryError()
	}
	// os.Root.OpenFile deliberately follows internal symlinks even with a
	// supplied O_NOFOLLOW flag. Use the original directory FD and actual
	// kernel openat(NO_FOLLOW|NONBLOCK), not a path-based reopen.
	a.directory, err = parent.Open(".")
	if err != nil {
		return managedBridgeEntryError()
	}
	dirInfo, err := a.directory.Stat()
	rootInfo, rootErr := parent.Stat(".")
	if err != nil || rootErr != nil || !processBridgeEntryPrivate(dirInfo, false) || !os.SameFile(dirInfo, rootInfo) || !a.allowed() {
		return managedBridgeEntryError()
	}
	a.rawFD, err = processBridgeEntryOpenFD(a.directory)
	if err != nil {
		return managedBridgeEntryError()
	}
	a.file = os.NewFile(uintptr(a.rawFD), "entry.json")
	if a.file == nil {
		return managedBridgeEntryError() // Original raw FD is still owned above.
	}
	a.rawFD = -1 // NewFile transferred the same descriptor, not a duplicate.

	actual, err := a.file.Stat()
	if err != nil || !processBridgeEntryPrivate(actual, true) || !os.SameFile(before, actual) ||
		before.Size() != actual.Size() || !before.ModTime().Equal(actual.ModTime()) {
		return managedBridgeEntryError()
	}
	if !a.allowed() {
		return brokerError("plugin_host_parent_expired")
	}
	// Regular file + nonblocking/no-follow open, bounded by the one original
	// arena. No ReadFile, mmap, unbounded JSON read, or executable input.
	for a.used < len(a.body) {
		n, readErr := a.file.Read(a.body[a.used:])
		a.used += n
		if readErr == io.EOF {
			break
		}
		if readErr != nil || n == 0 || !a.allowed() {
			return managedBridgeEntryError()
		}
	}
	if a.used == 0 || a.used > processBridgeManagedEntryLimit {
		return managedBridgeEntryError()
	}
	current, statErr := a.file.Stat()
	published, pathErr := parent.Lstat("entry.json")
	if statErr != nil || pathErr != nil || !processBridgeEntryPrivate(current, true) || !processBridgeEntryPrivate(published, true) ||
		!os.SameFile(actual, current) || !os.SameFile(current, published) || int64(a.used) != current.Size() ||
		actual.Size() != current.Size() || !actual.ModTime().Equal(current.ModTime()) || !a.allowed() {
		return managedBridgeEntryError() // Atomic rotation or mutation: no stale fallback.
	}
	// A directory replacement must not turn an original detached directory
	// handle into authority for a different logical current-entry path.
	for i, name := range [...]string{"run", "proxy"} {
		publishedDir, e1 := a.roots[i].Lstat(name)
		originalDir, e2 := a.roots[i+1].Stat(".")
		if e1 != nil || e2 != nil || !processBridgeEntryPrivate(publishedDir, false) ||
			!processBridgeEntryPrivate(originalDir, false) || !os.SameFile(publishedDir, originalDir) {
			return managedBridgeEntryError()
		}
	}
	a.upstream, err = decodeProcessBridgeManagedEntry(a.body[:a.used], a.admission)
	return err
}
