package networkidentity

import (
	"context"
	"database/sql"
	"errors"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
	"github.com/madou1217/ai_home/core/network"
)

var ErrInboxReceiptArchiveInvalid = errors.New("clipboard_inbox_receipt_archive_invalid")

const (
	receiptArchiveBatch     = 256
	receiptArchivePerSender = 16384
	receiptArchiveTotal     = 262144
)

// Only already-pruned receipts qualify. Archival neither prunes ciphertext
// nor changes the original expiry, digest, permanent PK or issuer progress.
// A wall-clock rollback cannot restore a pruned payload or erase its receipt.
const receiptArchiveCandidates = ` FROM clipboard_inbox_receipts r WHERE r.archived=0 AND r.envelope IS NULL`

func receiptArchiveSnapshot(ctx context.Context, tx identityTx) (s wire.ReceiptArchiveStatus, err error) {
	s.BatchLimit = receiptArchiveBatch
	s.ArchiveLimit = receiptArchiveTotal
	s.ArchiveSenderLimit = receiptArchivePerSender
	for _, q := range []struct {
		query string
		dest  *int64
	}{
		{"SELECT count(*) FROM clipboard_inbox_receipts", &s.Total},
		{"SELECT count(*) FROM clipboard_inbox_receipts WHERE archived=0", &s.Active},
		{"SELECT count(*) FROM clipboard_inbox_receipts WHERE archived=1 AND envelope IS NULL", &s.Archived},
		{"SELECT count(*)" + receiptArchiveCandidates, &s.Candidates},
		{"SELECT coalesce(max(n),0) FROM (SELECT count(*) n FROM clipboard_inbox_receipts WHERE archived=1 GROUP BY sender)", &s.ArchivePeakSender},
		{"SELECT coalesce(sum(length(envelope)),0) FROM clipboard_inbox_receipts", &s.PayloadBytes},
	} {
		if err = tx.QueryRowContext(ctx, q.query).Scan(q.dest); err != nil {
			return wire.ReceiptArchiveStatus{}, err
		}
	}
	if s.Active+s.Archived != s.Total {
		return wire.ReceiptArchiveStatus{}, wire.ErrBackupWitnessRunning
	}
	return s, nil
}

func knownReceiptArchiveRejection(err error) bool {
	return err == ErrInboxReceiptArchiveInvalid || err == wire.ErrInboxCapacity
}
func (s *Store) ReceiptArchiveStatus(ctx context.Context) (result wire.ReceiptArchiveStatus, err error) {
	err = s.withOfflineMetadataTx(ctx, knownReceiptArchiveRejection, func(tx identityTx) error {
		var e error
		result, e = receiptArchiveSnapshot(ctx, tx)
		if e == nil && s.receiptIndex != nil && s.receiptIndex.migrated {
			if result.Archived != 0 {
				return ErrReceiptIndex
			}
			if d := s.receiptIndex.history.disk; d != nil {
				result.ExternalArchived = d.counts[3]
				result.ArchivePeakSender = max(result.ArchivePeakSender, d.peaks[3])
			} else {
				result.ExternalArchived = int64(len(s.receiptIndex.entries))
			}
			result.Archived = result.ExternalArchived
			result.Total += result.ExternalArchived
			// Compute peak external membership without materializing payloads.
			counts := make(map[string]int64)
			for key := range s.receiptIndex.entries {
				counts[key.sender]++
				if counts[key.sender] > result.ArchivePeakSender {
					result.ArchivePeakSender = counts[key.sender]
				}
			}
		}

		return e
	})
	if err != nil {
		return wire.ReceiptArchiveStatus{}, err
	}
	return result, nil
}
func nextReceiptArchiveSender(ctx context.Context, tx identityTx) (sender network.NodeID, used int64, err error) {
	err = tx.QueryRowContext(ctx, `SELECT CASE WHEN typeof(r.sender)='text' AND length(CAST(r.sender AS BLOB))=71 THEN r.sender ELSE '' END,
 (SELECT count(*) FROM clipboard_inbox_receipts a WHERE a.sender=r.sender AND a.archived=1) AS used`+receiptArchiveCandidates+
		` GROUP BY r.sender HAVING used<? ORDER BY r.sender LIMIT 1`, receiptArchivePerSender).Scan(&sender, &used)
	return
}

func archiveOneReceipt(ctx context.Context, tx identityTx, sender network.NodeID) (bool, error) {
	var id string
	var digest []byte
	var expiry int64
	var typed bool
	err := tx.QueryRowContext(ctx, `SELECT
 CASE WHEN typeof(r.message_id)='text' AND length(CAST(r.message_id AS BLOB))=32 THEN r.message_id ELSE '' END,
 CASE WHEN typeof(r.digest)='blob' AND length(r.digest)=32 THEN r.digest ELSE NULL END,
 CASE WHEN typeof(r.expires_at)='integer' THEN r.expires_at ELSE 0 END,
 typeof(r.sender)='text' AND typeof(r.message_id)='text' AND typeof(r.digest)='blob'
 AND typeof(r.expires_at)='integer' AND typeof(r.archived)='integer'`+receiptArchiveCandidates+
		` AND r.sender=? ORDER BY r.message_id LIMIT 1`, sender).Scan(&id, &digest, &expiry, &typed)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !typed || !wire.ValidMessageID(id) || len(digest) != 32 {
		return false, ErrInboxReceiptArchiveInvalid
	}
	// No expiry positivity assumption: historical envelope validation was
	// relative to the original clock. NULL is the durable pruning boundary.
	r, err := tx.ExecContext(ctx, `UPDATE clipboard_inbox_receipts SET archived=1
 WHERE sender=? AND message_id=? AND digest=? AND expires_at=? AND archived=0 AND envelope IS NULL
 AND typeof(sender)='text' AND typeof(message_id)='text' AND typeof(digest)='blob' AND typeof(expires_at)='integer' AND typeof(archived)='integer'`, sender, id, digest, expiry)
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
	if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM clipboard_inbox_receipts WHERE sender=? AND message_id=? AND digest=? AND expires_at=? AND archived=1 AND envelope IS NULL AND typeof(digest)='blob' AND typeof(expires_at)='integer'`, sender, id, digest, expiry).Scan(&stored); err != nil {
		return false, err
	}
	if stored != 1 {
		return false, wire.ErrBackupWitnessRunning
	}
	return true, nil
}

func (s *Store) ArchiveClipboardReceipts(ctx context.Context) (result wire.ReceiptArchiveResult, err error) {
	// The complete indexed set is fixed for this Store lifetime.
	// Offline maintenance without this per-process opt-in can classify
	// more rows; export a fresh snapshot before enabling the next owner.
	if s.receiptIndex != nil {
		return result, ErrReceiptIndex
	}

	err = s.withOfflineMetadataTx(ctx, knownReceiptArchiveRejection, func(tx identityTx) error {
		return classifyReceiptBatch(ctx, tx, &result)
	})
	if err != nil {
		return wire.ReceiptArchiveResult{}, err
	}
	return result, nil
}

// Shared classifier; callers must own an offline transaction or a private preview image.
func classifyReceiptBatch(ctx context.Context, tx identityTx, result *wire.ReceiptArchiveResult) error {
	return classifyReceiptBatchWithQuota(ctx, tx, result, nil)
}
func classifyReceiptBatchWithQuota(ctx context.Context, tx identityTx, result *wire.ReceiptArchiveResult, quota *rolloverPrincipalQuota) error {
	before, e := receiptArchiveSnapshot(ctx, tx)
	if e != nil {
		return e
	}
	if before.Archived > receiptArchiveTotal || before.ArchivePeakSender > receiptArchivePerSender {
		return wire.ErrInboxCapacity
	}
	if quota != nil && (before.Archived != 0 || quota.candidates != before.Candidates) {
		return ErrHistoryIndex
	}
	limit := min(int64(receiptArchiveBatch), int64(receiptArchiveTotal)-before.Archived, before.Candidates)
	if before.Candidates > 0 && limit == 0 {
		return wire.ErrInboxCapacity
	}
	for result.Moved < limit {
		var sender network.NodeID
		var used int64
		var e error
		if quota == nil {
			sender, used, e = nextReceiptArchiveSender(ctx, tx)
		} else {
			sender, used, e = quota.next()
		}
		if errors.Is(e, sql.ErrNoRows) {
			break
		}
		if e != nil {
			return e
		}
		if !network.ValidNodeID(sender) || used < 0 || used >= receiptArchivePerSender {
			return ErrInboxReceiptArchiveInvalid
		}
		start := result.Moved
		for used < receiptArchivePerSender && result.Moved < limit {
			moved, e := archiveOneReceipt(ctx, tx, sender)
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
				quota.counts[string(sender)]++
			}
		}
	}
	if before.Candidates > 0 && result.Moved == 0 && (quota == nil || quota.skipped != before.Candidates) {
		return wire.ErrInboxCapacity
	}
	result.Status, e = receiptArchiveSnapshot(ctx, tx)
	if e != nil {
		return e
	}
	if result.Status.Total != before.Total || result.Status.Active != before.Active-result.Moved ||
		result.Status.Archived != before.Archived+result.Moved || result.Status.Candidates != before.Candidates-result.Moved ||
		result.Status.PayloadBytes != before.PayloadBytes || result.Status.Archived > receiptArchiveTotal ||
		result.Status.ArchivePeakSender > receiptArchivePerSender {
		return wire.ErrBackupWitnessRunning
	}
	return nil
}
