package remotefs

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/google/uuid"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

const watchRingLimit = 2048
const watchDirLimit = 4096

// Watch is an opt-in bounded native notification stream. A generation change,
// overflow or topology gap demands whole-cache invalidation. It does not
// claim Linux inotify event synthesis or a lossless filesystem audit log.
type Watch struct {
	mu          sync.Mutex
	root        string
	rootInfo    os.FileInfo
	source      nativeWatchSource
	profile     string
	dirs        map[string]os.FileInfo
	generation  string
	seq         uint64
	floor       uint64
	events      []p.MountWatchEvent
	notify      chan struct{}
	done        chan struct{}
	stop        chan struct{}
	closeOnce   sync.Once
	unhealthy   bool
	resetReason string
}

func NewWatch(rootPath string) (*Watch, error) {
	if !MountSupported() {
		return nil, errors.New("remote watch requires a supported native authority")
	}
	rootPath, err := filepath.EvalSymlinks(rootPath)
	if err != nil {
		return nil, err
	}
	rootPath, err = filepath.Abs(rootPath)
	if err != nil {
		return nil, err
	}
	info, err := os.Lstat(rootPath)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fs.ErrInvalid
	}
	w := &Watch{root: rootPath, rootInfo: info, profile: nativeWatchProfile(), generation: uuid.NewString(), notify: make(chan struct{}), done: make(chan struct{}), stop: make(chan struct{})}
	if err = w.rebuildSource(); err != nil {
		return nil, err
	}
	go w.run()
	return w, nil
}
func (w *Watch) validRoot() bool {
	info, err := os.Lstat(w.root)
	return err == nil && info.IsDir() && os.SameFile(info, w.rootInfo)
}

// ValidateAuthority binds a watch registration to the identity returned by
// the read authority, rather than assuming a path still names that object.
func (w *Watch) ValidateAuthority(identity string) error {
	if identity == "" || !w.validRoot() {
		return stale()
	}
	actual, err := watchRootIdentity(w)
	if err != nil || actual != identity || !w.validRoot() {
		return stale()
	}
	return nil
}

// Verify every registered ancestor without following a newly substituted
// symlink. This is a change detector, not an OS-level namespace lock.
func (w *Watch) validRegistration(dir string) bool {
	for name := dir; ; name = filepath.Dir(name) {
		expected := w.dirs[name]
		if expected == nil {
			return false
		}
		actual, err := os.Lstat(name)
		if err != nil || !actual.IsDir() || !os.SameFile(actual, expected) {
			return false
		}
		if name == w.root {
			return w.validRoot()
		}
		if filepath.Dir(name) == name {
			return false
		}
	}
}

// A fresh native watcher discards all events queued for the old registration
// set, including events for reused descriptor IDs or renamed directories.
// The caller publishes a reset after the rebuild, never a synthetic event.
func (w *Watch) rebuildSource() error {
	if w.source != nil {
		_ = w.source.Close()
		w.source = nil
	}
	w.dirs = make(map[string]os.FileInfo)
	if !w.validRoot() {
		return stale()
	}
	source, err := newNativeWatchSource(w.root)
	if err != nil {
		return err
	}
	fail := func(err error) error {
		_ = source.Close()
		w.dirs = nil
		return err
	}
	err = filepath.WalkDir(w.root, func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		select {
		case <-w.stop:
			return context.Canceled
		default:
		}
		if !d.IsDir() {
			return nil
		}
		if len(w.dirs) >= watchDirLimit {
			return p.NewProtocolError(p.CodeMountLimit, "remote watch directory limit")
		}
		before, err := d.Info()
		if err != nil || !before.IsDir() || (name != w.root && !w.validRegistration(filepath.Dir(name))) {
			return stale()
		}
		if err = source.Add(name); err != nil {
			return err
		}
		w.dirs[name] = before
		if !w.validRegistration(name) {
			return stale()
		}
		return nil
	})
	if err != nil {
		return fail(err)
	}
	if !w.validRoot() {
		return fail(stale())
	}
	w.source = source
	return nil
}
func (w *Watch) signal() {
	close(w.notify)
	w.notify = make(chan struct{})
}
func (w *Watch) reset(unhealthy bool, reason string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.seq++
	w.floor = w.seq
	w.events = nil
	w.unhealthy = unhealthy
	w.resetReason = reason
	w.signal()
}
func (w *Watch) publish(name, kind string, kinds []string, event nativeWatchEvent) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.seq++
	w.events = append(w.events, p.MountWatchEvent{Sequence: w.seq, Path: name, Kind: kind, Kinds: kinds, NativeMask: event.mask, RenameCookie: event.cookie})
	if len(w.events) > watchRingLimit {
		drop := len(w.events) - watchRingLimit
		w.floor = w.events[drop-1].Sequence
		w.resetReason = "ring_overflow"
		copy(w.events, w.events[drop:])
		w.events = w.events[:watchRingLimit]
	}
	w.signal()
}
func (w *Watch) run() {
	defer close(w.done)
	defer func() {
		if w.source != nil {
			_ = w.source.Close()
		}
		w.reset(true, "watch_closed")
	}()
	retry := time.NewTicker(2 * time.Second)
	defer retry.Stop()
	rebuild := func(reason string) {
		w.reset(true, reason)
		err := w.rebuildSource()
		w.reset(err != nil, reason)
	}
	for {
		var events <-chan nativeWatchEvent
		if w.source != nil {
			events = w.source.Events()
		}
		select {
		case <-w.stop:
			return
		case <-retry.C:
			if w.source == nil && w.validRoot() {
				rebuild("registration_rebuilt")
			} else if w.source != nil && !w.validRoot() {
				rebuild("root_or_path_changed")
			}
		case event, ok := <-events:
			if !ok {
				rebuild("source_closed")
				continue
			}
			if event.err != nil {
				reason := "source_error"
				if errors.Is(event.err, fsnotify.ErrEventOverflow) {
					reason = "source_overflow"
				}
				rebuild(reason)
				continue
			}
			if !w.validRoot() {
				rebuild("root_or_path_changed")
				continue
			}
			rel, err := filepath.Rel(w.root, event.Name)
			if err != nil || !validPath(filepath.ToSlash(rel)) || rel == ".." {
				rebuild("root_or_path_changed")
				continue
			}
			isTrackedDir := w.dirs[event.Name] != nil
			isDirRemoval := (event.directory || isTrackedDir) && event.Op&(fsnotify.Remove|fsnotify.Rename) != 0 && event.Op&fsnotify.Create == 0
			if (rel != "." && !w.validRegistration(filepath.Dir(event.Name))) || (!isDirRemoval && isTrackedDir && !w.validRegistration(event.Name)) {
				rebuild("registration_identity_changed")
				continue
			}
			rel = filepath.ToSlash(rel)
			if event.Op&fsnotify.Remove != 0 && event.Op&(fsnotify.Create|fsnotify.Rename) == 0 && (event.directory || isTrackedDir) {
				_, statErr := os.Lstat(event.Name)
				if errors.Is(statErr, fs.ErrNotExist) && !w.hasChildWatch(event.Name) {
					if isTrackedDir {
						delete(w.dirs, event.Name)
						if w.source != nil {
							_ = w.source.Remove(event.Name)
						}
					}
					w.publish(rel, "remove", []string{"remove"}, event)
					continue
				}
			}
			topology := false
			if event.Op&(fsnotify.Create|fsnotify.Rename|fsnotify.Remove) != 0 {
				if event.directory || isTrackedDir {
					topology = true
				}
				if info, err := os.Lstat(event.Name); err == nil && info.IsDir() {
					topology = true
				}
			}
			if topology {
				rebuild("topology_changed")
				continue
			}
			kind := "change"
			switch {
			case event.Op&fsnotify.Rename != 0:
				kind = "rename"
			case event.Op&fsnotify.Remove != 0:
				kind = "remove"
			case event.Op&fsnotify.Create != 0:
				kind = "create"
			case event.Op&fsnotify.Write != 0:
				kind = "write"
			case event.Op&fsnotify.Chmod != 0:
				kind = "chmod"
			}
			kinds := make([]string, 0, 5)
			for _, entry := range []struct {
				op   fsnotify.Op
				kind string
			}{{fsnotify.Create, "create"}, {fsnotify.Write, "write"}, {fsnotify.Remove, "remove"}, {fsnotify.Rename, "rename"}, {fsnotify.Chmod, "chmod"}} {
				if event.Op&entry.op != 0 {
					kinds = append(kinds, entry.kind)
				}
			}
			w.publish(rel, kind, kinds, event)
		}
	}
}
func (w *Watch) hasChildWatch(dir string) bool {
	prefix := dir + string(filepath.Separator)
	for name := range w.dirs {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}
func (w *Watch) Close() {
	w.closeOnce.Do(func() { close(w.stop); <-w.done })
}
func (w *Watch) Poll(ctx context.Context, r p.MountWatchRequest) (p.MountWatchResult, error) {
	if r.WaitMS < 0 || r.WaitMS > 2000 || len(r.Generation) > 128 || strings.ContainsRune(r.Generation, 0) {
		return p.MountWatchResult{}, fs.ErrInvalid
	}
	timer := time.NewTimer(time.Duration(r.WaitMS) * time.Millisecond)
	defer timer.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return p.MountWatchResult{}, err
		}
		if !w.validRoot() {
			return p.MountWatchResult{}, stale()
		}
		w.mu.Lock()
		out := p.MountWatchResult{Source: w.profile, Generation: w.generation, Sequence: w.seq}
		if w.unhealthy || r.Generation != w.generation || r.After < w.floor || r.After > w.seq {
			out.Reset = true
			switch {
			case w.unhealthy:
				out.ResetReason = "watch_unhealthy"
			case r.Generation != w.generation:
				out.ResetReason = "generation_changed"
			case r.After > w.seq:
				out.ResetReason = "invalid_cursor"
			default:
				out.ResetReason = w.resetReason
			}
			// If the watch is unhealthy and the caller already observed the
			// current reset cursor, honor WaitMS (waking immediately on state
			// transitions) instead of returning in a tight RPC spin-loop.
			if w.unhealthy && r.WaitMS > 0 && r.Generation == w.generation && r.After == w.seq {
				notify := w.notify
				w.mu.Unlock()
				select {
				case <-ctx.Done():
					return p.MountWatchResult{}, ctx.Err()
				case <-timer.C:
					return out, nil
				case <-notify:
					continue
				}
			}
			w.mu.Unlock()
			return out, nil
		}
		for _, event := range w.events {
			if event.Sequence > r.After {
				out.Events = append(out.Events, event)
				if len(out.Events) >= p.RemoteWatchMaxEvents {
					break
				}
			}
		}
		if len(out.Events) > 0 {
			out.Sequence = out.Events[len(out.Events)-1].Sequence
			w.mu.Unlock()
			return out, nil
		}
		notify := w.notify
		w.mu.Unlock()
		if r.WaitMS == 0 {
			return out, nil
		}
		select {
		case <-ctx.Done():
			return p.MountWatchResult{}, ctx.Err()
		case <-timer.C:
			return out, nil
		case <-notify:
		}
	}
}
