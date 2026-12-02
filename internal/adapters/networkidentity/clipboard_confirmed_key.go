package networkidentity

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/madou1217/ai_home/core/network"
)

// GetConfirmedClipboardKey is the strict device-only E2EE key source. Unlike
// the legacy active-key reader, it requires a bilateral confirmed journal
// with matching active key and complete two-endpoint epoch/generation data.
func (s *Store) GetConfirmedClipboardKey(ctx context.Context, peer network.NodeID) (result network.ClipboardKeyStage, err error) {
	defer func() {
		if e := ctx.Err(); e != nil {
			err = e
		}
		if err != nil {
			clear(result.Secret[:])
			result = network.ClipboardKeyStage{}
		}
	}()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return result, err
	}
	defer tx.Rollback()
	c, err := readClipboardCommit(ctx, tx, peer)
	defer clear(c.Stage.Secret[:])
	if errors.Is(err, sql.ErrNoRows) {
		return result, ErrClipboardPeerKeyMissing
	}
	if err != nil {
		return result, err
	}
	if c.State != network.ClipboardKeyCommitConfirmed {
		return result, ErrClipboardKeyCommitPending
	}
	if err = checkClipboardCommit(ctx, tx, c); err != nil {
		return result, err
	}
	if err = tx.Commit(); err != nil {
		return result, err
	}
	if c.Stage.ExpiresAt <= time.Now().Unix() {
		return result, ErrClipboardPeerKeyExpired
	}
	return c.Stage, nil
}
