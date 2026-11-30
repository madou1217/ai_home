package remoteworkspace

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

// WatchScope binds a consumer's checkpoint to the exact authority root.
// A checkpoint is not a permission grant and contains no credentials.
type WatchScope struct {
	WorkspaceID  string `json:"workspaceId"`
	RootIdentity string `json:"rootIdentity"`
}
type WatchCursor struct {
	Scope      WatchScope `json:"scope"`
	Source     string     `json:"source"`
	Generation string     `json:"generation"`
	Sequence   uint64     `json:"sequence"`
}
type WatchPoll func(context.Context, p.MountWatchRequest) (p.MountWatchResult, error)

// WatchDelivery is a copy of one bounded result. The private receipt ties
// acknowledgement to the exact subscription and outstanding delivery.
type WatchDelivery struct {
	Result  p.MountWatchResult
	receipt *watchReceipt
}
type watchReceipt struct {
	result p.MountWatchResult
}

// WatchSubscription is a single-consumer at-least-once stream. At most
// one batch is pending. No read-ahead or event fabrication. Next returns
// the same pending delivery until Acknowledge succeeds. After an outage
// the next call polls from the last acknowledged cursor, not the latest
// cursor or an inferred filesystem state.
type WatchSubscription struct {
	ctx            context.Context
	cancel         context.CancelFunc
	poll           WatchPoll
	requiredSource string
	mu             sync.Mutex
	cursor         WatchCursor
	pending        *watchReceipt
}

func validWatchSource(source string) bool {
	switch source {
	case "", p.WatchSourceDarwin, p.WatchSourceLinuxInotify, p.WatchSourceWindows:
		return true
	default:
		return false
	}
}
func newWatchSubscription(ctx context.Context, scope WatchScope, resume *WatchCursor, required string, poll WatchPoll, release func()) (*WatchSubscription, error) {
	success := false
	defer func() {
		if !success && release != nil {
			release()
		}
	}()
	if ctx == nil || poll == nil || scope.WorkspaceID == "" || scope.RootIdentity == "" || len(scope.RootIdentity) > 256 || !validWatchSource(required) {
		return nil, errors.New("valid root-bound watch scope required")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cursor := WatchCursor{Scope: scope}
	if resume != nil {
		cursor = *resume
		if cursor.Scope != scope || !validWatchSource(cursor.Source) || len(cursor.Generation) > 128 || strings.ContainsRune(cursor.Generation, 0) || (cursor.Generation == "" && (cursor.Sequence != 0 || cursor.Source != "")) || (required != "" && cursor.Generation != "" && cursor.Source != required) {
			return nil, errors.New("watch checkpoint scope or source differs")
		}
	}
	lifetime, cancel := context.WithCancel(ctx)
	s := &WatchSubscription{ctx: lifetime, cancel: cancel, poll: poll, requiredSource: required, cursor: cursor}
	if release != nil {
		context.AfterFunc(lifetime, release)
	}
	success = true
	return s, nil
}
func cloneWatchResult(result p.MountWatchResult) p.MountWatchResult {
	result.Events = slices.Clone(result.Events)
	for i := range result.Events {
		result.Events[i].Kinds = slices.Clone(result.Events[i].Kinds)
	}
	return result
}
func (s *WatchSubscription) Next(ctx context.Context, wait time.Duration) (WatchDelivery, error) {
	var delivery WatchDelivery
	if ctx == nil || wait < 0 || wait > 2*time.Second {
		return delivery, errors.New("invalid watch polling budget")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return delivery, err
	}
	if err := s.ctx.Err(); err != nil {
		return delivery, err
	}
	if s.pending != nil {
		return WatchDelivery{Result: cloneWatchResult(s.pending.result), receipt: s.pending}, nil
	}
	scoped, stop := scopedPTYContext(ctx, s.ctx)
	defer stop()
	req := p.MountWatchRequest{Generation: s.cursor.Generation, After: s.cursor.Sequence, WaitMS: int(wait.Milliseconds())}
	result, err := s.poll(scoped, req)
	if err != nil {
		return delivery, err
	}
	if err = scoped.Err(); err != nil {
		return delivery, err
	}
	if err = p.ValidateMountWatchResult(req, result); err != nil {
		return delivery, err
	}
	if s.requiredSource != "" && result.Source != s.requiredSource {
		return delivery, errors.New("authority watch source differs from required source")
	}
	if !result.Reset && s.cursor.Generation != "" && s.cursor.Source != result.Source {
		return delivery, errors.New("watch source changed without reset")
	}
	// Never expose our immutable pending checkpoint to consumer mutation.
	receipt := &watchReceipt{result: cloneWatchResult(result)}
	s.pending = receipt
	return WatchDelivery{Result: cloneWatchResult(result), receipt: receipt}, nil
}

// Acknowledge advances only after the caller has applied the batch.
// A reset additionally requires an explicit completed rescan/invalidation
// acknowledgement. A reset is not a native filesystem event, and a
// continuing unhealthy source can issue another reset immediately.
func (s *WatchSubscription) Acknowledge(delivery WatchDelivery, resetHandled bool) (WatchCursor, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ctx.Err(); err != nil {
		return s.cursor, err
	}
	if s.pending == nil || delivery.receipt != s.pending {
		return s.cursor, errors.New("watch delivery is not pending on this subscription")
	}
	result := s.pending.result
	if result.Reset && !resetHandled {
		return s.cursor, errors.New("watch reset must be handled before acknowledgement")
	}
	s.cursor.Source, s.cursor.Generation, s.cursor.Sequence = result.Source, result.Generation, result.Sequence
	s.pending = nil
	return s.cursor, nil
}
func (s *WatchSubscription) Cursor() WatchCursor {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cursor
}

// Close cancels outstanding polling; the last acknowledged cursor can be
// persisted by the caller and used on a later matching root-bound mount.
func (s *WatchSubscription) Close() { s.cancel() }
