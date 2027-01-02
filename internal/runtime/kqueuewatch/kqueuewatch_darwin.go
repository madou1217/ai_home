//go:build darwin

package kqueuewatch

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"golang.org/x/sys/unix"
)

const (
	watchAdd    = 1
	watchRemove = 2
)

type watchRequest struct {
	action int
	path   string
	reply  chan error
}

// watcher serializes every vnode open/close and kqueue registration change onto
// its single loop goroutine. External Add/Remove callers never touch file
// descriptors directly: they enqueue a request and wake loop through a nonblocking
// pipe. Because a descriptor is removed from loop-owned tables before it is closed
// and no other goroutine ever calls Close on it, a descriptor cannot be closed
// twice or closed after its number has been reused by another file.
type watcher struct {
	queue int
	pipe  [2]int

	events chan Event
	errs   chan error
	reqs   chan watchRequest

	stop chan struct{}
	done chan struct{}

	// pipeMu protects pipe[1] writes and close so a wakeup write lands on the
	// intended pipe, never on a closed-and-reused fd number.
	pipeMu   sync.Mutex
	pipeOpen bool

	closeOnce sync.Once
}

// New creates a kqueue watcher with one queue and one control pipe.
func New() (Watcher, error) {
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
	source := &watcher{
		queue:    queue,
		pipe:     pipe,
		pipeOpen: true,
		events:   make(chan Event, 256),
		errs:     make(chan error, 8),
		reqs:     make(chan watchRequest, 1024),
		stop:     make(chan struct{}),
		done:     make(chan struct{}),
	}
	go source.loop()
	return source, nil
}

func (w *watcher) signal() {
	w.pipeMu.Lock()
	defer w.pipeMu.Unlock()
	if w.pipeOpen {
		_, _ = unix.Write(w.pipe[1], []byte{1})
	}
}

func (w *watcher) closeSignalPipe() {
	w.pipeMu.Lock()
	defer w.pipeMu.Unlock()
	if w.pipeOpen {
		_, _ = unix.Write(w.pipe[1], []byte{1})
		_ = unix.Close(w.pipe[1])
		w.pipeOpen = false
	}
}

func (w *watcher) do(action int, raw string) error {
	clean := filepath.Clean(strings.TrimSpace(raw))
	if clean == "" || clean == "." {
		return nil
	}
	req := watchRequest{action: action, path: clean, reply: make(chan error, 1)}
	select {
	case <-w.stop:
		return unix.EBADF
	default:
	}
	select {
	case w.reqs <- req:
	case <-w.stop:
		return unix.EBADF
	case <-w.done:
		return unix.EBADF
	}
	w.signal()
	select {
	case err := <-req.reply:
		return err
	case <-w.done:
		return unix.EBADF
	}
}

func (w *watcher) Add(path string) error {
	return w.do(watchAdd, path)
}

func (w *watcher) Remove(path string) error {
	return w.do(watchRemove, path)
}

func (w *watcher) Events() <-chan Event { return w.events }

func (w *watcher) Errors() <-chan error { return w.errs }

func (w *watcher) Close() error {
	w.closeOnce.Do(func() {
		close(w.stop)
		w.closeSignalPipe()
	})
	<-w.done
	return nil
}

func (w *watcher) loop() {
	paths := make(map[int]string)
	fds := make(map[string]int)

	addPath := func(clean string) error {
		if _, exists := fds[clean]; exists {
			return nil
		}
		fd, err := unix.Open(clean, unix.O_EVTONLY|unix.O_CLOEXEC, 0)
		if err != nil {
			return err
		}
		var stat unix.Stat_t
		if err := unix.Fstat(fd, &stat); err != nil {
			_ = unix.Close(fd)
			return err
		}
		flags := uint32(unix.NOTE_WRITE | unix.NOTE_ATTRIB | unix.NOTE_RENAME | unix.NOTE_DELETE)
		if stat.Mode&unix.S_IFMT == unix.S_IFREG {
			flags |= unix.NOTE_EXTEND
		}
		change := unix.Kevent_t{Ident: uint64(fd), Filter: unix.EVFILT_VNODE, Flags: unix.EV_ADD | unix.EV_CLEAR, Fflags: flags}
		if _, err := unix.Kevent(w.queue, []unix.Kevent_t{change}, nil, nil); err != nil {
			_ = unix.Close(fd)
			return err
		}
		paths[fd] = clean
		fds[clean] = fd
		return nil
	}

	removePath := func(clean string) {
		fd, exists := fds[clean]
		if !exists {
			return
		}
		delete(fds, clean)
		if cur, ok := paths[fd]; ok && cur == clean {
			delete(paths, fd)
		}
		del := unix.Kevent_t{Ident: uint64(fd), Filter: unix.EVFILT_VNODE, Flags: unix.EV_DELETE}
		_, _ = unix.Kevent(w.queue, []unix.Kevent_t{del}, nil, nil)
		_ = unix.Close(fd)
	}

	// drainQueue flushes control-pipe bytes and executes every pending request
	// serially on the loop goroutine. Runs only on loop.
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
				if req.action == watchAdd {
					err = addPath(req.path)
				} else if req.action == watchRemove {
					removePath(req.path)
				}
				req.reply <- err
			default:
				return
			}
		}
	}

	cleanup := func() {
		// Close the kqueue first so no kernel kevent registration remains attached
		// to any vnode while its descriptor is closed.
		_ = unix.Close(w.queue)
		for fd := range paths {
			_ = unix.Close(fd)
		}
		_ = unix.Close(w.pipe[0])
		w.closeSignalPipe()
	}

	defer close(w.done)
	defer close(w.events)
	defer close(w.errs)
	defer cleanup()

	stopped := func() bool {
		select {
		case <-w.stop:
			return true
		default:
			return false
		}
	}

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
			w.emitError(err)
			return
		}
		if stopped() {
			return
		}

		pipeFired := false
		for i := 0; i < count; i++ {
			if int(batch[i].Ident) == w.pipe[0] {
				pipeFired = true
				break
			}
		}
		if pipeFired {
			drainQueue()
		}

		type rearmTarget struct {
			fd   int
			path string
		}
		var rearms []rearmTarget
		for i := 0; i < count; i++ {
			ev := batch[i]
			if int(ev.Ident) == w.pipe[0] {
				continue
			}
			if ev.Flags&unix.EV_ERROR != 0 {
				continue
			}
			fd := int(ev.Ident)
			path, exists := paths[fd]
			if !exists {
				continue
			}
			op := Op(0)
			if ev.Fflags&(unix.NOTE_WRITE|unix.NOTE_EXTEND) != 0 {
				op |= Write
			}
			if ev.Fflags&unix.NOTE_ATTRIB != 0 {
				op |= Chmod
			}
			if ev.Fflags&unix.NOTE_DELETE != 0 {
				op |= Remove
			}
			if ev.Fflags&unix.NOTE_RENAME != 0 {
				op |= Rename
			}
			if op != 0 {
				w.emit(Event{Path: path, Op: op})
			}
			if ev.Fflags&(unix.NOTE_DELETE|unix.NOTE_RENAME) != 0 {
				rearms = append(rearms, rearmTarget{fd: fd, path: path})
			}
		}

		// Rearm serially on loop after processing requests; skip duplicate fds
		// from the same batch or paths already replaced by requests drained above.
		seenRearm := make(map[int]bool, len(rearms))
		for _, item := range rearms {
			if seenRearm[item.fd] {
				continue
			}
			seenRearm[item.fd] = true
			if cur, ok := fds[item.path]; !ok || cur != item.fd {
				continue
			}
			removePath(item.path)
			if _, err := os.Stat(item.path); err == nil {
				_ = addPath(item.path)
			}
		}
	}
}

func (w *watcher) emit(event Event) {
	select {
	case w.events <- event:
	default:
	}
}

func (w *watcher) emitError(err error) {
	select {
	case w.errs <- err:
	default:
	}
}
