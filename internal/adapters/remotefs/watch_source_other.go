//go:build !linux

package remotefs

import (
	"runtime"
	"sync"

	p "github.com/madou1217/ai_home/internal/remoteconnector"
	"github.com/madou1217/ai_home/internal/runtime/safewatch"
)

func nativeWatchProfile() string {
	switch runtime.GOOS {
	case "darwin":
		return p.WatchSourceDarwin
	case "windows":
		return p.WatchSourceWindows
	default:
		return ""
	}
}

type notifyWatchSource struct {
	*safewatch.Watcher
	events     chan nativeWatchEvent
	stop, done chan struct{}
	once       sync.Once
	err        error
}

func newNativeWatchSource(_ string) (nativeWatchSource, error) {
	w, err := safewatch.NewBufferedWatcher(watchRingLimit)
	if err != nil {
		return nil, err
	}
	s := &notifyWatchSource{Watcher: w, events: make(chan nativeWatchEvent, watchRingLimit), stop: make(chan struct{}), done: make(chan struct{})}
	go s.run()
	return s, nil
}
func (s *notifyWatchSource) Events() <-chan nativeWatchEvent { return s.events }
func (s *notifyWatchSource) Close() error {
	s.once.Do(func() { close(s.stop); s.err = s.Watcher.Close(); <-s.done })
	return s.err
}
func (s *notifyWatchSource) run() {
	defer close(s.done)
	defer close(s.events)
	for {
		var e nativeWatchEvent
		select {
		case <-s.stop:
			return
		case v, ok := <-s.Watcher.Events:
			if !ok {
				return
			}
			e.Event = v
		case err, ok := <-s.Watcher.Errors:
			if !ok {
				return
			}
			e.err = err
		}
		select {
		case <-s.stop:
			return
		case s.events <- e:
		}
		if e.err != nil {
			return
		}
	}
}
