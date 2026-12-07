package remotefs

import "github.com/fsnotify/fsnotify"

type nativeWatchEvent struct {
	fsnotify.Event
	mask      uint32
	cookie    uint32
	directory bool
	err       error
}

type nativeWatchSource interface {
	Add(string) error
	Remove(string) error
	Events() <-chan nativeWatchEvent
	Close() error
}
