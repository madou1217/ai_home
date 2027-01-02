//go:build darwin

package safewatch

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/fsnotify/fsnotify"
	"golang.org/x/sys/unix"
)

const (
	reqAdd    = 1
	reqRemove = 2
)

type watchEntry struct {
	fd       int
	path     string
	isDir    bool
	user     bool
	expanded bool
	parent   string
	fflags   uint32
}

type watchRequest struct {
	action int
	path   string
	reply  chan error
}

// Watcher mirrors the fsnotify.Watcher fields and methods used by callers,
// but all vnode descriptors are owned and closed by one kqueue loop goroutine.
type Watcher struct {
	Events chan fsnotify.Event
	Errors chan error

	queue int
	pipe  [2]int
	reqs  chan watchRequest

	stop chan struct{}
	done chan struct{}

	pipeMu   sync.Mutex
	pipeOpen bool

	closeOnce sync.Once
}

// NewWatcher creates a kqueue watcher with a buffered event queue.
func NewWatcher() (*Watcher, error) { return newWatcher(1024) }

// NewBufferedWatcher creates a kqueue watcher with the requested event buffer.
func NewBufferedWatcher(size int) (*Watcher, error) {
	if size <= 0 {
		size = 1024
	}
	return newWatcher(size)
}

func newWatcher(eventBuffer int) (*Watcher, error) {
	queue, err := unix.Kqueue()
	if err != nil {
		return nil, err
	}
	unix.CloseOnExec(queue)
	pipe := [2]int{}
	if err := unix.Pipe(pipe[:]); err != nil {
		_ = unix.Close(queue)
		return nil, err
	}
	unix.CloseOnExec(pipe[0])
	unix.CloseOnExec(pipe[1])
	_ = unix.SetNonblock(pipe[0], true)
	_ = unix.SetNonblock(pipe[1], true)
	change := unix.Kevent_t{Ident: uint64(pipe[0]), Filter: unix.EVFILT_READ, Flags: unix.EV_ADD}
	if _, err := unix.Kevent(queue, []unix.Kevent_t{change}, nil, nil); err != nil {
		_ = unix.Close(pipe[0])
		_ = unix.Close(pipe[1])
		_ = unix.Close(queue)
		return nil, err
	}
	errBuffer := eventBuffer
	if errBuffer < 16 {
		errBuffer = 16
	}
	w := &Watcher{
		Events:   make(chan fsnotify.Event, eventBuffer),
		Errors:   make(chan error, errBuffer),
		queue:    queue,
		pipe:     pipe,
		reqs:     make(chan watchRequest, 1024),
		stop:     make(chan struct{}),
		done:     make(chan struct{}),
		pipeOpen: true,
	}
	go w.loop()
	return w, nil
}

func (w *Watcher) signal() {
	w.pipeMu.Lock()
	defer w.pipeMu.Unlock()
	if w.pipeOpen {
		_, _ = unix.Write(w.pipe[1], []byte{1})
	}
}

func (w *Watcher) closeSignalPipe() {
	w.pipeMu.Lock()
	defer w.pipeMu.Unlock()
	if w.pipeOpen {
		_, _ = unix.Write(w.pipe[1], []byte{1})
		_ = unix.Close(w.pipe[1])
		w.pipeOpen = false
	}
}

func (w *Watcher) do(action int, raw string) error {
	clean := filepath.Clean(strings.TrimSpace(raw))
	if clean == "" || clean == "." {
		return nil
	}
	req := watchRequest{action: action, path: clean, reply: make(chan error, 1)}
	select {
	case <-w.stop:
		return errors.New("safewatch: closed")
	default:
	}
	select {
	case w.reqs <- req:
	case <-w.stop:
		return errors.New("safewatch: closed")
	case <-w.done:
		return errors.New("safewatch: closed")
	}
	w.signal()
	select {
	case err := <-req.reply:
		return err
	case <-w.done:
		return errors.New("safewatch: closed")
	}
}

// Add registers path. Watching a directory also watches its direct children.
func (w *Watcher) Add(path string) error { return w.do(reqAdd, path) }

// Remove unregisters path and any auto-added children of a watched directory.
func (w *Watcher) Remove(path string) error { return w.do(reqRemove, path) }

// Close shuts the loop down and releases every owned descriptor.
func (w *Watcher) Close() error {
	w.closeOnce.Do(func() {
		close(w.stop)
		w.closeSignalPipe()
	})
	<-w.done
	return nil
}

func (w *Watcher) emit(event fsnotify.Event) {
	if event.Op == 0 {
		return
	}
	select {
	case w.Events <- event:
	default:
		// Keep the loop non-blocking: watchers are wakeup hints.
	}
}

func (w *Watcher) emitError(err error) {
	if err == nil {
		return
	}
	select {
	case w.Errors <- err:
	default:
	}
}

type loopCore struct {
	w       *Watcher
	entries map[int]*watchEntry
	byPath  map[string]*watchEntry
}

func vnodeFlags(isDir, expanded bool) uint32 {
	if isDir {
		if expanded {
			return unix.NOTE_WRITE | unix.NOTE_ATTRIB | unix.NOTE_DELETE | unix.NOTE_RENAME
		}
		return unix.NOTE_DELETE | unix.NOTE_RENAME
	}
	return unix.NOTE_WRITE | unix.NOTE_EXTEND | unix.NOTE_ATTRIB | unix.NOTE_DELETE | unix.NOTE_RENAME
}

func (c *loopCore) closeEntry(e *watchEntry) {
	if e == nil {
		return
	}
	if cur, ok := c.entries[e.fd]; !ok || cur != e {
		return
	}
	delete(c.entries, e.fd)
	if cur, ok := c.byPath[e.path]; ok && cur == e {
		delete(c.byPath, e.path)
	}
	del := unix.Kevent_t{Ident: uint64(e.fd), Filter: unix.EVFILT_VNODE, Flags: unix.EV_DELETE}
	_, _ = unix.Kevent(c.w.queue, []unix.Kevent_t{del}, nil, nil)
	_ = unix.Close(e.fd)
}

func (c *loopCore) closeAutoChildren(dir string) {
	for _, e := range c.entriesSnapshot() {
		if e.parent == dir && !e.user {
			c.closeEntry(e)
		}
	}
}

func (c *loopCore) entriesSnapshot() []*watchEntry {
	list := make([]*watchEntry, 0, len(c.entries))
	for _, e := range c.entries {
		list = append(list, e)
	}
	return list
}

func (c *loopCore) openEntry(path string, isDir, user bool, emitCreate bool) error {
	fd, err := unix.Open(path, unix.O_EVTONLY|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	expanded := user && isDir
	e := &watchEntry{
		fd:       fd,
		path:     path,
		isDir:    isDir,
		user:     user,
		expanded: expanded,
		parent:   filepath.Dir(path),
		fflags:   vnodeFlags(isDir, expanded),
	}
	change := unix.Kevent_t{Ident: uint64(fd), Filter: unix.EVFILT_VNODE, Flags: unix.EV_ADD | unix.EV_CLEAR, Fflags: e.fflags}
	if _, err := unix.Kevent(c.w.queue, []unix.Kevent_t{change}, nil, nil); err != nil {
		_ = unix.Close(fd)
		return err
	}
	c.entries[fd] = e
	c.byPath[path] = e
	if user && isDir {
		c.scanChildren(path, false)
	}
	if emitCreate {
		c.w.emit(fsnotify.Event{Name: path, Op: fsnotify.Create})
	}
	return nil
}

// scanChildren watches direct children of dir. When emitCreate is true, newly
// discovered children emit fsnotify.Create like fsnotify's kqueue dirChange.
func (c *loopCore) scanChildren(dir string, emitCreate bool) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if emitCreate {
			// Directory disappeared; its own vnode event will clean it up.
			return
		}
		return
	}
	seen := make(map[string]struct{}, len(entries))
	for _, entry := range entries {
		child := filepath.Join(dir, entry.Name())
		seen[child] = struct{}{}
		if _, exists := c.byPath[child]; exists {
			continue
		}
		_ = c.openEntry(child, entry.IsDir(), false, emitCreate)
	}
	if !emitCreate {
		return
	}
	for _, e := range c.entriesSnapshot() {
		if e.parent != dir || e.user || e.isDir && e.expanded {
			continue
		}
		if _, ok := seen[e.path]; !ok {
			c.closeEntry(e)
			c.w.emit(fsnotify.Event{Name: e.path, Op: fsnotify.Remove})
		}
	}
}

func (c *loopCore) addPath(path string) error {
	if existing, ok := c.byPath[path]; ok {
		if !existing.user {
			existing.user = true
		}
		if existing.isDir && !existing.expanded {
			existing.expanded = true
			existing.fflags = vnodeFlags(true, true)
			change := unix.Kevent_t{Ident: uint64(existing.fd), Filter: unix.EVFILT_VNODE, Flags: unix.EV_ADD | unix.EV_CLEAR, Fflags: existing.fflags}
			if _, err := unix.Kevent(c.w.queue, []unix.Kevent_t{change}, nil, nil); err != nil {
				return err
			}
			c.scanChildren(path, false)
		}
		return nil
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	return c.openEntry(path, info.IsDir(), true, false)
}

func (c *loopCore) removePath(path string) error {
	e, ok := c.byPath[path]
	if !ok {
		return nil
	}
	c.closeEntry(e)
	if e.isDir {
		c.closeAutoChildren(path)
	}
	return nil
}

func (w *Watcher) loop() {
	core := &loopCore{w: w, entries: make(map[int]*watchEntry), byPath: make(map[string]*watchEntry)}

	drainQueue := func() {
		var buf [256]byte
		for {
			n, err := unix.Read(w.pipe[0], buf[:])
			if n <= 0 || err != nil {
				break
			}
		}
		for {
			select {
			case req := <-w.reqs:
				var err error
				if req.action == reqAdd {
					err = core.addPath(req.path)
				} else if req.action == reqRemove {
					err = core.removePath(req.path)
				}
				req.reply <- err
			default:
				return
			}
		}
	}

	stopped := func() bool {
		select {
		case <-w.stop:
			return true
		default:
			return false
		}
	}

	defer close(w.done)
	defer close(w.Events)
	defer close(w.Errors)
	defer func() {
		_ = unix.Close(w.queue)
		for _, e := range core.entriesSnapshot() {
			_ = unix.Close(e.fd)
		}
		_ = unix.Close(w.pipe[0])
		w.closeSignalPipe()
	}()

	batch := make([]unix.Kevent_t, 64)
	for {
		drainQueue()
		if stopped() {
			return
		}
		count, err := unix.Kevent(w.queue, nil, batch, nil)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			if stopped() {
				return
			}
			w.emitError(fmt.Errorf("safewatch kevent: %w", err))
			return
		}
		if stopped() {
			return
		}
		drainQueue()

		dirsToScan := make(map[string]struct{})
		for i := 0; i < count; i++ {
			ev := batch[i]
			if int(ev.Ident) == w.pipe[0] {
				continue
			}
			entry := core.entries[int(ev.Ident)]
			if entry == nil {
				continue
			}
			if ev.Flags&unix.EV_ERROR != 0 {
				w.emitError(fmt.Errorf("safewatch vnode error path=%s", entry.path))
				continue
			}
			var op fsnotify.Op
			if ev.Fflags&(unix.NOTE_WRITE|unix.NOTE_EXTEND) != 0 {
				op |= fsnotify.Write
			}
			if ev.Fflags&unix.NOTE_ATTRIB != 0 {
				op |= fsnotify.Chmod
			}
			if ev.Fflags&unix.NOTE_DELETE != 0 {
				op |= fsnotify.Remove
			}
			if ev.Fflags&unix.NOTE_RENAME != 0 {
				op |= fsnotify.Rename
			}
			if entry.isDir {
				if op&(fsnotify.Remove|fsnotify.Rename) != 0 {
					op &^= fsnotify.Write
					w.emit(fsnotify.Event{Name: entry.path, Op: op})
					core.closeEntry(entry)
					core.closeAutoChildren(entry.path)
					continue
				}
				if op.Has(fsnotify.Write) && entry.expanded {
					dirsToScan[entry.path] = struct{}{}
				}
				continue
			}
			if op == 0 {
				continue
			}
			if op&(fsnotify.Remove|fsnotify.Rename) != 0 {
				if op.Has(fsnotify.Remove) && op.Has(fsnotify.Write) {
					op &^= fsnotify.Write
				}
				w.emit(fsnotify.Event{Name: entry.path, Op: op})
				core.closeEntry(entry)
				continue
			}
			w.emit(fsnotify.Event{Name: entry.path, Op: op})
		}
		for dir := range dirsToScan {
			core.scanChildren(dir, true)
		}
	}
}
