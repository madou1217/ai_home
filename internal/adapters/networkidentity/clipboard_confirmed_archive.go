package networkidentity

import (
	"context"
	"errors"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
)

var ErrClipboardConfirmedArchiveInvalid = errors.New("clipboard_confirmed_archive_invalid")

// Confirmed history is a strict subset of the permanent Exchange ledger.
// Keep a single classification and quota authority: an Exchange archive is
// immediately visible here, and a confirmed-only archive changes the very
// same flag. Never filter the historical approval lookup by classification.
const confirmedArchiveCandidates = exchangeArchiveCandidates + `
 AND EXISTS (SELECT 1 FROM clipboard_confirmed_history c WHERE c.node_id=h.node_id AND c.exchange_id=h.exchange_id)`

// Audit original SQLite storage classes and immutable protocol field bounds.
// Only actual confirmed history rows can participate. Missing or aborted
// ledger rows are not silently repaired, seeded, or classified. This is a
// consistency check, not reauthentication of historical ciphertext or keys.
const confirmedArchiveValid = `
 typeof(c.node_id)='text' AND length(CAST(c.node_id AS BLOB))=71
 AND substr(c.node_id,1,7)='aih:n1:' AND length(c.node_id)=71
 AND substr(c.node_id,8) NOT GLOB '*[^0-9a-f]*'
 AND typeof(c.exchange_id)='text' AND length(CAST(c.exchange_id AS BLOB))=32
 AND length(c.exchange_id)=32 AND c.exchange_id NOT GLOB '*[^0-9a-f]*'
 AND c.exchange_id!='00000000000000000000000000000000'
 AND typeof(c.local_epoch)='integer' AND c.local_epoch BETWEEN 1 AND 4611686018427387904
 AND typeof(c.peer_epoch)='integer' AND c.peer_epoch BETWEEN 1 AND 4611686018427387904
 AND typeof(c.local_generation)='integer' AND c.local_generation BETWEEN 1 AND 4611686018427387904
 AND typeof(c.peer_generation)='integer' AND c.peer_generation BETWEEN 1 AND 4611686018427387904
 AND typeof(c.expires_at)='integer' AND c.expires_at>0
 AND typeof(h.node_id)='text' AND typeof(h.exchange_id)='text'
 AND typeof(h.aborted_epoch)='integer' AND h.aborted_epoch=0
 AND typeof(h.archived)='integer' AND h.archived IN (0,1)`

func confirmedArchiveSnapshot(ctx context.Context, tx identityTx) (result wire.ConfirmedArchiveStatus, err error) {
	// Exact join, mirroring the live history lookups. Counts cover every
	// confirmed record, including already archived and currently referenced.
	var valid int64
	err = tx.QueryRowContext(ctx, `SELECT count(*),
 coalesce(sum(CASE WHEN (`+confirmedArchiveValid+`) THEN 1 ELSE 0 END),0),
 coalesce(sum(CASE WHEN h.archived=0 THEN 1 ELSE 0 END),0),
 coalesce(sum(CASE WHEN h.archived=1 THEN 1 ELSE 0 END),0)
 FROM clipboard_confirmed_history c LEFT JOIN clipboard_exchange_history h
 ON h.node_id=c.node_id AND h.exchange_id=c.exchange_id`).Scan(&result.Total, &valid, &result.Active, &result.Archived)
	if err != nil {
		return wire.ConfirmedArchiveStatus{}, err
	}
	if valid != result.Total || result.Active+result.Archived != result.Total {
		return wire.ConfirmedArchiveStatus{}, ErrClipboardConfirmedArchiveInvalid
	}
	result.Exchange, err = exchangeArchiveSnapshot(ctx, tx)
	if err != nil {
		return wire.ConfirmedArchiveStatus{}, err
	}
	if err = tx.QueryRowContext(ctx, "SELECT count(*)"+confirmedArchiveCandidates).Scan(&result.Candidates); err != nil {
		return wire.ConfirmedArchiveStatus{}, err
	}
	if result.Active > result.Exchange.Active || result.Archived > result.Exchange.Archived || result.Candidates > result.Active || result.Candidates > result.Exchange.Candidates {
		return wire.ConfirmedArchiveStatus{}, wire.ErrBackupWitnessRunning
	}
	return result, nil
}

func knownConfirmedArchiveRejection(err error) bool {
	return err == ErrClipboardConfirmedArchiveInvalid || knownExchangeArchiveRejection(err)
}

func (s *Store) ConfirmedArchiveStatus(ctx context.Context) (result wire.ConfirmedArchiveStatus, err error) {
	err = s.withOfflineMetadataTx(ctx, knownConfirmedArchiveRejection, func(tx identityTx) error {
		var e error
		result, e = confirmedArchiveSnapshot(ctx, tx)
		if e != nil {
			return e
		}
		if s.receiptIndex != nil && s.receiptIndex.history.migratedExchanges {
			if d := s.receiptIndex.history.disk; d != nil {
				result.ExternalArchived = d.counts[2]
			} else {
				result.ExternalArchived = int64(len(s.receiptIndex.history.confirmed))
			}
			result.Archived += result.ExternalArchived
			result.Total += result.ExternalArchived
			s.includeExternalExchangeStatus(&result.Exchange)
		}
		return nil
	})
	if err != nil {
		return wire.ConfirmedArchiveStatus{}, err
	}
	return result, nil
}

// ArchiveClipboardConfirmedHistory classifies only confirmed historical IDs
// using the existing Exchange quota, without rewriting the confirmed tuple.
func (s *Store) ArchiveClipboardConfirmedHistory(ctx context.Context) (result wire.ConfirmedArchiveResult, err error) {
	if s.receiptIndex != nil && s.receiptIndex.complete {
		return wire.ConfirmedArchiveResult{}, ErrHistoryIndex
	}

	err = s.withOfflineMetadataTx(ctx, knownConfirmedArchiveRejection, func(tx identityTx) error {
		before, e := confirmedArchiveSnapshot(ctx, tx)
		if e != nil {
			return e
		}
		moved, e := archiveExchangeBatch(ctx, tx, before.Exchange, before.Candidates, confirmedArchiveCandidates)
		if e != nil {
			return e
		}
		result.Moved = moved.Moved
		result.Status, e = confirmedArchiveSnapshot(ctx, tx)
		if e != nil {
			return e
		}
		if result.Status.Exchange != moved.Status || result.Status.Total != before.Total ||
			result.Status.Active != before.Active-result.Moved || result.Status.Archived != before.Archived+result.Moved ||
			result.Status.Candidates != before.Candidates-result.Moved {
			return wire.ErrBackupWitnessRunning
		}
		return nil
	})
	if err != nil {
		return wire.ConfirmedArchiveResult{}, err
	}
	return result, nil
}
