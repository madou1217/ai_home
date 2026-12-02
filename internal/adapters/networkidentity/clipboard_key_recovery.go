package networkidentity

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"

	"github.com/madou1217/ai_home/core/network"
)

// RecoverClipboardKeyConflict advances only the existing trusted peer's local
// epoch, without changing its pinned identity or scopes. This is an explicit
// administrative retirement, not a remote abort or rollback. A matching
// pending commit, current stage, or locally aborted ID is required. Active
// generation and all exchange history remain intact. The receipt is committed
// atomically with trust; an exact retry at the resulting epoch is idempotent.
// Call through the owning Manager when it is running.
func (s *Store) RecoverClipboardKeyConflict(ctx context.Context, peer network.NodeID, expected uint64, id string) (epoch uint64, changed bool, err error) {
	if expected == 0 || expected >= 1<<62 {
		return 0, false, network.ErrEpoch
	}
	rawID, e := hex.DecodeString(id)
	if e != nil || len(rawID) != 16 || hex.EncodeToString(rawID) != id || id == "00000000000000000000000000000000" {
		return 0, false, ErrClipboardPeerKeyInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, false, err
	}
	defer tx.Rollback()
	trust, err := queryTrust(ctx, tx, peer)
	if err != nil {
		return 0, false, err
	}
	if trust.State != network.Trusted {
		return 0, false, network.ErrTrust
	}
	if !trust.AllowedServices[network.ClipboardSyncKeyService] {
		return 0, false, network.ErrService
	}
	if trust.Epoch == expected+1 {
		var prior uint64
		var exchange string
		err = tx.QueryRowContext(ctx, "SELECT prior_epoch,exchange_id FROM clipboard_key_recoveries WHERE node_id=?", peer).Scan(&prior, &exchange)
		if errors.Is(err, sql.ErrNoRows) {
			return 0, false, network.ErrEpoch
		}
		if err != nil {
			return 0, false, err
		}
		if prior != expected || exchange != id {
			return 0, false, network.ErrEpoch
		}
		if err = tx.Commit(); err != nil {
			return 0, false, err
		}
		return trust.Epoch, false, nil
	}
	if trust.Epoch != expected {
		return 0, false, network.ErrEpoch
	}
	aborted, err := clipboardExchangeHistory(ctx, tx, peer, id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, ErrClipboardPeerKeyMissing
	}
	if err != nil {
		return 0, false, err
	}
	c, err := readClipboardCommit(ctx, tx, peer)
	defer clear(c.Stage.Secret[:])
	pending := false
	if err == nil {
		if c.Stage.LocalEpoch == expected && c.State != network.ClipboardKeyCommitConfirmed {
			if c.Stage.ExchangeID != id {
				return 0, false, ErrClipboardKeyCommitPending
			}
			pending = true
		}
		if c.Stage.ExchangeID == id && c.State == network.ClipboardKeyCommitConfirmed {
			return 0, false, ErrClipboardKeyStageConflict
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return 0, false, err
	}
	stage, err := readClipboardStage(ctx, tx, peer)
	defer clear(stage.Secret[:])
	matching := false
	if err == nil {
		if stage.LocalEpoch == expected {
			if stage.ExchangeID != id {
				return 0, false, ErrClipboardKeyStageConflict
			}
			matching = true
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return 0, false, err
	}
	if !pending && !matching && aborted != expected {
		return 0, false, ErrClipboardKeyStageConflict
	}
	// A committed-but-unconfirmed journal may have no usable stage CAS;
	// recovery intentionally retires its epoch without reactivating the
	// prior key or resetting the active generation.
	trust.Epoch = expected + 1
	if err = network.ValidateTrustRecord(trust); err != nil {
		return 0, false, err
	}
	raw, err := json.Marshal(trust)
	if err != nil {
		return 0, false, err
	}
	r, err := tx.ExecContext(ctx, "UPDATE peer_trust SET record=?,epoch=? WHERE node_id=? AND epoch=?", raw, trust.Epoch, peer, expected)
	if err != nil {
		return 0, false, err
	}
	n, err := r.RowsAffected()
	if err != nil {
		return 0, false, err
	}
	if n != 1 {
		return 0, false, network.ErrEpoch
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO clipboard_key_recoveries(node_id,prior_epoch,exchange_id) VALUES(?,?,?)
ON CONFLICT(node_id) DO UPDATE SET prior_epoch=excluded.prior_epoch,exchange_id=excluded.exchange_id`, peer, expected, id)
	if err != nil {
		return 0, false, err
	}
	if err = tx.Commit(); err != nil {
		return 0, false, err
	}
	return trust.Epoch, true, nil
}
