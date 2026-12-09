package clipboardruntime

import (
	"context"
	"sync"
)

// LaneLimiter bounds the total number of chunk requests across every active
// package. Capacity is adjustable from WebUI settings without restarting a
// transfer already in flight.
type LaneLimiter struct {
	mu       sync.Mutex
	capacity int
	active   int
	wake     chan struct{}
}

func NewLaneLimiter(capacity int) *LaneLimiter {
	if capacity < 1 {
		capacity = 1
	}
	return &LaneLimiter{capacity: capacity, wake: make(chan struct{})}
}

func (l *LaneLimiter) broadcastLocked() {
	if l.wake != nil {
		close(l.wake)
	}
	l.wake = make(chan struct{})
}

func (l *LaneLimiter) SetCapacity(capacity int) {
	if l == nil || capacity < 1 {
		return
	}
	l.mu.Lock()
	l.capacity = capacity
	l.broadcastLocked()
	l.mu.Unlock()
}

func (l *LaneLimiter) Acquire(ctx context.Context) error {
	if l == nil {
		return nil
	}
	for {
		l.mu.Lock()
		if l.active < l.capacity {
			l.active++
			l.mu.Unlock()
			return nil
		}
		waitCh := l.wake
		if waitCh == nil {
			waitCh = make(chan struct{})
			l.wake = waitCh
		}
		l.mu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-waitCh:
		}
	}
}

func (l *LaneLimiter) Release() {
	if l == nil {
		return
	}
	l.mu.Lock()
	if l.active > 0 {
		l.active--
		l.broadcastLocked()
	}
	l.mu.Unlock()
}
