package inferencegateway

import (
	"context"
	"errors"
)

var ErrThinkingContinuityConflict = errors.New("conflicting thinking continuity record")

// ThinkingContinuityRecord contains only an encrypted opaque payload and
// keyed digests. Storage adapters must never receive bearer credentials.
type ThinkingContinuityRecord struct {
	Key        [32]byte
	Digest     [32]byte
	Ciphertext []byte
	ExpiresMS  int64
}

// ThinkingContinuityStore atomically quarantines conflicting records and
// renews a set only when every digest still matches and is unexpired.
type ThinkingContinuityStore interface {
	ReadThinkingContinuity(context.Context, [32]byte, int64) (ThinkingContinuityRecord, bool, error)
	WriteThinkingContinuity(context.Context, ThinkingContinuityRecord, int64) error
	RenewThinkingContinuity(context.Context, map[[32]byte][32]byte, int64, int64) (bool, error)
}

type unsignedDeepSeekContextKey struct{}

// WithUnsignedDeepSeekThinking only enables the compatibility intent within
// a strict account scope. The upstream adapter still checks the actual endpoint.
func WithUnsignedDeepSeekThinking(ctx context.Context) (context.Context, error) {
	if !StrictPinnedAccount(ctx) {
		return nil, ErrInvalidPinnedAccount
	}
	return context.WithValue(ctx, unsignedDeepSeekContextKey{}, true), nil
}

func UnsignedDeepSeekThinking(ctx context.Context) bool {
	if ctx == nil || !StrictPinnedAccount(ctx) {
		return false
	}
	value, _ := ctx.Value(unsignedDeepSeekContextKey{}).(bool)
	return value
}
