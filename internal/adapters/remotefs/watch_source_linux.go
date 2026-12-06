package remotefs

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"path/filepath"
	"sync"

	"github.com/fsnotify/fsnotify"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
	"golang.org/x/sys/unix"
)

const inotifyMutationMask = unix.IN_MODIFY | unix.IN_ATTRIB | unix.IN_CLOSE_WRITE | unix.IN_MOVED_FROM | unix.IN_MOVED_TO | unix.IN_CREATE | unix.IN_DELETE

func nativeWatchProfile() string { return p.WatchSourceLinuxInotify }

type inotifyWatchSource struct {
	fd         int
	root       string
	mu         sync.Mutex
	rootWD     int32
	dirs       map[int32]string
	pathToWD   map[string]int32
	removedWDs map[int32]bool
	events     chan nativeWatchEvent
	stop, done chan struct{}
	once       sync.Once
	err        error
}

func newNativeWatchSource(root string) (nativeWatchSource, error) {
	fd, err := unix.InotifyInit1(unix.IN_NONBLOCK | unix.IN_CLOEXEC)
	if err != nil {
		return nil, err
	}
	s := &inotifyWatchSource{
		fd:         fd,
		root:       root,
		dirs:       make(map[int32]string),
		pathToWD:   make(map[string]int32),
		removedWDs: make(map[int32]bool),
		events:     make(chan nativeWatchEvent, watchRingLimit),
		stop:       make(chan struct{}),
		done:       make(chan struct{}),
	}
	go s.run()
	return s, nil
}
func (s *inotifyWatchSource) Add(path string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	select {
	case <-s.stop:
		return errors.New("watch closed")
	case <-s.done:
		return errors.New("watch stopped")
	default:
	}
	wd, err := unix.InotifyAddWatch(s.fd, path, inotifyMutationMask|unix.IN_DELETE_SELF|unix.IN_MOVE_SELF|unix.IN_ONLYDIR|unix.IN_DONT_FOLLOW)
	if err != nil {
		return err
	}
	w := int32(wd)
	if old, ok := s.dirs[w]; ok && old != path {
		return errors.New("duplicate inotify directory identity")
	}
	s.dirs[w] = path
	s.pathToWD[path] = w
	delete(s.removedWDs, w)
	if path == s.root {
		s.rootWD = w
	}
	return nil
}
func (s *inotifyWatchSource) Remove(path string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if path == s.root {
		return errors.New("cannot remove authority root inotify watch")
	}
	wd, ok := s.pathToWD[path]
	if !ok {
		return nil
	}
	delete(s.pathToWD, path)
	delete(s.dirs, wd)
	s.removedWDs[wd] = true
	if _, err := unix.InotifyRmWatch(s.fd, uint32(wd)); err != nil && !errors.Is(err, unix.EINVAL) {
		return err
	}
	return nil
}
func (s *inotifyWatchSource) Events() <-chan nativeWatchEvent { return s.events }
func (s *inotifyWatchSource) Close() error {
	s.once.Do(func() { close(s.stop); <-s.done; s.mu.Lock(); s.err = unix.Close(s.fd); s.mu.Unlock() })
	return s.err
}
func (s *inotifyWatchSource) send(e nativeWatchEvent) bool {
	select {
	case <-s.stop:
		return false
	case s.events <- e:
		return true
	}
}
func (s *inotifyWatchSource) run() {
	defer close(s.done)
	defer close(s.events)
	buf := make([]byte, 64*1024)
	fds := []unix.PollFd{{Fd: int32(s.fd), Events: unix.POLLIN}}
	for {
		select {
		case <-s.stop:
			return
		default:
		}
		n, err := unix.Poll(fds, 100)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			s.send(nativeWatchEvent{err: err})
			return
		}
		if n == 0 {
			continue
		}
		if fds[0].Revents&(unix.POLLERR|unix.POLLHUP|unix.POLLNVAL) != 0 {
			s.send(nativeWatchEvent{err: errors.New("inotify descriptor failed")})
			return
		}
		if fds[0].Revents&unix.POLLIN == 0 {
			continue
		}
		n, err = unix.Read(s.fd, buf)
		if err == unix.EINTR || err == unix.EAGAIN {
			continue
		}
		if err != nil || n == 0 {
			if err == nil {
				err = errors.New("inotify descriptor ended")
			}
			s.send(nativeWatchEvent{err: err})
			return
		}
		for b := buf[:n]; len(b) > 0; {
			if len(b) < unix.SizeofInotifyEvent {
				s.send(nativeWatchEvent{err: errors.New("short inotify record")})
				return
			}
			wd := int32(binary.NativeEndian.Uint32(b[0:4]))
			mask := binary.NativeEndian.Uint32(b[4:8])
			cookie := binary.NativeEndian.Uint32(b[8:12])
			length := binary.NativeEndian.Uint32(b[12:16])
			if uint64(length) > uint64(len(b)-unix.SizeofInotifyEvent) {
				s.send(nativeWatchEvent{err: errors.New("invalid inotify record length")})
				return
			}
			name := b[unix.SizeofInotifyEvent : unix.SizeofInotifyEvent+int(length)]
			b = b[unix.SizeofInotifyEvent+int(length):]
			if mask&unix.IN_Q_OVERFLOW != 0 {
				s.send(nativeWatchEvent{err: fsnotify.ErrEventOverflow})
				return
			}
			if mask&unix.IN_UNMOUNT != 0 {
				s.send(nativeWatchEvent{err: errors.New("inotify authority filesystem unmounted")})
				return
			}
			if mask&unix.IN_IGNORED != 0 {
				s.mu.Lock()
				isRoot := s.rootWD != 0 && wd == s.rootWD
				if !isRoot && s.removedWDs[wd] {
					delete(s.removedWDs, wd)
					s.mu.Unlock()
					continue
				}
				dir, ok := s.dirs[wd]
				if ok {
					delete(s.dirs, wd)
					if s.pathToWD[dir] == wd {
						delete(s.pathToWD, dir)
					}
					if dir == s.root {
						isRoot = true
					}
				}
				s.mu.Unlock()
				if isRoot {
					s.send(nativeWatchEvent{err: errors.New("inotify authority root watch removed")})
					return
				}
				if ok {
					if !s.send(nativeWatchEvent{
						Event:     fsnotify.Event{Name: dir, Op: fsnotify.Remove},
						mask:      unix.IN_DELETE | unix.IN_ISDIR,
						directory: true,
					}) {
						return
					}
				}
				continue
			}
			if mask&(unix.IN_DELETE_SELF|unix.IN_MOVE_SELF) != 0 {
				s.mu.Lock()
				dir, ok := s.dirs[wd]
				isRoot := (s.rootWD != 0 && wd == s.rootWD) || (ok && dir == s.root)
				alreadyRemoved := !ok && s.removedWDs[wd]
				if !isRoot && ok {
					delete(s.dirs, wd)
					if s.pathToWD[dir] == wd {
						delete(s.pathToWD, dir)
					}
					s.removedWDs[wd] = true
					if mask&unix.IN_MOVE_SELF != 0 {
						_, _ = unix.InotifyRmWatch(s.fd, uint32(wd))
					}
				}
				s.mu.Unlock()
				if isRoot {
					s.send(nativeWatchEvent{err: errors.New("inotify authority root deleted or moved")})
					return
				}
				if alreadyRemoved {
					continue
				}
				if !ok {
					s.send(nativeWatchEvent{err: errors.New("unknown inotify registration")})
					return
				}
				op := fsnotify.Remove
				emitMask := uint32(unix.IN_DELETE | unix.IN_ISDIR)
				if mask&unix.IN_MOVE_SELF != 0 {
					op = fsnotify.Rename
					emitMask = uint32(unix.IN_MOVED_FROM | unix.IN_ISDIR)
				}
				if !s.send(nativeWatchEvent{
					Event:     fsnotify.Event{Name: dir, Op: op},
					mask:      emitMask,
					directory: true,
				}) {
					return
				}
				continue
			}
			if mask & ^uint32(inotifyMutationMask|unix.IN_ISDIR) != 0 || mask&inotifyMutationMask == 0 {
				s.send(nativeWatchEvent{err: fmt.Errorf("unexpected inotify mask %#x", mask)})
				return
			}
			s.mu.Lock()
			dir, ok := s.dirs[wd]
			alreadyRemoved := !ok && s.removedWDs[wd]
			s.mu.Unlock()
			if !ok {
				if alreadyRemoved {
					continue
				}
				s.send(nativeWatchEvent{err: errors.New("unknown inotify registration")})
				return
			}
			path := dir
			if len(name) > 0 {
				i := bytes.IndexByte(name, 0)
				if i <= 0 {
					s.send(nativeWatchEvent{err: errors.New("invalid inotify name")})
					return
				}
				part := string(name[:i])
				if filepath.Base(part) != part || part == "." || part == ".." {
					s.send(nativeWatchEvent{err: errors.New("invalid inotify path component")})
					return
				}
				path = filepath.Join(dir, part)
			}
			var op fsnotify.Op
			if mask&(unix.IN_CREATE|unix.IN_MOVED_TO) != 0 {
				op |= fsnotify.Create
			}
			if mask&(unix.IN_MODIFY|unix.IN_CLOSE_WRITE) != 0 {
				op |= fsnotify.Write
			}
			if mask&unix.IN_DELETE != 0 {
				op |= fsnotify.Remove
			}
			if mask&unix.IN_MOVED_FROM != 0 {
				op |= fsnotify.Rename
			}
			if mask&unix.IN_ATTRIB != 0 {
				op |= fsnotify.Chmod
			}
			if !s.send(nativeWatchEvent{Event: fsnotify.Event{Name: path, Op: op}, mask: mask, cookie: cookie, directory: mask&unix.IN_ISDIR != 0}) {
				return
			}
		}
	}
}
