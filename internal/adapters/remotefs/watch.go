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
	source      *fsnotify.Watcher
	dirs        map[string]bool
	generation  string
	seq         uint64
	floor       uint64
	events      []p.MountWatchEvent
	notify      chan struct{}
	done        chan struct{}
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
	info, err := os.Stat(rootPath)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fs.ErrInvalid
	}
	source, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}
	w := &Watch{root: rootPath, rootInfo: info, source: source, dirs: make(map[string]bool), generation: uuid.NewString(), notify: make(chan struct{}), done: make(chan struct{})}
	if err = w.refresh(); err != nil {
		source.Close()
		return nil, err
	}
	go w.run()
	return w, nil
}
func (w *Watch) validRoot() bool {
	info, err := os.Stat(w.root)
	return err == nil && os.SameFile(info, w.rootInfo)
}
func (w *Watch) refresh() error {
	if !w.validRoot() {
		return stale()
	}
	next := make(map[string]bool)
	err := filepath.WalkDir(w.root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			return nil
		}
		if len(next) >= watchDirLimit {
			return p.NewProtocolError(p.CodeMountLimit, "remote watch directory limit")
		}
		next[path] = true
		if !w.dirs[path] {
			if err := w.source.Add(path); err != nil {
				return err
			}
			w.dirs[path] = true
		}
		return nil
	})
	if err != nil {
		return err
	}
	for name := range w.dirs {
		if !next[name] {
			_ = w.source.Remove(name)
			delete(w.dirs, name)
		}
	}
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
func (w *Watch) publish(name, kind string, kinds []string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.seq++
	w.events = append(w.events, p.MountWatchEvent{Sequence: w.seq, Path: name, Kind: kind, Kinds: kinds})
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
	retry := time.NewTicker(2 * time.Second)
	defer retry.Stop()
	defer func() { w.reset(true, "watch_closed") }()
	for {
		select {
		case <-retry.C:
			w.mu.Lock()
			unhealthy := w.unhealthy
			w.mu.Unlock()
			if unhealthy && w.validRoot() {
				for dir := range w.dirs {
					_ = w.source.Remove(dir)
				}
				w.dirs = make(map[string]bool)
				w.reset(w.refresh() != nil, "registration_rebuilt")
			}
		case event, ok := <-w.source.Events:
			if !ok {
				return
			}
			if !w.validRoot() {
				w.reset(true, "root_or_path_changed")
				continue
			}
			rel, err := filepath.Rel(w.root, event.Name)
			if err != nil || !validPath(filepath.ToSlash(rel)) || rel == ".." {
				w.reset(true, "root_or_path_changed")
				continue
			}
			rel = filepath.ToSlash(rel)
			topology := false
			if event.Op&(fsnotify.Create|fsnotify.Rename|fsnotify.Remove) != 0 {
				if w.dirs[event.Name] {
					topology = true
				}
				if info, err := os.Lstat(event.Name); err == nil && info.IsDir() {
					topology = true
				}
			}
			if topology {
				// A renamed directory can keep its old inode watch. Rebuild
				// the registration set rather than trusting old path aliases.
				for dir := range w.dirs {
					_ = w.source.Remove(dir)
				}
				w.dirs = make(map[string]bool)
				w.reset(w.refresh() != nil, "topology_changed")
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
			w.publish(rel, kind, kinds)
		case sourceErr, ok := <-w.source.Errors:
			if !ok {
				return
			}
			for dir := range w.dirs {
				_ = w.source.Remove(dir)
			}
			w.dirs = make(map[string]bool)
			reason := "source_error"
			if errors.Is(sourceErr, fsnotify.ErrEventOverflow) {
				reason = "source_overflow"
			}
			w.reset(w.refresh() != nil, reason)
		}
	}
}
func (w *Watch) Close() {
	w.closeOnce.Do(func() { _ = w.source.Close(); <-w.done })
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
		out := p.MountWatchResult{Generation: w.generation, Sequence: w.seq}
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
