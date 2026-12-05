package networkidentity

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
	"github.com/madou1217/ai_home/core/network"
)

var ErrClipboardExchangeArchiveInvalid = errors.New("clipboard_exchange_archive_invalid")

const (
	exchangeArchiveBatch   = 256
	exchangeArchivePerPeer = 16384
	exchangeArchiveTotal   = 262144
)

// Archival changes only logical capacity; all IDs and aborted epochs remain
// in their original permanent primary-key namespace, including for old binaries.
// Current durable references are never classified as archived by maintenance.
// Readers scan an exchange ID as a string, including a legacy BLOB value.
// Preserve those references as well; keep the indexed peer lookup unchanged.
const exchangeArchiveCandidates = ` FROM clipboard_exchange_history h
 WHERE h.archived=0
 AND NOT EXISTS (SELECT 1 FROM clipboard_peer_keys k WHERE k.node_id=h.node_id AND CAST(k.exchange_id AS TEXT)=h.exchange_id)
 AND NOT EXISTS (SELECT 1 FROM clipboard_key_stages k WHERE k.node_id=h.node_id AND CAST(k.exchange_id AS TEXT)=h.exchange_id)
 AND NOT EXISTS (SELECT 1 FROM clipboard_key_commits k WHERE k.node_id=h.node_id AND CAST(k.exchange_id AS TEXT)=h.exchange_id)
 AND NOT EXISTS (SELECT 1 FROM clipboard_key_recoveries k WHERE k.node_id=h.node_id AND CAST(k.exchange_id AS TEXT)=h.exchange_id)`

func exchangeArchiveSnapshot(ctx context.Context, tx identityTx) (s wire.ExchangeArchiveStatus, err error) {
	s.BatchLimit = exchangeArchiveBatch
	s.ArchiveLimit = exchangeArchiveTotal
	s.ArchivePeerLimit = exchangeArchivePerPeer
	for _, q := range []struct {
		sql  string
		dest *int64
	}{
		{"SELECT count(*) FROM clipboard_exchange_history", &s.Total},
		{"SELECT count(*) FROM clipboard_exchange_history WHERE archived=0", &s.Active},
		{"SELECT count(*) FROM clipboard_exchange_history WHERE archived=1", &s.Archived},
		{"SELECT coalesce(max(n),0) FROM (SELECT count(*) n FROM clipboard_exchange_history WHERE archived=1 GROUP BY node_id)", &s.ArchivePeakPeer},
		{"SELECT count(*)" + exchangeArchiveCandidates, &s.Candidates},
	} {
		if err = tx.QueryRowContext(ctx, q.sql).Scan(q.dest); err != nil {
			return wire.ExchangeArchiveStatus{}, err
		}
	}
	if s.Active+s.Archived != s.Total {
		return wire.ExchangeArchiveStatus{}, wire.ErrBackupWitnessRunning
	}
	return s, nil
}
func knownExchangeArchiveRejection(err error) bool {
	return err == ErrClipboardExchangeArchiveInvalid || err == ErrClipboardExchangeHistoryFull
}
func (s *Store) ExchangeArchiveStatus(ctx context.Context) (result wire.ExchangeArchiveStatus, err error) {
	err = s.withOfflineMetadataTx(ctx, knownExchangeArchiveRejection, func(tx identityTx) error {
		var e error
		result, e = exchangeArchiveSnapshot(ctx, tx)
		if e != nil {
			return e
		}
		s.includeExternalExchangeStatus(&result)
		return nil
	})
	if err != nil {
		return wire.ExchangeArchiveStatus{}, err
	}
	return result, nil
}
func nextExchangeArchivePeer(ctx context.Context, tx identityTx, candidates string) (peer network.NodeID, used int64, err error) {
	err = tx.QueryRowContext(ctx, `SELECT CASE WHEN typeof(h.node_id)='text' AND length(h.node_id)=71 THEN h.node_id ELSE '' END,
 (SELECT count(*) FROM clipboard_exchange_history a WHERE a.node_id=h.node_id AND a.archived=1) AS used`+candidates+
		` GROUP BY h.node_id HAVING used<? ORDER BY h.node_id LIMIT 1`, exchangeArchivePerPeer).Scan(&peer, &used)
	return
}

// The legacy PutClipboardPeerKey contract allowed the all-zero ID.
func validHistoricalExchangeID(id string) bool {
	if len(id) != 32 {
		return false
	}
	b, err := hex.DecodeString(id)
	return err == nil && len(b) == 16 && hex.EncodeToString(b) == id
}
func archiveOneExchange(ctx context.Context, tx identityTx, peer network.NodeID, candidates string) (bool, error) {
	var id string
	var epoch int64
	var typed bool
	err := tx.QueryRowContext(ctx, `SELECT CASE WHEN typeof(h.exchange_id)='text' AND length(h.exchange_id)=32 THEN h.exchange_id ELSE '' END,
 CASE WHEN typeof(h.aborted_epoch)='integer' THEN h.aborted_epoch ELSE -1 END,
 typeof(h.node_id)='text' AND typeof(h.exchange_id)='text' AND typeof(h.aborted_epoch)='integer' AND typeof(h.archived)='integer'`+candidates+
		` AND h.node_id=? ORDER BY h.exchange_id LIMIT 1`, peer).Scan(&id, &epoch, &typed)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !typed || !validHistoricalExchangeID(id) || epoch < 0 || epoch > 1<<62 {
		return false, ErrClipboardExchangeArchiveInvalid
	}
	// Update only classification, rechecking durable references and exact epoch.
	r, err := tx.ExecContext(ctx, `UPDATE clipboard_exchange_history AS h SET archived=1
 WHERE h.node_id=? AND h.exchange_id=? AND h.aborted_epoch=? AND (h.node_id,h.exchange_id) IN
 (SELECT h.node_id,h.exchange_id`+candidates+` AND h.node_id=? AND h.exchange_id=?)`, peer, id, epoch, peer, id)
	if err != nil {
		return false, err
	}
	n, err := r.RowsAffected()
	if err != nil {
		return false, err
	}
	if n != 1 {
		return false, wire.ErrBackupWitnessRunning
	}
	var stored int64
	if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM clipboard_exchange_history WHERE node_id=? AND exchange_id=? AND aborted_epoch=? AND archived=1 AND typeof(aborted_epoch)='integer'", peer, id, epoch).Scan(&stored); err != nil {
		return false, err
	}
	if stored != 1 {
		return false, wire.ErrBackupWitnessRunning
	}
	return true, nil
}

// archiveExchangeBatch uses a compile-time candidate predicate from the
// caller, with one shared quota across all classifications. All lookups and
// mutations remain in the same witnessed transaction.
func archiveExchangeBatch(ctx context.Context, tx identityTx, before wire.ExchangeArchiveStatus, candidateCount int64, candidates string) (result wire.ExchangeArchiveResult, err error) {
	return archiveExchangeBatchWithQuota(ctx, tx, before, candidateCount, candidates, nil)
}
func archiveExchangeBatchWithQuota(ctx context.Context, tx identityTx, before wire.ExchangeArchiveStatus, candidateCount int64, candidates string, quota *rolloverPrincipalQuota) (result wire.ExchangeArchiveResult, err error) {

	if before.Archived > exchangeArchiveTotal || before.ArchivePeakPeer > exchangeArchivePerPeer {
		return result, ErrClipboardExchangeHistoryFull
	}
	if candidateCount < 0 || candidateCount > before.Candidates {
		return result, wire.ErrBackupWitnessRunning
	}
	if quota != nil && (before.Archived != 0 || quota.candidates != candidateCount) {
		return result, ErrHistoryIndex
	}
	limit := min(int64(exchangeArchiveBatch), int64(exchangeArchiveTotal)-before.Archived, candidateCount)
	if candidateCount > 0 && limit == 0 {
		return result, ErrClipboardExchangeHistoryFull
	}
	for result.Moved < limit {
		var peer network.NodeID
		var used int64
		var e error
		if quota == nil {
			peer, used, e = nextExchangeArchivePeer(ctx, tx, candidates)
		} else {
			peer, used, e = quota.next()
		}
		if errors.Is(e, sql.ErrNoRows) {
			break
		}
		if e != nil {
			return result, e
		}
		if !network.ValidNodeID(peer) || used < 0 || used >= exchangeArchivePerPeer {
			return result, ErrClipboardExchangeArchiveInvalid
		}
		start := result.Moved
		for used < exchangeArchivePerPeer && result.Moved < limit {
			moved, e := archiveOneExchange(ctx, tx, peer, candidates)
			if e != nil {
				return result, e
			}
			if !moved {
				if start == result.Moved {
					return result, wire.ErrBackupWitnessRunning
				}
				break
			}
			used++
			result.Moved++
			if quota != nil {
				quota.counts[string(peer)]++
			}
		}
	}
	if candidateCount > 0 && result.Moved == 0 && (quota == nil || quota.skipped != candidateCount) {
		return result, ErrClipboardExchangeHistoryFull
	}
	result.Status, err = exchangeArchiveSnapshot(ctx, tx)
	if err != nil {
		return result, err
	}
	if result.Status.Total != before.Total || result.Status.Active != before.Active-result.Moved ||
		result.Status.Archived != before.Archived+result.Moved || result.Status.Candidates != before.Candidates-result.Moved ||
		result.Status.Archived > exchangeArchiveTotal || result.Status.ArchivePeakPeer > exchangeArchivePerPeer {
		return result, wire.ErrBackupWitnessRunning
	}
	return result, nil
}

// ArchiveClipboardExchanges releases logical active capacity, never replay
// evidence or physical disk space. Requires fresh witnessed offline Store.
func (s *Store) ArchiveClipboardExchanges(ctx context.Context) (result wire.ExchangeArchiveResult, err error) {
	if s.receiptIndex != nil && s.receiptIndex.complete {
		return wire.ExchangeArchiveResult{}, ErrHistoryIndex
	}

	err = s.withOfflineMetadataTx(ctx, knownExchangeArchiveRejection, func(tx identityTx) error {
		before, e := exchangeArchiveSnapshot(ctx, tx)
		if e != nil {
			return e
		}
		result, e = archiveExchangeBatch(ctx, tx, before, before.Candidates, exchangeArchiveCandidates)
		return e
	})
	if err != nil {
		return wire.ExchangeArchiveResult{}, err
	}
	return result, nil
}

func (s *Store) includeExternalExchangeStatus(result *wire.ExchangeArchiveStatus) {
	if s.receiptIndex == nil || !s.receiptIndex.history.migratedExchanges {
		return
	}
	h := &s.receiptIndex.history
	if h.disk != nil {
		result.ExternalArchived = h.disk.counts[1]
		result.ArchivePeakPeer = max(result.ArchivePeakPeer, h.disk.peaks[1])
	} else {
		result.ExternalArchived = int64(len(h.exchange))
	}
	result.Archived += result.ExternalArchived
	result.Total += result.ExternalArchived
	counts := map[string]int64{}
	for k := range h.exchange {
		counts[k[0]]++
		result.ArchivePeakPeer = max(result.ArchivePeakPeer, counts[k[0]])
	}
}
