package proxyserve

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"sync"
)

// A temporary listener has one owner (port) and one durable selection. An app
// can reuse any live port for its selection, but a restart must keep its port.
// Keep references to the same manager in both indexes, never a copy of a node.
type Pool struct {
	options    Options
	lifetime   sync.RWMutex
	mu         sync.Mutex
	busy       map[string]chan struct{}
	byPort     map[int]*Manager
	bySelector map[string]map[int]*Manager
}

func NewPool(options Options) *Pool {
	return &Pool{options: options, busy: make(map[string]chan struct{}), byPort: make(map[int]*Manager), bySelector: make(map[string]map[int]*Manager)}
}

func (pool *Pool) Ensure(ctx context.Context, selector string) (View, error) {
	return pool.ensure(ctx, selector, 0, false)
}

func (pool *Pool) EnsureOnPort(ctx context.Context, selector string, port int) (View, error) {
	return pool.ensure(ctx, selector, port, false)
}

func (pool *Pool) RestartOnPort(ctx context.Context, selector string, port int) (View, error) {
	if port <= 0 {
		return View{}, ErrSelectorInvalid
	}
	return pool.ensure(ctx, selector, port, true)
}

func (pool *Pool) removeLocked(selector string, port int) {
	delete(pool.byPort, port)
	delete(pool.bySelector[selector], port)
	if len(pool.bySelector[selector]) == 0 {
		delete(pool.bySelector, selector)
	}
}

// Serialize only equal selectors. A slow region probe must not hold the
// index lock or block unrelated nodes. Context cancellation also applies to
// callers waiting on another launch of the same selector.
func (pool *Pool) acquire(ctx context.Context, selector string) (func(), error) {
	for {
		pool.mu.Lock()
		ch := pool.busy[selector]
		if ch == nil {
			ch = make(chan struct{})
			pool.busy[selector] = ch
			pool.mu.Unlock()
			return func() { pool.mu.Lock(); delete(pool.busy, selector); close(ch); pool.mu.Unlock() }, nil
		}
		pool.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-ch:
		}
	}
}

func (pool *Pool) ensure(ctx context.Context, raw string, port int, restart bool) (View, error) {
	selector, err := pool.StableSelector(ctx, raw)
	if err != nil {
		return View{}, err
	}
	if selector == "" || port < 0 || port > 65535 {
		return View{}, ErrSelectorInvalid
	}
	pool.lifetime.RLock()
	defer pool.lifetime.RUnlock()
	release, err := pool.acquire(ctx, selector)
	if err != nil {
		return View{}, err
	}
	defer release()
	if err := ctx.Err(); err != nil {
		return View{}, err
	}
	pool.mu.Lock()
	if port == 0 {
		for existing, manager := range pool.bySelector[selector] {
			if view := manager.View(); view.Running && view.HTTPURL != "" {
				pool.mu.Unlock()
				return view, nil
			}
			pool.removeLocked(selector, existing)
		}
	}
	previous := pool.byPort[port]
	pool.mu.Unlock()
	if previous != nil {
		view := previous.View()
		if view.Running {
			if view.Selector != selector {
				return View{}, fmt.Errorf("端口 %d 属于其他代理入口，未重启", port)
			}
			if !restart {
				return view, nil
			}
			if err := previous.Stop(ctx); err != nil {
				return View{}, err
			}
		}
		pool.mu.Lock()
		if pool.byPort[port] == previous {
			pool.removeLocked(view.Selector, port)
		}
		pool.mu.Unlock()
	}
	// Let the kernel select and bind the port atomically. Do not free a
	// tentative port before the slow network probe or retry on a different
	// port when restoring an explicitly requested one.
	manager := NewManager(pool.options)
	view, err := manager.Start(ctx, Request{
		appEntry: true, Selector: selector, NoSocks: true,
		HTTPPort: port, ForceRandomPort: port == 0,
		KeepAlive: pool.options.PersistentAppEntries,
	})
	if err != nil {
		return View{}, err
	}
	actual := 0
	if u, err := url.Parse(view.HTTPURL); err == nil && u.Hostname() == "127.0.0.1" && u.Scheme == "http" && u.User == nil {
		actual, _ = strconv.Atoi(u.Port())
	}
	if !view.Running || view.Selector != selector || actual <= 0 || (port != 0 && actual != port) {
		_ = manager.Stop(context.Background())
		return View{}, ErrStartFailed
	}
	pool.mu.Lock()
	defer pool.mu.Unlock()
	if old := pool.byPort[actual]; old != nil {
		pool.removeLocked(old.View().Selector, actual)
	}
	if pool.bySelector[selector] == nil {
		pool.bySelector[selector] = make(map[int]*Manager)
	}
	pool.byPort[actual] = manager
	pool.bySelector[selector][actual] = manager
	return view, nil
}

func (pool *Pool) Stop(selector string) {
	selector = strings.TrimSpace(selector)
	pool.lifetime.RLock()
	defer pool.lifetime.RUnlock()
	release, _ := pool.acquire(context.Background(), selector)
	defer release()
	pool.stop(selector)
}

func (pool *Pool) stop(selector string) {
	pool.mu.Lock()
	list := pool.bySelector[selector]
	delete(pool.bySelector, selector)
	for port := range list {
		delete(pool.byPort, port)
	}
	pool.mu.Unlock()
	for _, manager := range list {
		_ = manager.Stop(context.Background())
	}
}

func (pool *Pool) StopAll() {
	pool.lifetime.Lock()
	defer pool.lifetime.Unlock()
	for selector := range pool.bySelector {
		pool.stop(selector)
	}
}
