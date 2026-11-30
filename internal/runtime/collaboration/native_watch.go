package collaboration

import (
	"context"
	"encoding/json"
	"io"
	"time"

	"github.com/fsnotify/fsnotify"
)

type nativeEvent struct {
	Type     string          `json:"type"`
	Identity *NativeIdentity `json:"identity,omitempty"`
	Messages *[]Message      `json:"messages,omitempty"`
}

const (
	heartbeatInterval      = 2 * time.Second
	reconciliationInterval = 5 * time.Second
)

// WatchNative runs inside a harness-owned child. The stdin pipe is its lifetime
// signal; EOF releases ownership. A crash also releases the OS process lock.
// The database is reconciled on notifications and periodically in case a
// notification is lost. Heartbeats are independent of inbox traffic.
func (s *Store) WatchNative(ctx context.Context, m Member, sessionID string, in io.Reader, out io.Writer) error {
	lock, err := s.lockNative(m)
	if err != nil {
		return err
	}
	defer lock.Close()
	n, err := s.beginNative(ctx, m, sessionID)
	if err != nil {
		return err
	}
	defer func() {
		c, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		s.endNative(c, m, n)
	}()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() { _, _ = io.Copy(io.Discard, in); cancel() }()

	// Register the watch before taking the initial snapshot: a commit racing the
	// snapshot either appears in it or causes a subsequent wake.
	watcher, _ := s.watchInboxChanges()
	var events <-chan fsnotify.Event
	var watchErrors <-chan error
	if watcher != nil {
		defer watcher.Close()
		events, watchErrors = watcher.Events, watcher.Errors
	}
	enc := json.NewEncoder(out)
	if err = enc.Encode(nativeEvent{Type: "ready", Identity: &n}); err != nil {
		return err
	}

	heartbeat := time.NewTicker(heartbeatInterval)
	defer heartbeat.Stop()
	reconcile := time.NewTicker(reconciliationInterval)
	defer reconcile.Stop()
	var previous string
	refresh := func() error {
		op, stop := context.WithTimeout(ctx, 3*time.Second)
		defer stop()
		if err := s.authorizeEndpoint(op, m, &n); err != nil {
			return err
		}
		messages, err := s.Inbox(op, m)
		if err != nil {
			return err
		}
		raw, err := json.Marshal(messages)
		if err != nil {
			return err
		}
		if string(raw) == previous {
			return nil
		}
		if err = enc.Encode(nativeEvent{Type: "inbox", Messages: &messages}); err != nil {
			return err
		}
		previous = string(raw)
		return nil
	}
	if err = refresh(); err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return err
	}
	for {
		var refreshNeeded bool
		select {
		case <-ctx.Done():
			return nil
		case <-heartbeat.C:
			op, stop := context.WithTimeout(ctx, 3*time.Second)
			err = s.renewNative(op, m, n)
			stop()
			if ctx.Err() != nil {
				return nil
			}
			if err != nil {
				return err
			}
		case <-reconcile.C:
			refreshNeeded = true
		case event, ok := <-events:
			if !ok {
				events = nil
				watchErrors = nil
				continue
			}
			refreshNeeded = isInboxSignal(event)
		case _, ok := <-watchErrors:
			if !ok {
				events = nil
				watchErrors = nil
				continue
			}
			refreshNeeded = true
		}
		if refreshNeeded {
			if err = refresh(); err != nil {
				if ctx.Err() != nil {
					return nil
				}
				return err
			}
		}
	}
}
