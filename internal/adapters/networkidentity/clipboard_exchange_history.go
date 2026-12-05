package networkidentity

import (
	"context"
	"database/sql"
	"errors"

	"github.com/madou1217/ai_home/core/network"
)

var (
	ErrClipboardExchangeReplay      = errors.New("clipboard_exchange_replay")
	ErrClipboardExchangeHistoryFull = errors.New("clipboard_exchange_history_full")
	ErrClipboardExchangeAborted     = errors.New("clipboard_exchange_aborted")
)

const clipboardExchangeHistoryPerPeer = 4096
const clipboardExchangeHistoryTotal = 65536

// Seed only records still present at upgrade time. Historical IDs already
// overwritten by an older binary cannot be reconstructed. Never clear or
// prune the ledger, including on revoke. Logical archival never removes an
// ID or changes lookup semantics. The ledger contains no key bytes.
func seedClipboardExchangeHistory(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var migrated int
	err = tx.QueryRowContext(ctx, "SELECT id FROM clipboard_exchange_history_migration WHERE id=1").Scan(&migrated)
	if err == nil {
		return tx.Commit()
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	for _, q := range []string{
		"INSERT OR IGNORE INTO clipboard_exchange_history(node_id,exchange_id) SELECT node_id,exchange_id FROM clipboard_peer_keys",
		"INSERT OR IGNORE INTO clipboard_exchange_history(node_id,exchange_id) SELECT node_id,exchange_id FROM clipboard_key_stages",
		"INSERT OR IGNORE INTO clipboard_exchange_history(node_id,exchange_id) SELECT node_id,exchange_id FROM clipboard_key_commits",
	} {
		if _, err = tx.ExecContext(ctx, q); err != nil {
			return err
		}
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO clipboard_exchange_history_migration(id) VALUES(1)"); err != nil {
		return err
	}
	return tx.Commit()
}

func clipboardExchangeHistory(ctx context.Context, tx identityTx, peer network.NodeID, id string) (uint64, error) {
	if v, hit, e := indexedExchange(ctx, tx, peer, id); e != nil {
		return 0, e
	} else if hit {
		if e := verifyIndexedExchange(ctx, tx, peer, id, v); e != nil {
			return 0, e
		}
		return uint64(v), nil
	}
	var epoch uint64
	err := tx.QueryRowContext(ctx, "SELECT aborted_epoch FROM clipboard_exchange_history WHERE node_id=? AND exchange_id=?", peer, id).Scan(&epoch)
	return epoch, err
}

// Reserve once, in the same writer transaction as the new stage or legacy
// active record. Reject every previous ID, even if its secret was replaced
// or its trust epoch changed. Capacity exhaustion fails closed.
func reserveClipboardExchange(ctx context.Context, tx identityTx, peer network.NodeID, id string) error {
	if e := rejectIndexedExchangeReserve(ctx, tx, peer, id); e != nil {
		return e
	}
	_, err := clipboardExchangeHistory(ctx, tx, peer, id)
	if err == nil {
		return ErrClipboardExchangeReplay
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	var perPeer, total int
	if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM clipboard_exchange_history WHERE archived=0 AND node_id=?", peer).Scan(&perPeer); err != nil {
		return err
	}
	if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM clipboard_exchange_history WHERE archived=0").Scan(&total); err != nil {
		return err
	}
	if perPeer >= clipboardExchangeHistoryPerPeer || total >= clipboardExchangeHistoryTotal {
		return ErrClipboardExchangeHistoryFull
	}
	_, err = tx.ExecContext(ctx, "INSERT OR ABORT INTO clipboard_exchange_history(node_id,exchange_id) VALUES(?,?)", peer, id)
	return err
}

func checkClipboardExchangeHistory(ctx context.Context, tx identityTx, peer network.NodeID, id string) error {
	epoch, err := clipboardExchangeHistory(ctx, tx, peer, id)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrClipboardPeerKeyInvalid
	}
	if err != nil {
		return err
	}
	if epoch != 0 {
		return ErrClipboardExchangeAborted
	}
	return nil
}

// AbortClipboardKeyStage irreversibly retires one exact local candidate.
// A locally explicit abort is permitted only before preparation; a prepared,
// committed or confirmed matching journal cannot be undone. An interrupted
// two-endpoint abort may be retried using the same ID and epoch. No active
// key is changed, no generation is rolled back, and no secret is returned.
func (s *Store) AbortClipboardKeyStage(ctx context.Context, peer network.NodeID, epoch uint64, id string) error {
	tx, err := s.db.BeginTx(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = clipboardKeyTrust(ctx, tx, peer, epoch); err != nil {
		return err
	}
	aborted, err := clipboardExchangeHistory(ctx, tx, peer, id)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrClipboardPeerKeyMissing
	}
	if err != nil {
		return err
	}
	if aborted != 0 {
		if aborted != epoch {
			return network.ErrEpoch
		}
		return tx.Commit()
	}
	c, err := readClipboardCommit(ctx, tx, peer)
	defer clear(c.Stage.Secret[:])
	if err == nil {
		if c.Stage.ExchangeID == id || (c.Stage.LocalEpoch == epoch && c.State != network.ClipboardKeyCommitConfirmed) {
			return ErrClipboardKeyCommitPending
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	k, err := readClipboardStage(ctx, tx, peer)
	defer clear(k.Secret[:])
	if errors.Is(err, sql.ErrNoRows) {
		return ErrClipboardPeerKeyMissing
	}
	if err != nil {
		return err
	}
	if k.LocalEpoch != epoch {
		return network.ErrEpoch
	}
	if k.ExchangeID != id {
		return ErrClipboardKeyStageConflict
	}
	// Expired stages can be explicitly retired as well. Trust and exact
	// identity are checked, not a deadline that would strand cleanup.
	r, err := tx.ExecContext(ctx, "UPDATE clipboard_exchange_history SET aborted_epoch=? WHERE node_id=? AND exchange_id=? AND aborted_epoch=0", epoch, peer, id)
	if err != nil {
		return err
	}
	n, err := r.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrClipboardKeyStageConflict
	}
	r, err = tx.ExecContext(ctx, "DELETE FROM clipboard_key_stages WHERE node_id=? AND exchange_id=? AND local_epoch=?", peer, id, epoch)
	if err != nil {
		return err
	}
	n, err = r.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrClipboardKeyStageConflict
	}
	return tx.Commit()
}
