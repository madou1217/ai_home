package clipboardruntime

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/madou1217/ai_home/application/clipboard"
	n "github.com/madou1217/ai_home/core/network"
	"github.com/madou1217/ai_home/internal/adapters/diskspace"
	"github.com/madou1217/ai_home/internal/adapters/sqlitefile"
	nf "github.com/madou1217/ai_home/internal/runtime/networkfabric"
	_ "modernc.org/sqlite"
)

const bulkRetention = 15 * time.Minute
const bulkTrustLookupTimeout = time.Second

// The caller owns the exclusive Fabric identity-directory lease for the full
// lifetime of this database. Plaintext chunks are local private cache data.
// trust reads current persisted peer trust for admission and reclamation; it
// is bounded per call, never consults manager state, and nil fails closed.
type BulkReceiver struct {
	db       *sql.DB
	root     string
	maxBytes int
	minFree  int64
	trust    func(context.Context, n.NodeID) (n.TrustRecord, error)
}

func OpenBulkReceiver(ctx context.Context, root string, maxBytes int, minFree int64, trust func(context.Context, n.NodeID) (n.TrustRecord, error)) (*BulkReceiver, error) {
	if maxBytes < DefaultBulkMaxBytes || maxBytes > MaxBulkBytes || minFree < DefaultBulkMinFreeBytes || trust == nil {
		return nil, clipboard.ErrInvalidInput
	}
	// Two incomplete packages plus metadata and page overhead. Journal and
	// spool files are additional bounded disk consumers, not part of this cap.
	quota := 2*int64(maxBytes) + (64 << 20)
	pageLimit := quota / 4096

	info, e := os.Lstat(root)
	if e != nil {
		return nil, e
	}
	if !filepath.IsAbs(root) || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return nil, clipboard.ErrInvalidInput
	}
	path := filepath.Join(root, "clipboard-bulk.db")
	f, e := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e == nil {
		if e = f.Close(); e != nil {
			return nil, e
		}
	} else if !errors.Is(e, os.ErrExist) {
		return nil, e
	}
	for _, suffix := range []string{"", "-journal", "-wal", "-shm"} {
		info, e = os.Lstat(path + suffix)
		if e != nil && suffix != "" && errors.Is(e, os.ErrNotExist) {
			continue
		}
		if e != nil {
			return nil, e
		}
		if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
			return nil, clipboard.ErrInvalidInput
		}
	}
	u := sqlitefile.URL(path)
	q := u.Query()
	q.Set("mode", "rw")
	q.Set("_txlock", "immediate")
	for _, pragma := range []string{"foreign_keys(1)", "busy_timeout(5000)", "journal_mode(DELETE)", "synchronous(FULL)", "secure_delete(1)", fmt.Sprintf("max_page_count(%d)", pageLimit)} {
		q.Add("_pragma", pragma)
	}
	u.RawQuery = q.Encode()
	db, e := sql.Open("sqlite", u.String())
	if e != nil {
		return nil, e
	}
	db.SetMaxOpenConns(1)
	var pageSize, pageCount, actualLimit int64
	if e = db.QueryRowContext(ctx, "PRAGMA page_size").Scan(&pageSize); e != nil {
		db.Close()
		return nil, e
	}
	if e = db.QueryRowContext(ctx, "PRAGMA page_count").Scan(&pageCount); e != nil {
		db.Close()
		return nil, e
	}
	if e = db.QueryRowContext(ctx, "PRAGMA max_page_count").Scan(&actualLimit); e != nil {
		db.Close()
		return nil, e
	}
	if pageSize != 4096 || pageCount > pageLimit || actualLimit != pageLimit {
		db.Close()
		return nil, fmt.Errorf("fabric bulk database page size or quota mismatch")
	}

	keep := false
	defer func() {
		if !keep {
			db.Close()
		}
	}()
	_, e = db.ExecContext(ctx, `
 CREATE TABLE IF NOT EXISTS bulk_jobs(
  peer TEXT NOT NULL,epoch INTEGER NOT NULL,digest TEXT NOT NULL,
  total INTEGER NOT NULL,updated INTEGER NOT NULL,complete INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY(peer,epoch,digest));
 CREATE TABLE IF NOT EXISTS bulk_chunks(
  peer TEXT NOT NULL,epoch INTEGER NOT NULL,digest TEXT NOT NULL,
  idx INTEGER NOT NULL,sha TEXT NOT NULL,data BLOB,
  PRIMARY KEY(peer,epoch,digest,idx),
  FOREIGN KEY(peer,epoch,digest) REFERENCES bulk_jobs(peer,epoch,digest) ON DELETE CASCADE);
 `)
	if e != nil {
		return nil, e
	}
	r := &BulkReceiver{db: db, root: root, maxBytes: maxBytes, minFree: minFree, trust: trust}
	if e = r.prune(ctx); e != nil {
		return nil, e
	}
	keep = true
	return r, nil
}
func (r *BulkReceiver) Close() error { return r.db.Close() }

// prune is the startup and periodic sweep: expiry and stale incomplete receipt
// reclamation share one transaction so a reclaimed slot is observable at once.
func (r *BulkReceiver) prune(ctx context.Context) error {
	tx, e := r.db.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	if _, e = tx.ExecContext(ctx, "DELETE FROM bulk_jobs WHERE updated < ?", time.Now().Add(-bulkRetention).UnixMilli()); e != nil {
		return e
	}
	if e = r.reconcileIncomplete(ctx, tx); e != nil {
		return e
	}
	return tx.Commit()
}

// reconcileIncomplete reclaims incomplete receipts whose persisted epoch is no
// longer the peer's current authorized channel. Only complete=0 rows are ever
// selected or deleted, so completed receipts and published history survive.
// The persisted epoch is the cached admission epoch: a higher current epoch, or
// the same epoch without trusted Fabric bulk scope, means the old channel can
// no longer resume that receipt. A regression (current epoch below the cached
// one) is an inconsistency, not a revocation. The distinct rows are closed
// before any trust lookup or delete, and storage failures or invalid records
// return an error rather than being read as revocation.
func (r *BulkReceiver) reconcileIncomplete(ctx context.Context, tx *sql.Tx) error {
	if r.trust == nil {
		return n.ErrTrust
	}
	type peerEpoch struct {
		peer  n.NodeID
		epoch uint64
	}
	// Admission permits at most two incomplete packages, hence at most two
	// distinct (peer, epoch) pairs. Reject unexpected extra pairs rather than
	// silently ignoring them.
	rows, e := tx.QueryContext(ctx, "SELECT DISTINCT peer,epoch FROM bulk_jobs WHERE complete=0 LIMIT 3")
	if e != nil {
		return e
	}
	var jobs []peerEpoch
	for rows.Next() {
		var peer string
		var epoch uint64
		if e = rows.Scan(&peer, &epoch); e != nil {
			rows.Close()
			return e
		}
		jobs = append(jobs, peerEpoch{peer: n.NodeID(peer), epoch: epoch})
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return e
	}
	if len(jobs) > 2 {
		return nf.ErrCapacity
	}
	for _, job := range jobs {
		record, e := r.readReceiptTrust(ctx, job.peer)
		if e != nil {
			return e
		}
		switch {
		case record.Epoch < job.epoch:
			return n.ErrEpoch
		case record.Epoch > job.epoch:
			// The cached channel epoch was superseded.
		case record.State != n.Trusted || !record.AllowedServices[FabricBulkService]:
			// Same epoch no longer authorizes Fabric bulk.
		default:
			continue
		}
		if _, e = tx.ExecContext(ctx, "DELETE FROM bulk_jobs WHERE peer=? AND epoch=? AND complete=0", string(job.peer), job.epoch); e != nil {
			return e
		}
	}
	return nil
}

// readReceiptTrust treats an unavailable or invalid record as an error, never
// as evidence for deleting a receipt.
func (r *BulkReceiver) readReceiptTrust(ctx context.Context, peer n.NodeID) (n.TrustRecord, error) {
	if r.trust == nil {
		return n.TrustRecord{}, n.ErrTrust
	}
	life, cancel := context.WithTimeout(ctx, bulkTrustLookupTimeout)
	defer cancel()
	record, e := r.trust(life, peer)
	if e != nil {
		return n.TrustRecord{}, e
	}
	if e = life.Err(); e != nil {
		return n.TrustRecord{}, e
	}
	if e = n.ValidateTrustRecord(record); e != nil {
		return n.TrustRecord{}, e
	}
	if record.Node != peer {
		return n.TrustRecord{}, n.ErrIdentity
	}
	return record, nil
}

// authorize checks the channel's pinned peer, epoch and scope against current
// persisted trust before a receipt is created or extended. Ordinary disconnects
// on the current trusted epoch keep their partial receipt and may resume.
func (r *BulkReceiver) authorize(ctx context.Context, peer n.NodeID, epoch uint64) error {
	record, e := r.readReceiptTrust(ctx, peer)
	if e != nil {
		return e
	}
	if record.Epoch != epoch {
		return n.ErrEpoch
	}
	if record.State != n.Trusted {
		return n.ErrTrust
	}
	if !record.AllowedServices[FabricBulkService] {
		return n.ErrService
	}
	return nil
}
func (r *BulkReceiver) RunCleanup(ctx context.Context) {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			_ = r.prune(ctx)
		}
	}
}
func (r *BulkReceiver) preflight(ctx context.Context, k bulkKey, h bulkHeader) (bulkReceipt, error) {
	tx, e := r.db.BeginTx(ctx, nil)
	if e != nil {
		return bulkReceipt{}, e
	}
	defer tx.Rollback()
	if _, e = tx.ExecContext(ctx, "DELETE FROM bulk_jobs WHERE updated < ?", time.Now().Add(-bulkRetention).UnixMilli()); e != nil {
		return bulkReceipt{}, e
	}
	if e = r.reconcileIncomplete(ctx, tx); e != nil {
		return bulkReceipt{}, e
	}
	if e = r.authorize(ctx, k.Peer, k.Epoch); e != nil {
		return bulkReceipt{}, e
	}
	ack, e := bulkPreflight(ctx, tx, k, h)
	if e != nil {
		return ack, e
	}
	if ack.Need {
		// Conservatively account for full DB growth, final spool, staged file
		// and rollback journal; do not depend on unverified SQLite free pages.
		if e = diskspace.Require(r.root, 4*int64(h.Total), r.minFree); e != nil {
			return ack, e
		}
	}
	return ack, tx.Commit()
}
func bulkPreflight(ctx context.Context, tx *sql.Tx, k bulkKey, h bulkHeader) (bulkReceipt, error) {
	ack := bulkReceipt{Digest: h.Digest, Index: h.Index}
	var total, complete int
	e := tx.QueryRowContext(ctx, "SELECT total,complete FROM bulk_jobs WHERE peer=? AND epoch=? AND digest=?", k.Peer, k.Epoch, k.Digest).Scan(&total, &complete)
	if errors.Is(e, sql.ErrNoRows) {
		var count int
		if e = tx.QueryRowContext(ctx, "SELECT count(*) FROM bulk_jobs WHERE complete=0").Scan(&count); e != nil {
			return ack, e
		}
		if count >= 2 {
			return ack, nf.ErrCapacity
		}
		ack.Need = true
		return ack, nil
	}
	if e != nil {
		return ack, e
	}
	if total != h.Total {
		return ack, clipboard.ErrInvalidInput
	}
	var sha string
	var data []byte
	e = tx.QueryRowContext(ctx, "SELECT sha,data FROM bulk_chunks WHERE peer=? AND epoch=? AND digest=? AND idx=?", k.Peer, k.Epoch, k.Digest, h.Index).Scan(&sha, &data)
	if errors.Is(e, sql.ErrNoRows) && complete == 0 {
		ack.Need = true
		return ack, nil
	}
	if e != nil {
		return ack, e
	}
	if sha != h.ChunkSHA {
		return ack, ErrSyncSHAMismatch
	}
	if complete != 0 {
		ack.Complete = true
		return ack, nil
	}
	if len(data) != min(bulkChunk, h.Total-h.Index*bulkChunk) || sha256HexBytes(data) != sha {
		return ack, ErrSyncSHAMismatch
	}
	return ack, nil
}
func (r *BulkReceiver) store(ctx context.Context, s *clipboard.Service, k bulkKey, h bulkHeader, data []byte) (bulkReceipt, error) {
	tx, e := r.db.BeginTx(ctx, nil)
	if e != nil {
		return bulkReceipt{}, e
	}
	defer tx.Rollback()
	// Reclaim stale incomplete slots first, then prove the current channel is
	// still the peer's authorized epoch before any write. A revoked old channel
	// can therefore neither recreate nor extend a reclaimed receipt.
	if e = r.reconcileIncomplete(ctx, tx); e != nil {
		return bulkReceipt{}, e
	}
	if e = r.authorize(ctx, k.Peer, k.Epoch); e != nil {
		return bulkReceipt{}, e
	}
	ack, e := bulkPreflight(ctx, tx, k, h)
	if e != nil || !ack.Need {
		return ack, e
	}
	if e = diskspace.Require(r.root, 4*int64(h.Total), r.minFree); e != nil {
		return ack, e
	}
	ack.Need = false
	now := time.Now().UnixMilli()
	if _, e = tx.ExecContext(ctx, "INSERT INTO bulk_jobs(peer,epoch,digest,total,updated) VALUES(?,?,?,?,?) ON CONFLICT(peer,epoch,digest) DO UPDATE SET updated=excluded.updated", k.Peer, k.Epoch, k.Digest, h.Total, now); e != nil {
		return ack, e
	}
	if _, e = tx.ExecContext(ctx, "INSERT INTO bulk_chunks(peer,epoch,digest,idx,sha,data) VALUES(?,?,?,?,?,?)", k.Peer, k.Epoch, k.Digest, h.Index, h.ChunkSHA, data); e != nil {
		return ack, e
	}
	var count int
	if e = tx.QueryRowContext(ctx, "SELECT count(*) FROM bulk_chunks WHERE peer=? AND epoch=? AND digest=?", k.Peer, k.Epoch, k.Digest).Scan(&count); e != nil {
		return ack, e
	}
	if count == (h.Total+bulkChunk-1)/bulkChunk {
		if e = diskspace.Require(r.root, 3*int64(h.Total), r.minFree); e != nil {
			return ack, e
		}
		// Stream verified chunks into an unnamed private spool, then ingest.
		// No whole-file buffer is needed for file packages.
		rows, e := tx.QueryContext(ctx, "SELECT idx,sha,data FROM bulk_chunks WHERE peer=? AND epoch=? AND digest=? ORDER BY idx", k.Peer, k.Epoch, k.Digest)
		if e != nil {
			return ack, e
		}
		spool, e := os.CreateTemp(r.root, "bulk-in-*.tmp")
		if e != nil {
			rows.Close()
			return ack, e
		}
		defer spool.Close()
		if e = os.Remove(spool.Name()); e != nil {
			rows.Close()
			spool.Close()
			_ = os.Remove(spool.Name())
			return ack, e
		}
		digest := sha256.New()
		out := io.MultiWriter(spool, digest)
		written := 0
		index := 0
		for rows.Next() {
			var i int
			var sha string
			var part []byte
			if e = rows.Scan(&i, &sha, &part); e != nil {
				rows.Close()
				return ack, e
			}
			if i != index || len(part) != min(bulkChunk, h.Total-i*bulkChunk) || sha256HexBytes(part) != sha || len(part) > h.Total-written {
				rows.Close()
				return ack, ErrSyncSHAMismatch
			}
			n, e := out.Write(part)
			if e != nil || n != len(part) {
				rows.Close()
				if e == nil {
					e = io.ErrShortWrite
				}
				return ack, e
			}
			written += n
			index++
		}
		e = rows.Err()
		rows.Close()
		if e != nil {
			return ack, e
		}
		if index != count || written != h.Total || hex.EncodeToString(digest.Sum(nil)) != h.Digest {
			return ack, ErrSyncSHAMismatch
		}
		if e = ctx.Err(); e != nil {
			return ack, e
		}
		// History and cache use separate databases. If a crash occurs between
		// ingest and commit, a fresh confirmed retry is deduplicated by history.
		if _, e = spool.Seek(0, io.SeekStart); e != nil {
			return ack, e
		}
		if e = ingestBulk(ctx, s, k.Peer, spool, h.Total, r.maxBytes, r.minFree); e != nil {
			return ack, e
		}
		if _, e = tx.ExecContext(ctx, "UPDATE bulk_chunks SET data=NULL WHERE peer=? AND epoch=? AND digest=?", k.Peer, k.Epoch, k.Digest); e != nil {
			return ack, e
		}
		if _, e = tx.ExecContext(ctx, "UPDATE bulk_jobs SET complete=1,updated=? WHERE peer=? AND epoch=? AND digest=?", now, k.Peer, k.Epoch, k.Digest); e != nil {
			return ack, e
		}
		if _, e = tx.ExecContext(ctx, "DELETE FROM bulk_jobs WHERE rowid IN (SELECT rowid FROM bulk_jobs WHERE complete=1 ORDER BY updated DESC,rowid DESC LIMIT -1 OFFSET 32)"); e != nil {
			return ack, e
		}
		ack.Complete = true
	}
	return ack, tx.Commit()
}
