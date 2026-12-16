package sshremote

import (
	"context"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

// sessionAhead holds at most one unused SSH session channel. No exec,
// environment, PTY, stdin or workspace data is sent speculatively. The
// existing transport owns (and on disconnect unblocks) every channel open.
type sessionAhead struct {
	mu       sync.Mutex
	next     chan *ssh.Session
	retiring chan struct{} // closed once CHANNEL_CLOSE is written on this transport
	demand   int           // real callers currently opening or claiming a channel
	disabled bool
}

// EnableSessionAhead overlaps the next channel open with a real command.
// It does not open a second connection or change PTY/forwarding behavior.
func (client *Client) EnableSessionAhead() {
	client.ahead.CompareAndSwap(nil, &sessionAhead{})
}

func (client *Client) openSession(ctx context.Context) (*ssh.Session, error) {
	a := client.ahead.Load()
	if a == nil {
		return client.client.NewSession()
	}
	// Transfer even an in-flight open to a real caller before admitting a
	// second one. Never compete with demand for the server's last slot.
	a.mu.Lock()
	// Keep a retiring channel ahead of all subsequent opens on the wire.
	// Neither waiting for it nor the network write itself holds the mutex.
	for a.retiring != nil {
		done := a.retiring
		a.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-done:
		}
		a.mu.Lock()
	}
	next := a.next
	a.next = nil
	a.demand++
	a.mu.Unlock()
	var session *ssh.Session
	var err error
	if next != nil {
		// Like NewSession, this is covered by the channel lease's stall guard.
		session = <-next
	}
	if session == nil {
		// A refused speculative open sent no command. Use the ordinary path
		// only before Start, never to retry an ambiguous dispatch.
		if err = ctx.Err(); err == nil {
			session, err = client.client.NewSession()
		}
	}
	a.mu.Lock()
	a.demand--
	if err == nil && ctx.Err() == nil && a.demand == 0 && !a.disabled && a.next == nil {
		a.next = make(chan *ssh.Session, 1)
		go a.prepare(client.client, a.next)
	}
	a.mu.Unlock()
	return session, err
}

func (a *sessionAhead) prepare(client *ssh.Client, next chan *ssh.Session) {
	session, err := client.NewSession()
	a.mu.Lock()
	defer a.mu.Unlock()
	if err != nil {
		// A server may accept just one session per connection.
		a.disabled = true
		if a.next == next {
			a.next = nil
		}
		close(next)
		return
	}
	next <- session
	if a.next == next {
		time.AfterFunc(15*time.Second, func() { a.expire(next) })
	}
}

// A nil slot disables speculation after a failed Start. Exactly one of the
// timer, the next caller or this shutdown owns the still-unused channel.
func (a *sessionAhead) expire(slot chan *ssh.Session) {
	a.mu.Lock()
	if slot == nil {
		a.disabled = true
		slot = a.next
	}
	if slot == nil || slot != a.next {
		a.mu.Unlock()
		return
	}
	a.next = nil
	a.retiring = make(chan struct{})
	a.mu.Unlock()
	go func() {
		if session := <-slot; session != nil {
			_ = session.Close()
		}
		a.mu.Lock()
		close(a.retiring)
		a.retiring = nil
		a.mu.Unlock()
	}()
}
