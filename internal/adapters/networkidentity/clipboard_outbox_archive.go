package networkidentity

import (
	"context"
	"database/sql"
	"errors"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
	"github.com/madou1217/ai_home/core/network"
)

var ErrOutboxArchiveInvalid = errors.New("clipboard_outbox_archive_invalid")

const (
	outboxArchiveBatch     = 256
	outboxArchivePerIssuer = 16384
	outboxArchiveTotal     = 262144
)

// Keep every terminal receipt, permanent issuer/message ID and seq in the
// original table. Only a payload-free, lease-free terminal row is eligible.
// The existing revision guard remains in force; archive increments it once.
const outboxArchiveTerminal = `state IN ('accepted','expired','retired') AND envelope IS NULL AND lease='' AND lease_until=0 AND next_attempt=0`
const outboxArchiveCandidates = ` FROM clipboard_outbox r WHERE r.archived=0 AND ` + outboxArchiveTerminal

func outboxArchiveSnapshot(ctx context.Context, tx identityTx) (s wire.OutboxArchiveStatus, err error) {
	s.BatchLimit = outboxArchiveBatch
	s.ArchiveLimit = outboxArchiveTotal
	s.ArchiveIssuerLimit = outboxArchivePerIssuer
	for _, q := range []struct {
		query string
		dest  *int64
	}{
		{"SELECT count(*) FROM clipboard_outbox", &s.Total},
		{"SELECT count(*) FROM clipboard_outbox WHERE archived=0", &s.Active},
		{"SELECT count(*) FROM clipboard_outbox WHERE archived=1 AND " + outboxArchiveTerminal, &s.Archived},
		{"SELECT count(*)" + outboxArchiveCandidates, &s.Candidates},
		{"SELECT coalesce(max(n),0) FROM (SELECT count(*) n FROM clipboard_outbox WHERE archived=1 GROUP BY issuer)", &s.ArchivePeakIssuer},
		{"SELECT coalesce(sum(length(envelope)),0) FROM clipboard_outbox", &s.PayloadBytes},
	} {
		if err = tx.QueryRowContext(ctx, q.query).Scan(q.dest); err != nil {
			return wire.OutboxArchiveStatus{}, err
		}
	}
	if s.Active+s.Archived != s.Total {
		return wire.OutboxArchiveStatus{}, wire.ErrBackupWitnessRunning
	}
	return s, nil
}

func knownOutboxArchiveRejection(err error) bool {
	return err == ErrOutboxArchiveInvalid || err == wire.ErrOutboxCapacity
}
func (s *Store) OutboxArchiveStatus(ctx context.Context) (result wire.OutboxArchiveStatus, err error) {
	err = s.withOfflineMetadataTx(ctx, knownOutboxArchiveRejection, func(tx identityTx) error {
		var e error
		result, e = outboxArchiveSnapshot(ctx, tx)
		if e != nil {
			return e
		}
		if s.receiptIndex != nil && s.receiptIndex.history.migratedOutbox {
			h := &s.receiptIndex.history
			if h.disk != nil {
				result.ExternalArchived = h.disk.counts[4]
				result.ArchivePeakIssuer = max(result.ArchivePeakIssuer, h.disk.peaks[4])
			} else {
				result.ExternalArchived = int64(len(h.outbox))
			}
			result.Archived += result.ExternalArchived
			result.Total += result.ExternalArchived
			for _, rows := range h.outboxByIssuer {
				result.ArchivePeakIssuer = max(result.ArchivePeakIssuer, int64(len(rows)))
			}
		}
		return nil
	})
	if err != nil {
		return wire.OutboxArchiveStatus{}, err
	}
	return result, nil
}
func nextOutboxArchiveIssuer(ctx context.Context, tx identityTx) (issuer network.NodeID, used int64, err error) {
	err = tx.QueryRowContext(ctx, `SELECT CASE WHEN typeof(r.issuer)='text' AND length(CAST(r.issuer AS BLOB))=71 THEN r.issuer ELSE '' END,
 (SELECT count(*) FROM clipboard_outbox a WHERE a.issuer=r.issuer AND a.archived=1) AS used`+outboxArchiveCandidates+
		` GROUP BY r.issuer HAVING used<? ORDER BY r.issuer LIMIT 1`, outboxArchivePerIssuer).Scan(&issuer, &used)
	return
}

// Read all immutable receipt fields before changing classification. Do not
// infer a historic expiry or change the meaning of an uncertain retirement.
// The original list API requires a positive expiry; preserve that invariant.
func archiveOneOutbox(ctx context.Context, tx identityTx, issuer network.NodeID) (bool, error) {
	var id, state, reason string
	var seq, epoch, expiry, attempts, revision, cursor int64
	var digest []byte
	var typed bool
	err := tx.QueryRowContext(ctx, `SELECT
 CASE WHEN typeof(r.seq)='integer' THEN r.seq ELSE 0 END,
 CASE WHEN typeof(r.message_id)='text' AND length(CAST(r.message_id AS BLOB))=32 THEN r.message_id ELSE '' END,
 CASE WHEN typeof(r.issuer_epoch)='integer' THEN r.issuer_epoch ELSE 0 END,
 CASE WHEN typeof(r.expires_at)='integer' THEN r.expires_at ELSE 0 END,
 CASE WHEN typeof(r.digest)='blob' AND length(r.digest)=32 THEN r.digest ELSE NULL END,
 CASE WHEN typeof(r.state)='text' AND length(CAST(r.state AS BLOB))<=8 THEN r.state ELSE '' END,
 CASE WHEN typeof(r.attempts)='integer' THEN r.attempts ELSE -1 END,
 CASE WHEN typeof(r.revision)='integer' THEN r.revision ELSE 0 END,
 CASE WHEN typeof(r.cursor)='integer' THEN r.cursor ELSE -1 END,
 CASE WHEN typeof(r.reason)='text' AND length(CAST(r.reason AS BLOB))<=32 THEN r.reason ELSE '' END,
 typeof(r.issuer)='text' AND typeof(r.message_id)='text' AND typeof(r.issuer_epoch)='integer'
 AND typeof(r.expires_at)='integer' AND typeof(r.digest)='blob' AND typeof(r.state)='text'
 AND typeof(r.attempts)='integer' AND typeof(r.revision)='integer' AND typeof(r.cursor)='integer'
 AND typeof(r.reason)='text' AND length(CAST(r.reason AS BLOB))<=32
 AND typeof(r.lease)='text' AND typeof(r.lease_until)='integer' AND typeof(r.next_attempt)='integer'
 AND typeof(r.archived)='integer'`+outboxArchiveCandidates+
		` AND r.issuer=? ORDER BY r.seq LIMIT 1`, issuer).Scan(&seq, &id, &epoch, &expiry, &digest, &state, &attempts, &revision, &cursor, &reason, &typed)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !typed || seq <= 0 || !wire.ValidMessageID(id) || epoch <= 0 || epoch > 1<<62 || expiry <= 0 || len(digest) != 32 ||
		attempts < 0 || attempts > wire.OutboxMaxAttempts || revision <= 0 || revision == int64(1<<63-1) {
		return false, ErrOutboxArchiveInvalid
	}
	switch wire.OutboxState(state) {
	case wire.OutboxAccepted:
		if cursor <= 0 || attempts == 0 || reason != "" {
			return false, ErrOutboxArchiveInvalid
		}
	case wire.OutboxExpired:
		if cursor != 0 || reason != "expired_unconfirmed" {
			return false, ErrOutboxArchiveInvalid
		}
	case wire.OutboxRetired:
		if cursor != 0 || reason != "retired_unconfirmed" {
			return false, ErrOutboxArchiveInvalid
		}
	default:
		return false, ErrOutboxArchiveInvalid
	}
	// Revision guard applies even to archival metadata. No state, seq, receipt,
	// cursor, digest or expiry change, and no payload or lease can be restored.
	const exact = `seq=? AND issuer=? AND message_id=? AND issuer_epoch=? AND expires_at=? AND digest=? AND state=? AND attempts=? AND cursor=? AND reason=? AND ` + outboxArchiveTerminal
	args := []any{seq, issuer, id, epoch, expiry, digest, state, attempts, cursor, reason}
	r, err := tx.ExecContext(ctx, `UPDATE clipboard_outbox SET archived=1,revision=revision+1 WHERE `+exact+` AND archived=0 AND revision=?`, append(args, revision)...)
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
	if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM clipboard_outbox WHERE `+exact+` AND archived=1 AND revision=?`, append(args, revision+1)...).Scan(&stored); err != nil {
		return false, err
	}
	if stored != 1 {
		return false, wire.ErrBackupWitnessRunning
	}
	return true, nil
}

func (s *Store) ArchiveClipboardOutbox(ctx context.Context) (result wire.OutboxArchiveResult, err error) {
	if s.receiptIndex != nil && s.receiptIndex.complete {
		return wire.OutboxArchiveResult{}, ErrHistoryIndex
	}

	err = s.withOfflineMetadataTx(ctx, knownOutboxArchiveRejection, func(tx identityTx) error {
		return classifyOutboxBatch(ctx, tx, &result)
	})
	if err != nil {
		return wire.OutboxArchiveResult{}, err
	}
	return result, nil
}

// Shared classifier; callers must own an offline transaction or a private preview image.
func classifyOutboxBatch(ctx context.Context, tx identityTx, result *wire.OutboxArchiveResult) error {
	return classifyOutboxBatchWithQuota(ctx, tx, result, nil)
}
func classifyOutboxBatchWithQuota(ctx context.Context, tx identityTx, result *wire.OutboxArchiveResult, quota *rolloverPrincipalQuota) error {
	before, e := outboxArchiveSnapshot(ctx, tx)
	if e != nil {
		return e
	}
	if before.Archived > outboxArchiveTotal || before.ArchivePeakIssuer > outboxArchivePerIssuer {
		return wire.ErrOutboxCapacity
	}
	if quota != nil && (before.Archived != 0 || quota.candidates != before.Candidates) {
		return ErrHistoryIndex
	}
	limit := min(int64(outboxArchiveBatch), int64(outboxArchiveTotal)-before.Archived, before.Candidates)
	if before.Candidates > 0 && limit == 0 {
		return wire.ErrOutboxCapacity
	}
	for result.Moved < limit {
		var issuer network.NodeID
		var used int64
		var e error
		if quota == nil {
			issuer, used, e = nextOutboxArchiveIssuer(ctx, tx)
		} else {
			issuer, used, e = quota.next()
		}
		if errors.Is(e, sql.ErrNoRows) {
			break
		}
		if e != nil {
			return e
		}
		if !network.ValidNodeID(issuer) || used < 0 || used >= outboxArchivePerIssuer {
			return ErrOutboxArchiveInvalid
		}
		start := result.Moved
		for used < outboxArchivePerIssuer && result.Moved < limit {
			moved, e := archiveOneOutbox(ctx, tx, issuer)
			if e != nil {
				return e
			}
			if !moved {
				if start == result.Moved {
					return wire.ErrBackupWitnessRunning
				}
				break
			}
			used++
			result.Moved++
			if quota != nil {
				quota.counts[string(issuer)]++
			}
		}
	}
	if before.Candidates > 0 && result.Moved == 0 && (quota == nil || quota.skipped != before.Candidates) {
		return wire.ErrOutboxCapacity
	}
	result.Status, e = outboxArchiveSnapshot(ctx, tx)
	if e != nil {
		return e
	}
	if result.Status.Total != before.Total || result.Status.Active != before.Active-result.Moved ||
		result.Status.Archived != before.Archived+result.Moved || result.Status.Candidates != before.Candidates-result.Moved ||
		result.Status.PayloadBytes != before.PayloadBytes || result.Status.Archived > outboxArchiveTotal ||
		result.Status.ArchivePeakIssuer > outboxArchivePerIssuer {
		return wire.ErrBackupWitnessRunning
	}
	return nil
}
