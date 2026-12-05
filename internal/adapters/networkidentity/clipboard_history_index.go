package networkidentity

import (
	"context"
	"database/sql"
	"errors"
	"strconv"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
	"github.com/madou1217/ai_home/core/network"
)

// This is a positive-only historical veto. A bound receipt snapshot
// may predate later exchange, confirmation, disposition or outbox
// classifications. Never interpret a miss as complete current history.
var ErrHistoryIndex = errors.New("clipboard_external_history_index_conflict")

type confirmedIndexEntry struct{ le, pe, lg, pg, expiry int64 }
type outboxIndexEntry struct {
	seq, epoch, expiry         int64
	digest                     [32]byte
	state                      string
	attempts, revision, cursor int64
	reason                     string
}
type historyIndex struct {
	disk                 *runtimeHistoryDisk
	segmented            bool
	migratedOutbox       bool
	outboxByIssuer       map[string][]externalOutboxRow
	outboxSequences      map[int64]struct{}
	outboxHigh           int64
	migratedExchanges    bool
	migratedDispositions bool
	exchange             map[[2]string]int64
	confirmed            map[[2]string]confirmedIndexEntry
	disposition          map[[2]string][32]byte
	outbox               map[[2]string]outboxIndexEntry
}

func historyForTx(tx identityTx) *historyIndex {
	if t, ok := tx.(*runtimeIdentityTx); ok {
		return t.history
	}
	return nil
}

func (h *historyIndex) collect(kind int, v []any) error {
	if kind == 3 {
		return nil
	}
	if kind == 0 {
		k := [2]string{v[0].(string), strconv.FormatInt(v[1].(int64), 10)}
		if h.disposition == nil {
			h.disposition = make(map[[2]string][32]byte)
		}
		sum, e := historyDispositionDigest(v)
		if e != nil {
			return e
		}
		h.disposition[k] = sum
		return nil
	}
	k := [2]string{v[0].(string), v[1].(string)}
	switch kind {
	case 1:
		// The parser already owns the bounded exchange membership map.
	case 2:
		if h.confirmed == nil {
			h.confirmed = make(map[[2]string]confirmedIndexEntry)
		}
		h.confirmed[k] = confirmedEntry(v)
	case 4:
		if h.outbox == nil {
			h.outbox = make(map[[2]string]outboxIndexEntry)
		}
		h.outbox[k] = outboxEntry(v)
	}
	return nil
}
func confirmedEntry(v []any) confirmedIndexEntry {
	return confirmedIndexEntry{v[2].(int64), v[3].(int64), v[4].(int64), v[5].(int64), v[6].(int64)}
}
func outboxEntry(v []any) outboxIndexEntry {
	x := outboxIndexEntry{seq: v[2].(int64), epoch: v[3].(int64), expiry: v[4].(int64), state: v[6].(string), attempts: v[7].(int64), revision: v[8].(int64), cursor: v[9].(int64), reason: v[10].(string)}
	copy(x.digest[:], v[5].([]byte))
	return x
}
func indexedExchange(ctx context.Context, tx identityTx, peer network.NodeID, id string) (int64, bool, error) {
	return historyForTx(tx).exchangeValue(ctx, string(peer), id)
}
func indexedDisposition(ctx context.Context, tx identityTx, issuer network.NodeID, cursor int64) (bool, error) {
	return historyForTx(tx).dispositionValue(ctx, string(issuer), cursor)
}
func indexedOutbox(ctx context.Context, tx identityTx, issuer network.NodeID, id string) (outboxIndexEntry, bool, error) {
	return historyForTx(tx).outboxValue(ctx, string(issuer), id)
}

// Count all original predicate matches (including a possible unexpected
// collation alias) and require exactly one byte-exact typed tuple.
// No external hit can authorize a new key, receipt, cursor or send.
func checkHistoryTuple(ctx context.Context, tx identityTx, query string, args ...any) error {
	var count int
	var exact sql.NullInt64
	if e := tx.QueryRowContext(ctx, query, args...).Scan(&count, &exact); e != nil {
		return e
	}
	if count != 1 || !exact.Valid || exact.Int64 != 1 {
		return ErrHistoryIndex
	}
	return nil
}

func verifyIndexedExchange(ctx context.Context, tx identityTx, peer network.NodeID, id string, epoch int64) error {
	if h := historyForTx(tx); h != nil && h.migratedExchanges {
		return absentHistoryTuple(ctx, tx, "SELECT count(*) FROM main.clipboard_exchange_history WHERE node_id=? AND exchange_id=?", peer, id)
	}

	return checkHistoryTuple(ctx, tx, `SELECT count(*),sum(CASE WHEN typeof(node_id)='text' AND CAST(node_id AS BLOB)=CAST(? AS BLOB)
 AND typeof(exchange_id)='text' AND CAST(exchange_id AS BLOB)=CAST(? AS BLOB)
 AND typeof(aborted_epoch)='integer' AND aborted_epoch=?
 AND typeof(archived)='integer' AND archived=1 THEN 1 ELSE 0 END)
 FROM main.clipboard_exchange_history WHERE node_id=? AND exchange_id=?`, peer, id, epoch, peer, id)
}
func verifyIndexedConfirmed(ctx context.Context, tx identityTx, peer network.NodeID, id string) error {
	h := historyForTx(tx)
	if h == nil {
		return nil
	}
	v, ok, e := h.confirmedValue(ctx, string(peer), id)
	if e != nil {
		return e
	}
	if !ok {
		// A snapshot exchange is already archived, hence cannot acquire
		// a new confirmed journal after export. The archive parser includes
		// all confirmed rows joined to that historical exchange.
		if _, hit, e := indexedExchange(ctx, tx, peer, id); e != nil {
			return e
		} else if hit {
			return ErrHistoryIndex
		}
		return nil
	}
	if h.migratedExchanges {
		return absentHistoryTuple(ctx, tx, "SELECT count(*) FROM main.clipboard_confirmed_history WHERE node_id=? AND exchange_id=?", peer, id)
	}
	return checkHistoryTuple(ctx, tx, `SELECT count(*),sum(CASE WHEN typeof(node_id)='text' AND CAST(node_id AS BLOB)=CAST(? AS BLOB)
 AND typeof(exchange_id)='text' AND CAST(exchange_id AS BLOB)=CAST(? AS BLOB)
 AND typeof(local_epoch)='integer' AND local_epoch=?
 AND typeof(peer_epoch)='integer' AND peer_epoch=?
 AND typeof(local_generation)='integer' AND local_generation=?
 AND typeof(peer_generation)='integer' AND peer_generation=?
 AND typeof(expires_at)='integer' AND expires_at=? THEN 1 ELSE 0 END)
 FROM main.clipboard_confirmed_history WHERE node_id=? AND exchange_id=?`, peer, id, v.le, v.pe, v.lg, v.pg, v.expiry, peer, id)
}
func verifyIndexedOutbox(ctx context.Context, tx identityTx, issuer network.NodeID, id string) error {
	v, hit, e := indexedOutbox(ctx, tx, issuer, id)
	if e != nil {
		return e
	}
	if !hit {
		return nil
	}
	if h := historyForTx(tx); h != nil && h.migratedOutbox {
		return verifyExternalOutboxAbsent(ctx, tx, issuer, id, v)
	}
	return checkHistoryTuple(ctx, tx, `SELECT count(*),sum(CASE WHEN typeof(issuer)='text' AND CAST(issuer AS BLOB)=CAST(? AS BLOB)
 AND typeof(message_id)='text' AND CAST(message_id AS BLOB)=CAST(? AS BLOB)
 AND typeof(seq)='integer' AND seq=? AND typeof(issuer_epoch)='integer' AND issuer_epoch=?
 AND typeof(expires_at)='integer' AND expires_at=? AND typeof(digest)='blob' AND digest=?
 AND typeof(state)='text' AND CAST(state AS BLOB)=CAST(? AS BLOB)
 AND typeof(attempts)='integer' AND attempts=? AND typeof(revision)='integer' AND revision=?
 AND typeof(cursor)='integer' AND cursor=? AND typeof(reason)='text' AND CAST(reason AS BLOB)=CAST(? AS BLOB)
 AND typeof(archived)='integer' AND archived=1 AND envelope IS NULL
 AND typeof(lease)='text' AND lease='' AND typeof(lease_until)='integer' AND lease_until=0
 AND typeof(next_attempt)='integer' AND next_attempt=0 THEN 1 ELSE 0 END)
 FROM main.clipboard_outbox WHERE issuer=? AND message_id=?`, issuer, id, v.seq, v.epoch, v.expiry, v.digest[:], v.state, v.attempts, v.revision, v.cursor, v.reason, issuer, id)
}
func rejectIndexedOutboxActive(ctx context.Context, tx identityTx, issuer network.NodeID, id string) error {
	if _, hit, e := indexedOutbox(ctx, tx, issuer, id); e != nil {
		return e
	} else if hit {
		return wire.ErrOutboxConflict
	}
	if h := historyForTx(tx); h != nil && h.migratedOutbox {
		var seq int64
		e := tx.QueryRowContext(ctx, "SELECT seq FROM main.clipboard_outbox WHERE issuer=? AND message_id=?", issuer, id).Scan(&seq)
		if errors.Is(e, sql.ErrNoRows) {
			return nil
		}
		if e != nil {
			return e
		}
		if hit, e := h.hasSequence(ctx, seq); e != nil {
			return e
		} else if hit || seq <= 0 {
			return ErrHistoryIndex
		}
	}
	return nil
}

// A positive exchange member must never be reserved a second time,
// including after a hypothetical missing local row. Other historical
// operations must still read and validate the original permanent tuple.
func rejectIndexedExchangeReserve(ctx context.Context, tx identityTx, peer network.NodeID, id string) error {
	if _, hit, e := indexedExchange(ctx, tx, peer, id); e != nil {
		return e
	} else if hit {
		return ErrClipboardExchangeReplay
	}
	return nil
}

// A historical exchange is never a current key/stage/commit authority.
func rejectIndexedLiveExchange(ctx context.Context, tx identityTx, peer network.NodeID, id string) error {
	if _, hit, e := indexedExchange(ctx, tx, peer, id); e != nil {
		return e
	} else if hit {
		return ErrHistoryIndex
	}
	return nil
}

func (h *historyIndex) archivePrincipalLimit(legacy int) int {
	if h.segmented {
		return segmentAppendPrincipalLimit
	}
	return legacy
}
