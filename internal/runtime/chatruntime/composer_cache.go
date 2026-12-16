package chatruntime

import (
	"context"
	"time"
)

type composerCacheEntry struct {
	accountRef string
	updatedAt  time.Time
	value      map[string]any
}

type composerFlight struct {
	accountRef string
	done       chan struct{}
	val        map[string]any
	err        error
}

// ReadComposerCatalog 读取（并短时缓存/去重）会话可用模型与推理强度目录。
func (s *Service) ReadComposerCatalog(ctx context.Context, sessionID string) (map[string]any, error) {
	if s.recovery != nil {
		if err := s.recovery.WaitForSession(ctx, sessionID); err != nil {
			return nil, err
		}
	}
	sess, err := s.publisher.RequireSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}

	s.composerMu.Lock()
	if cached, ok := s.composerCache[sessionID]; ok && cached.accountRef == sess.ExecutionAccountRef &&
		time.Since(cached.updatedAt) < composerCatalogCacheTTL {
		s.composerMu.Unlock()
		return CloneMap(cached.value), nil
	}
	if flight, ok := s.composerTasks[sessionID]; ok && flight.accountRef == sess.ExecutionAccountRef {
		s.composerMu.Unlock()
		select {
		case <-flight.done:
			return CloneMap(flight.val), flight.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	// Keep at most one published flight per session. A different account replaces
	// the slot; the old reader may finish for its waiters but cannot publish.
	flight := &composerFlight{accountRef: sess.ExecutionAccountRef, done: make(chan struct{})}
	s.composerTasks[sessionID] = flight
	s.composerMu.Unlock()

	cat, err := s.readSessionComposer(ctx, sess)
	var val map[string]any
	if err == nil {
		val = CloneMap(cat)
		if val == nil {
			val = map[string]any{}
		}
		val["sessionId"] = sess.SessionID
	}

	s.composerMu.Lock()
	if err == nil && !s.composerClosed && s.composerTasks[sessionID] == flight {
		s.composerCache[sessionID] = composerCacheEntry{accountRef: flight.accountRef, updatedAt: time.Now(), value: val}
		if s.composerTimer == nil {
			s.composerTimer = time.AfterFunc(composerCatalogCacheTTL, s.expireComposerCatalogs)
		}
	}
	if s.composerTasks[sessionID] == flight {
		delete(s.composerTasks, sessionID)
	}
	flight.val = val
	flight.err = err
	close(flight.done)
	s.composerMu.Unlock()

	if err != nil {
		return nil, err
	}
	return CloneMap(val), nil
}

func (s *Service) readSessionComposer(ctx context.Context, sess *Session) (map[string]any, error) {
	// The built-in Chat catalog is a gateway read. Resolve it against the
	// same persisted account as the flight, not an actor being replaced by
	// a simultaneous account switch. Native and custom drivers own their catalogs.
	if IsChatSession(sess) && s.opts.DriverRegistry == nil {
		return s.readGatewayComposer(ctx, sess)
	}
	actor, err := s.actors.Acquire(ctx, sess, nil)
	if err != nil {
		return nil, err
	}
	// Acquire can join an older per-session driver initialization or return
	// an active actor. Never label that driver's models with another account.
	if actor.accountRef != sess.ExecutionAccountRef {
		return nil, NewError("chat_execution_credential_change_conflict", 409, nil)
	}
	return actor.ReadComposerCatalog(ctx)
}

func (s *Service) readGatewayComposer(ctx context.Context, sess *Session) (map[string]any, error) {
	cat, err := s.modelResolver.ReadComposerCatalog(ctx, sess)
	if err != nil {
		return nil, err
	}
	return map[string]any{"models": cat.Models, "defaultModel": cat.DefaultModel}, nil
}

// expireComposerCatalogs releases expired catalogs even when their sessions are never read again.
// A single timer serves all cached sessions and stops when the cache becomes empty.
func (s *Service) expireComposerCatalogs() {
	s.composerMu.Lock()
	defer s.composerMu.Unlock()
	s.composerTimer = nil
	if s.composerClosed {
		return
	}

	now := time.Now()
	delay := composerCatalogCacheTTL
	for sessionID, entry := range s.composerCache {
		remaining := entry.updatedAt.Add(composerCatalogCacheTTL).Sub(now)
		if remaining <= 0 {
			delete(s.composerCache, sessionID)
			continue
		}
		if remaining < delay {
			delay = remaining
		}
	}
	if len(s.composerCache) == 0 {
		s.composerCache = make(map[string]composerCacheEntry)
		return
	}
	s.composerTimer = time.AfterFunc(delay, s.expireComposerCatalogs)
}
