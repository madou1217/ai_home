package chatruntime

import "time"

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
