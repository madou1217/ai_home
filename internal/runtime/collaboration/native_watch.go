package collaboration

import (
	"context"
	"encoding/json"
	"io"
	"time"
)

type nativeEvent struct {
	Type     string          `json:"type"`
	Identity *NativeIdentity `json:"identity,omitempty"`
	Messages *[]Message      `json:"messages,omitempty"`
}

// WatchNative runs inside a harness-owned child. The stdin pipe is its lifetime
// signal; EOF releases ownership. A crash also releases the OS process lock.
// The DB lease is renewed before exposing messages and expires after a crash.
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
	enc := json.NewEncoder(out)
	if err = enc.Encode(nativeEvent{Type: "ready", Identity: &n}); err != nil {
		return err
	}
	ticker := time.NewTicker(750 * time.Millisecond)
	defer ticker.Stop()
	var previous string
	for {
		if ctx.Err() != nil {
			return nil
		}
		op, stop := context.WithTimeout(ctx, 6*time.Second)
		err = s.renewNative(op, m, n)
		var messages []Message
		if err == nil {
			messages, err = s.Inbox(op, m)
		}
		stop()
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			return err
		}
		raw, err := json.Marshal(messages)
		if err != nil {
			return err
		}
		if string(raw) != previous {
			if err = enc.Encode(nativeEvent{Type: "inbox", Messages: &messages}); err != nil {
				return err
			}
			previous = string(raw)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}
