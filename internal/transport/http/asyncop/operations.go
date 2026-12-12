// Package asyncop tracks short-lived command results behind an authenticated
// handler. Only POST can start work; polling is always a read of a specific ID.
package asyncop

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"sync"
	"time"
)

var (
	ErrBusy    = errors.New("operation capacity reached")
	ErrExpired = errors.New("operation expired")
	ErrFailed  = errors.New("operation failed")
)

// Group belongs to one runtime and one operation kind. Results must be
// immutable and must not contain credentials, request bodies or live streams.
type Group[T any] struct {
	mu      sync.Mutex
	closed  bool
	running int
	jobs    map[string]*Job[T]
	wg      sync.WaitGroup
}

type Job[T any] struct {
	id      string
	shared  bool
	cancel  context.CancelFunc
	ready   chan struct{}
	result  T
	err     error
	expires time.Time
}

func (j *Job[T]) ID() string { return j.id }

// StartShared is for parameterless operations where concurrent callers want
// the same observation. Never reuse a completed job to answer a new POST.
func (g *Group[T]) StartShared(timeout time.Duration, run func(context.Context) (T, error)) (*Job[T], error) {
	return g.start(timeout, 1, true, run)
}

// Start runs one independent operation per submission. Credential-bearing
// probes must never join an in-flight request, even for the same endpoint.
func (g *Group[T]) Start(timeout time.Duration, limit int, run func(context.Context) (T, error)) (*Job[T], error) {
	return g.start(timeout, limit, false, run)
}

func (g *Group[T]) start(timeout time.Duration, limit int, shared bool, run func(context.Context) (T, error)) (*Job[T], error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return nil, ErrExpired
	}
	if g.jobs == nil {
		g.jobs = make(map[string]*Job[T])
	}
	if shared {
		for _, job := range g.jobs {
			if job.shared && job.expires.IsZero() {
				return job, nil
			}
		}
	}
	if g.running >= limit || len(g.jobs) >= 32 {
		return nil, ErrBusy
	}
	var token [16]byte
	rand.Read(token[:])
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	j := &Job[T]{shared: shared, id: hex.EncodeToString(token[:]), cancel: cancel, ready: make(chan struct{})}
	g.jobs[j.id] = j
	g.running++
	g.wg.Add(1)
	go func() {
		defer g.wg.Done()
		defer cancel()
		defer func() {
			if recover() != nil {
				j.err = ErrFailed
			}
			if ctx.Err() != nil {
				j.err = ctx.Err()
			}
			g.mu.Lock()
			defer g.mu.Unlock()
			g.running--
			j.expires = time.Now().Add(30 * time.Second)
			close(j.ready)
			if g.jobs[j.id] == j {
				id := j.id
				time.AfterFunc(30*time.Second, func() {
					g.mu.Lock()
					delete(g.jobs, id)
					g.mu.Unlock()
				})
			}
		}()
		j.result, j.err = run(ctx)
	}()
	return j, nil
}

func (g *Group[T]) Lookup(id string) *Job[T] {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.jobs[id]
}

// A canceled wait is not cancellation of an already accepted operation.
func (g *Group[T]) Wait(ctx context.Context, j *Job[T], wait time.Duration) (value T, pending bool, err error) {
	if j == nil {
		return value, false, ErrExpired
	}
	if wait > 0 {
		timer := time.NewTimer(wait)
		defer timer.Stop()
		select {
		case <-j.ready:
		case <-ctx.Done():
		case <-timer.C:
		}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.jobs[j.id] != j {
		return value, false, ErrExpired
	}
	if j.expires.IsZero() {
		return value, true, nil
	}
	if time.Now().After(j.expires) {
		return value, false, ErrExpired
	}
	return j.result, false, j.err
}

func (g *Group[T]) Clear() {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, j := range g.jobs {
		j.cancel()
	}
	clear(g.jobs)
}

func (g *Group[T]) Close() {
	g.mu.Lock()
	g.closed = true
	g.mu.Unlock()
	g.Clear()
	g.wg.Wait()
}
