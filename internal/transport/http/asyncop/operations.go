// Package asyncop tracks short-lived results behind an authenticated handler.
// Only POST can start a mutation. Polling always reads a specific ID.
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
	scopes  map[string]context.CancelFunc
	running int
	jobs    map[string]*Job[T]
	wg      sync.WaitGroup
}

type Job[T any] struct {
	id      string
	scope   string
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
	return g.start("", "", timeout, 1, true, time.Time{}, run)
}

// Start runs one independent operation per submission. Credential-bearing
// probes must never join an in-flight request, even for the same endpoint.
func (g *Group[T]) Start(timeout time.Duration, limit int, run func(context.Context) (T, error)) (*Job[T], error) {
	return g.start("", "", timeout, limit, false, time.Time{}, run)
}

// StartScoped binds a command to its resource. Reject, rather than join or
// queue, another command for that resource while the first is still running.
func (g *Group[T]) StartScoped(scope string, timeout time.Duration, limit int, run func(context.Context) (T, error)) (*Job[T], error) {
	if scope == "" {
		return nil, ErrExpired
	}
	return g.start(scope, scope, timeout, limit, false, time.Time{}, run)
}

// StartRead binds the receipt, not the admission slot. Two tabs reading the
// same path independently must neither reject each other nor share file data.
func (g *Group[T]) StartRead(scope string, timeout time.Duration, limit int, run func(context.Context) (T, error)) (*Job[T], error) {
	return g.StartReadUntil(scope, timeout, limit, time.Time{}, run)
}

// StartReadUntil also caps a read receipt's lifetime at an absolute freshness
// deadline. Polling cannot extend it. A zero deadline keeps normal retention.
func (g *Group[T]) StartReadUntil(scope string, timeout time.Duration, limit int, freshUntil time.Time, run func(context.Context) (T, error)) (*Job[T], error) {
	if scope == "" || (!freshUntil.IsZero() && !time.Now().Before(freshUntil)) {
		return nil, ErrExpired
	}
	return g.start(scope, "", timeout, limit, false, freshUntil, run)
}

// RunScoped shares admission and shutdown with deferred commands, but the
// caller still owns cancellation and the result is never stored for polling.
func (g *Group[T]) RunScoped(ctx context.Context, scope string, limit int, run func(context.Context) (T, error)) (value T, err error) {
	if scope == "" {
		return value, ErrExpired
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	g.mu.Lock()
	err = g.admit(scope, limit, cancel)
	g.mu.Unlock()
	if err != nil {
		return value, err
	}
	defer g.wg.Done()
	defer func() {
		g.mu.Lock()
		delete(g.scopes, scope)
		g.running--
		g.mu.Unlock()
	}()
	return run(ctx)
}

// Caller holds g.mu. An active scope is released only after the worker exits,
// even if its receipt was invalidated in the meantime.
func (g *Group[T]) admit(scope string, limit int, cancel context.CancelFunc) error {
	if g.closed {
		return ErrExpired
	}
	if g.running >= limit || g.scopes[scope] != nil {
		return ErrBusy
	}
	if scope != "" {
		if g.scopes == nil {
			g.scopes = make(map[string]context.CancelFunc)
		}
		g.scopes[scope] = cancel
	}
	g.running++
	g.wg.Add(1)
	return nil
}

func (g *Group[T]) start(scope, admission string, timeout time.Duration, limit int, shared bool, freshUntil time.Time, run func(context.Context) (T, error)) (*Job[T], error) {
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
	if len(g.jobs) >= 32 {
		return nil, ErrBusy
	}
	var token [16]byte
	rand.Read(token[:])
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	if err := g.admit(admission, limit, cancel); err != nil {
		cancel()
		return nil, err
	}
	j := &Job[T]{scope: scope, shared: shared, id: hex.EncodeToString(token[:]), cancel: cancel, ready: make(chan struct{})}
	g.jobs[j.id] = j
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
			delete(g.scopes, admission)
			g.running--
			j.expires = time.Now().Add(30 * time.Second)
			if !freshUntil.IsZero() && freshUntil.Before(j.expires) {
				j.expires = freshUntil
			}
			close(j.ready)
			if g.jobs[j.id] == j {
				id := j.id
				time.AfterFunc(time.Until(j.expires), func() {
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
	return g.LookupScoped("", id)
}

// Forget releases a completed inline reply whose ID was never published.
// Running work must retain its admission slot and remain observable.
func (g *Group[T]) Forget(j *Job[T]) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if j != nil && !j.expires.IsZero() && g.jobs[j.id] == j {
		delete(g.jobs, j.id)
	}
}

func (g *Group[T]) LookupScoped(scope, id string) *Job[T] {
	g.mu.Lock()
	defer g.mu.Unlock()
	job := g.jobs[id]
	if job == nil || job.scope != scope {
		return nil
	}
	return job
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
	for _, cancel := range g.scopes {
		cancel()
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

// Running includes workers whose receipts have been forgotten or invalidated.
func (g *Group[T]) Running() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.running != 0
}
