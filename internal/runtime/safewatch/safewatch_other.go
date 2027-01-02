//go:build !darwin

// Package safewatch provides the filesystem watcher used by AIH runtime
// components. On non-darwin platforms it delegates to fsnotify (inotify /
// ReadDirectoryChangesW). On darwin it uses a single-loop kqueue
// implementation that avoids fsnotify's kqueue fd leaks and concurrent
// close/reuse races.
package safewatch

import "github.com/fsnotify/fsnotify"

// Watcher mirrors the fsnotify.Watcher fields and methods used by callers.
type Watcher struct {
	Events chan fsnotify.Event
	Errors chan error
	inner  *fsnotify.Watcher
}

// NewWatcher creates a watcher with a buffered event queue.
func NewWatcher() (*Watcher, error) {
	inner, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}
	return &Watcher{Events: inner.Events, Errors: inner.Errors, inner: inner}, nil
}

// NewBufferedWatcher creates a watcher whose Events channel holds size items.
func NewBufferedWatcher(size int) (*Watcher, error) {
	inner, err := fsnotify.NewBufferedWatcher(uint(size))
	if err != nil {
		return nil, err
	}
	return &Watcher{Events: inner.Events, Errors: inner.Errors, inner: inner}, nil
}

func (w *Watcher) Add(path string) error    { return w.inner.Add(path) }
func (w *Watcher) Remove(path string) error { return w.inner.Remove(path) }
func (w *Watcher) Close() error             { return w.inner.Close() }
