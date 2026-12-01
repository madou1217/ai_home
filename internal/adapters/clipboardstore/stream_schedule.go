package clipboardstore

import (
	"sort"
	"sync"
)

// streamIntentSchedule provides fair rotation over pending stream digests.
//
// The cursor lives only in this live Store process: there is no durable
// fairness state, so a restart simply begins again at the first digest.
type streamIntentSchedule struct {
	mu    sync.Mutex
	after string
}

// next returns the pending digests in rotation order, starting with the first
// digest strictly greater than the previously chosen first digest. When the
// cursor has passed the last digest the order wraps to the smallest one.
//
// Only the first digest of the returned slice advances the cursor, so a sweep
// that fails partway through still lets the remaining digests lead on later
// calls: every stable pending digest becomes first within N calls.
func (s *streamIntentSchedule) next(pending map[string]bool) []string {
	digests := make([]string, 0, len(pending))
	for digest, ok := range pending {
		if ok {
			digests = append(digests, digest)
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if len(digests) == 0 {
		s.after = ""
		return nil
	}

	sort.Strings(digests)

	start := sort.SearchStrings(digests, s.after)
	for start < len(digests) && digests[start] <= s.after {
		start++
	}
	if start >= len(digests) {
		start = 0
	}

	rotated := make([]string, 0, len(digests))
	rotated = append(rotated, digests[start:]...)
	rotated = append(rotated, digests[:start]...)

	s.after = rotated[0]
	return rotated
}
