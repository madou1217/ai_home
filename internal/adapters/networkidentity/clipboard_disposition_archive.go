package networkidentity

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
	"github.com/madou1217/ai_home/core/network"
)

const (
	dispositionArchiveBatch     = 256
	dispositionArchivePerIssuer = 16384
	dispositionArchiveTotal     = 262144
)

// Only old, superseded dispositions are candidates. The current issuer
// cursor and its digest remain in place, including after trust revocation.
// The extra lifetime delay also prevents archiving a just-retired record.
const dispositionCandidates = ` FROM clipboard_inbox_dispositions d
 JOIN clipboard_inbox_cursors c ON c.issuer=d.issuer
 WHERE d.cursor<c.cursor AND d.retired_at<=?`

func dispositionArchiveSnapshot(ctx context.Context, tx identityTx, cutoff int64) (result wire.DispositionArchiveStatus, err error) {
	result.BatchLimit = dispositionArchiveBatch
	result.ArchiveLimit = dispositionArchiveTotal
	result.ArchiveIssuerLimit = dispositionArchivePerIssuer
	for _, q := range []struct {
		sql  string
		dest *int64
		args []any
	}{
		{"SELECT count(*) FROM clipboard_inbox_dispositions", &result.Active, nil},
		{"SELECT count(*) FROM clipboard_inbox_disposition_archive", &result.Archived, nil},
		{"SELECT coalesce(max(n),0) FROM (SELECT count(*) n FROM clipboard_inbox_disposition_archive GROUP BY issuer)", &result.ArchivePeakIssuer, nil},
		{"SELECT count(*)" + dispositionCandidates, &result.Candidates, []any{cutoff}},
	} {
		if err = tx.QueryRowContext(ctx, q.sql, q.args...).Scan(q.dest); err != nil {
			return wire.DispositionArchiveStatus{}, err
		}
	}
	return result, nil
}

func knownDispositionArchiveRejection(err error) bool {
	return err == wire.ErrInboxDisposition || err == wire.ErrInboxCapacity || err == wire.ErrDispositionArchiveClock
}

func (s *Store) DispositionArchiveStatus(ctx context.Context) (result wire.DispositionArchiveStatus, err error) {
	err = s.withOfflineMetadataTx(ctx, knownDispositionArchiveRejection, func(tx identityTx) error {
		var e error
		result, e = dispositionArchiveSnapshot(ctx, tx, time.Now().Add(-wire.MaxLifetime).Unix())
		if e != nil {
			return e
		}
		if s.receiptIndex != nil && s.receiptIndex.history.migratedDispositions {
			h := &s.receiptIndex.history
			if h.disk != nil {
				result.ExternalArchived = h.disk.counts[0]
				result.ArchivePeakIssuer = max(result.ArchivePeakIssuer, h.disk.peaks[0])
			} else {
				result.ExternalArchived = int64(len(h.disposition))
			}
			result.Archived = result.ExternalArchived
			counts := map[string]int64{}
			for k := range h.disposition {
				counts[k[0]]++
				result.ArchivePeakIssuer = max(result.ArchivePeakIssuer, counts[k[0]])
			}
		}
		return nil
	})
	if err != nil {
		return wire.DispositionArchiveStatus{}, err
	}
	return result, nil
}

// Read the already-persisted identity inside the same transaction. Never
// call Identity here: it may create an identity and starts its own writer.
func dispositionArchiveLocal(ctx context.Context, tx identityTx, fenced bool) (network.NodeID, error) {
	var sealed []byte
	if err := tx.QueryRowContext(ctx, "SELECT private_key FROM main."+identityTable(fenced)+" WHERE id=1").Scan(&sealed); err != nil {
		return "", err
	}
	defer clear(sealed)
	key, err := unprotectKey(sealed)
	if err != nil {
		return "", err
	}
	defer clear(key)
	if len(key) != ed25519.PrivateKeySize {
		return "", network.ErrIdentity
	}
	reconstructed := ed25519.NewKeyFromSeed(key[:ed25519.SeedSize])
	defer clear(reconstructed)
	if !reconstructed.Equal(ed25519.PrivateKey(key)) {
		return "", network.ErrIdentity
	}
	return network.DeriveNodeID(ed25519.PrivateKey(key).Public().(ed25519.PublicKey))
}

// Revalidate the stored exact approval, without claiming authentication of
// its historical envelope. The retirement timestamp was sampled separately
// from the original validation clock; do not invent a historical lifetime
// check from it. No key, payload, cursor, or receipt is changed.
func validArchivedDisposition(local, issuer network.NodeID, cursor, retired, now int64, digest, raw []byte) (expires int64, valid bool) {
	if !network.ValidNodeID(issuer) || cursor <= 0 || retired > now || len(digest) != 32 || len(raw) == 0 || len(raw) > 4096 {
		return 0, false
	}
	var a wire.StaleInboxApproval
	if json.Unmarshal(raw, &a) != nil {
		return 0, false
	}
	canonical, err := json.Marshal(a)
	if err != nil || !bytes.Equal(raw, canonical) {
		return 0, false
	}
	h := a.Header
	return h.ExpiresAt, a.Issuer == issuer && a.IssuerEpoch > 0 && a.IssuerEpoch <= 1<<62 &&
		a.Cursor == cursor && a.After >= 0 && a.After < cursor && bytes.Equal(a.Digest[:], digest) &&
		h.ValidateStructure() == nil &&
		h.Recipient == local && issuer != h.Sender && issuer != local &&
		wire.ValidMessageID(a.CurrentExchangeID) && a.CurrentExchangeID != h.ExchangeID &&
		a.CurrentLocalEpoch >= h.RecipientEpoch && a.CurrentLocalEpoch <= 1<<62 &&
		a.CurrentPeerEpoch >= h.SenderEpoch && a.CurrentPeerEpoch <= 1<<62 &&
		a.CurrentLocalGeneration > h.RecipientGeneration && a.CurrentLocalGeneration <= 1<<62 &&
		a.CurrentPeerGeneration > h.SenderGeneration && a.CurrentPeerGeneration <= 1<<62
}

// Choose an issuer with remaining archive quota. Recompute inside the same
// transaction when changing issuers, not for every candidate row.
func nextDispositionArchiveIssuer(ctx context.Context, tx identityTx, cutoff int64, first bool, after network.NodeID) (issuer network.NodeID, used int64, err error) {
	err = tx.QueryRowContext(ctx, `SELECT d.issuer, (SELECT count(*) FROM clipboard_inbox_disposition_archive a WHERE a.issuer=d.issuer) AS used`+dispositionCandidates+
		` AND (? OR d.issuer>?) GROUP BY d.issuer HAVING used<? ORDER BY d.issuer LIMIT 1`, cutoff, first, after, dispositionArchivePerIssuer).Scan(&issuer, &used)
	return
}

// SQLite's non-STRICT schema and affinity are not proof of an integer
// cursor. Check the selected issuer's stored progress before trusting it.
func validateDispositionArchiveCursor(ctx context.Context, tx identityTx, issuer network.NodeID) error {
	var cursor, digestLen int64
	err := tx.QueryRowContext(ctx, `SELECT CASE WHEN typeof(cursor)='integer' THEN cursor ELSE 0 END,
 CASE WHEN typeof(digest)='blob' THEN length(digest) ELSE 0 END
 FROM clipboard_inbox_cursors WHERE issuer=?`, issuer).Scan(&cursor, &digestLen)
	if err != nil {
		return err
	}
	if cursor <= 0 || digestLen != 32 {
		return wire.ErrInboxDisposition
	}
	return nil
}

func archiveOneDisposition(ctx context.Context, tx identityTx, local, issuer network.NodeID, cutoff, now, after int64) (int64, bool, error) {
	var cursor, retired int64
	var digest, raw []byte
	var typed bool
	// Check SQLite storage classes before trusting Go's Scan conversions.
	// CASE bounds malformed inputs and avoids converting noninteger values
	// to an apparently valid cursor or retirement timestamp.
	err := tx.QueryRowContext(ctx, `SELECT
 CASE WHEN typeof(d.cursor)='integer' THEN d.cursor ELSE 0 END,
 CASE WHEN typeof(d.digest)='blob' AND length(d.digest)=32 THEN d.digest ELSE NULL END,
 CASE WHEN typeof(d.approval)='blob' AND length(d.approval)<=4096 THEN d.approval ELSE NULL END,
 CASE WHEN typeof(d.retired_at)='integer' THEN d.retired_at ELSE 0 END,
 typeof(d.issuer)='text' AND typeof(d.cursor)='integer' AND typeof(d.digest)='blob'
 AND typeof(d.approval)='blob' AND typeof(d.retired_at)='integer'`+dispositionCandidates+
		` AND d.issuer=? AND d.cursor>? ORDER BY d.cursor LIMIT 1`, cutoff, issuer, after).Scan(&cursor, &digest, &raw, &retired, &typed)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	if !typed {
		return 0, false, wire.ErrInboxDisposition
	}
	expires, valid := validArchivedDisposition(local, issuer, cursor, retired, now, digest, raw)
	if !valid {
		return 0, false, wire.ErrInboxDisposition
	}
	var count int64
	if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM clipboard_inbox_disposition_archive WHERE issuer=?", issuer).Scan(&count); err != nil {
		return 0, false, err
	}
	if count >= dispositionArchivePerIssuer {
		return 0, false, wire.ErrInboxCapacity
	}
	// An anticipated historical-key conflict is a business rejection, not
	// an unknown SQL write failure. Do not poison the runtime writer merely
	// to detect an existing key. Unexpected SQL errors remain fail-closed.
	if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM clipboard_inbox_disposition_archive WHERE issuer=? AND cursor=?", issuer, cursor).Scan(&count); err != nil {
		return 0, false, err
	}
	if count != 0 {
		return 0, false, wire.ErrInboxDisposition
	}
	// A clock rollback may leave a structurally valid old approval whose
	// envelope is still live. Leave it untouched and advance the scan key.
	// Check the historical key collision before deferral.
	if expires > now {
		return cursor, false, nil
	}
	// Copy exactly, not reconstructed JSON. A duplicate archive key is an
	// integrity error; never replace or silently skip a conflicting row.
	r, err := tx.ExecContext(ctx, `INSERT INTO clipboard_inbox_disposition_archive(issuer,cursor,digest,approval,retired_at,archived_at)
 SELECT issuer,cursor,digest,approval,retired_at,? FROM clipboard_inbox_dispositions WHERE issuer=? AND cursor=?`, now, issuer, cursor)
	if err != nil {
		return 0, false, err
	}
	if n, e := r.RowsAffected(); e != nil {
		return 0, false, e
	} else if n != 1 {
		return 0, false, wire.ErrBackupWitnessRunning
	}
	// Delete only if the exact archived record exists and the current cursor
	// still supersedes it. All writes are in one immediate transaction.
	r, err = tx.ExecContext(ctx, `DELETE FROM clipboard_inbox_dispositions
 WHERE issuer=? AND cursor=? AND typeof(issuer)='text' AND typeof(cursor)='integer'
 AND typeof(digest)='blob' AND typeof(approval)='blob' AND typeof(retired_at)='integer' AND EXISTS (
 SELECT 1 FROM clipboard_inbox_disposition_archive a
 WHERE a.issuer=clipboard_inbox_dispositions.issuer AND a.cursor=clipboard_inbox_dispositions.cursor
 AND a.digest=clipboard_inbox_dispositions.digest AND a.approval=clipboard_inbox_dispositions.approval
 AND a.retired_at=clipboard_inbox_dispositions.retired_at AND a.archived_at=?)
 AND EXISTS (SELECT 1 FROM clipboard_inbox_cursors c WHERE c.issuer=clipboard_inbox_dispositions.issuer AND typeof(c.cursor)='integer' AND typeof(c.digest)='blob' AND length(c.digest)=32 AND c.cursor>clipboard_inbox_dispositions.cursor)`, issuer, cursor, now)
	if err != nil {
		return 0, false, err
	}
	if n, e := r.RowsAffected(); e != nil {
		return 0, false, e
	} else if n != 1 {
		return 0, false, wire.ErrBackupWitnessRunning
	}
	return cursor, true, nil
}

// ArchiveClipboardDispositions is explicit offline maintenance. A failure
// before commit aborts the entire bounded batch. A commit or witness error
// may have an uncertain outcome; never infer success or retry blindly.
func (s *Store) ArchiveClipboardDispositions(ctx context.Context) (wire.DispositionArchiveResult, error) {
	return s.archiveClipboardDispositions(ctx, time.Now)
}

func (s *Store) archiveClipboardDispositions(ctx context.Context, clock func() time.Time) (result wire.DispositionArchiveResult, err error) {
	if s.receiptIndex != nil && s.receiptIndex.complete {
		return wire.DispositionArchiveResult{}, ErrHistoryIndex
	}

	defer func() {
		if err != nil {
			result = wire.DispositionArchiveResult{}
		}
	}()
	err = s.withOfflineMetadataTx(ctx, knownDispositionArchiveRejection, func(tx identityTx) error {
		return classifyDispositionBatch(ctx, tx, &result, s.identityFenced, clock)
	})
	return result, err
}

// Shared classifier; callers must own an offline transaction or a private preview image.
func classifyDispositionBatch(ctx context.Context, tx identityTx, result *wire.DispositionArchiveResult, fenced bool, clock func() time.Time) error {
	return classifyDispositionBatchWithQuota(ctx, tx, result, fenced, clock, nil)
}
func classifyDispositionBatchWithQuota(ctx context.Context, tx identityTx, result *wire.DispositionArchiveResult, fenced bool, clock func() time.Time, quota *rolloverPrincipalQuota) error {

	now := clock()
	cutoff := now.Add(-wire.MaxLifetime).Unix()
	before, e := dispositionArchiveSnapshot(ctx, tx, cutoff)
	if e != nil {
		return e
	}
	if before.Archived > dispositionArchiveTotal || before.ArchivePeakIssuer > dispositionArchivePerIssuer || before.Active > inboxDispositionsTotal {
		return wire.ErrInboxCapacity
	}
	if quota != nil && (before.Archived != 0 || quota.candidates != before.Candidates) {
		return ErrHistoryIndex
	}
	limit := min(int64(dispositionArchiveBatch), int64(dispositionArchiveTotal)-before.Archived, before.Candidates)
	if before.Candidates > 0 && limit == 0 {
		return wire.ErrInboxCapacity
	}
	var local network.NodeID
	if limit > 0 {
		local, e = dispositionArchiveLocal(ctx, tx, fenced)
		if e != nil {
			return e
		}
	}
	var afterIssuer network.NodeID
	firstIssuer := true
	for result.Moved < limit {
		var issuer network.NodeID
		var used int64
		var e error
		if quota == nil {
			issuer, used, e = nextDispositionArchiveIssuer(ctx, tx, cutoff, firstIssuer, afterIssuer)
		} else {
			issuer, used, e = quota.next()
		}
		if errors.Is(e, sql.ErrNoRows) {
			break
		}
		if e != nil {
			return e
		}
		if !network.ValidNodeID(issuer) || used < 0 || used >= dispositionArchivePerIssuer {
			return wire.ErrInboxDisposition
		}
		if !firstIssuer && issuer <= afterIssuer {
			return wire.ErrBackupWitnessRunning
		}
		if e = validateDispositionArchiveCursor(ctx, tx, issuer); e != nil {
			return e
		}
		firstIssuer = false
		afterIssuer = issuer
		// Scan each selected issuer in ascending cursor order, even if a valid
		// approval must be deferred. Never revisit it within this invocation.
		var afterCursor int64
		for used < dispositionArchivePerIssuer && result.Moved < limit {
			cursor, moved, e := archiveOneDisposition(ctx, tx, local, issuer, cutoff, now.Unix(), afterCursor)
			if e != nil {
				return e
			}
			if cursor == 0 {
				if afterCursor == 0 {
					return wire.ErrBackupWitnessRunning
				}
				break
			}
			if cursor <= afterCursor {
				return wire.ErrBackupWitnessRunning
			}
			afterCursor = cursor
			if moved {
				used++
				result.Moved++
				if quota != nil {
					quota.counts[string(issuer)]++
				}
			} else {
				result.Deferred++
			}
			if result.Moved+result.Deferred > before.Candidates {
				return wire.ErrBackupWitnessRunning
			}
		}
	}
	// Age/cursor candidates can all be live. That is a successful no-op,
	// distinct from no progress because the archive quota is exhausted.
	if result.Moved == 0 && before.Candidates > result.Deferred && (quota == nil || before.Candidates != result.Deferred+quota.skipped) {
		return wire.ErrInboxCapacity
	}
	result.Status, e = dispositionArchiveSnapshot(ctx, tx, cutoff)
	if e != nil {
		return e
	}
	if result.Status.Active != before.Active-result.Moved || result.Status.Archived != before.Archived+result.Moved || result.Status.Candidates != before.Candidates-result.Moved {
		return wire.ErrBackupWitnessRunning
	}
	// Each moved approval satisfied both age and expiry at the captured
	// integer wall-clock second. Reconfirm that bound just before commit;
	// conservatively reject any backward step, even if all rows might still
	// qualify. The next operation after this check is transaction commit.
	if result.Moved > 0 && clock().Unix() < now.Unix() {
		return wire.ErrDispositionArchiveClock
	}
	return nil
}
