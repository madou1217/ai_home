package networkidentity

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
	"github.com/madou1217/ai_home/internal/adapters/sqlitefile"
	"modernc.org/sqlite/vfs"
)

// Conservative input caps for the first preview release. Identity, its
// rollback journal, the memory-backed rebuild and an optional mailbox copy
// coexist. These are input/workspace limits, not an OS memory quota.
const compactionIdentityLimit int64 = 64 << 20
const compactionCombinedLimit int64 = 128 << 20

func compactionCheckpoint(ctx context.Context, root string, info os.FileInfo, lease, source *os.File) (wire.BackupCheckpoint, error) {
	return checkpointWithImageLimits(ctx, root, info, lease, source, nil, compactionIdentityLimit, compactionCombinedLimit)
}

var ErrIdentityCompactionPreview = errors.New("network_identity_compaction_preview_invalid")

// PreviewIdentityCompaction holds both offline leases and verifies v5's
// mandatory authority, but never promotes the witness or writes either
// protected DB. The result is an estimate, not a recovery commitment.
func PreviewIdentityCompaction(ctx context.Context, root, required, expected string) (result wire.IdentityCompactionPreview, err error) {
	if !wire.ValidBackupDigest(expected) {
		return result, ErrIdentityCompactionPreview
	}
	err = withSchemaFenceWitness(ctx, root, required, func(info os.FileInfo, lease *os.File, w *fenceWitness) (e error) {
		source, e := openFenceImage(root)
		if e != nil {
			return e
		}
		defer func() { e = errors.Join(e, source.Close()) }()
		before, e := compactionCheckpoint(ctx, root, info, lease, source)
		if e != nil || before.Digest != expected || before.Digest != w.record.Digest || before.IdentityBytes > compactionIdentityLimit || before.IdentityBytes+before.MailboxBytes > compactionCombinedLimit {
			return ErrIdentityCompactionPreview
		}
		fenced, proof, e := inspectFenceImage(ctx, source)
		if e != nil || !fenced {
			return ErrIdentityCompactionPreview
		}
		b, e := bindingFromImage(ctx, source)
		if e != nil || b == nil || b.SegmentedHistory || !b.MigratedReceipts {
			return ErrIdentityCompactionPreview
		}
		if e = checkReceiptPublicationPolicy(ctx, w.witnessOwner, b); e != nil {
			return e
		}
		if e = verifyRotationPreimage(ctx, root, w.witnessOwner, source, *b); e != nil {
			return e
		}
		size, free, e := compactionPageStats(ctx, source)
		if e != nil {
			return e
		}
		result = wire.IdentityCompactionPreview{BeforeDigest: before.Digest, PreviewDigest: before.Digest, IdentityBytes: before.IdentityBytes, PreviewBytes: before.IdentityBytes, PageSize: size, FreePages: free}
		{
			// Even with no wholly free pages a rebuild may pack partially full B-trees.
			after, e := predictIdentityMutation(ctx, root, source, before, func(dir string, f *os.File) error {
				if e := vacuumIdentityImage(ctx, dir, f); e != nil {
					return e
				}
				fenced, post, e := inspectFenceImage(ctx, f)
				if e != nil || !fenced || post != proof {
					return ErrIdentityCompactionPreview
				}
				actual, e := bindingFromImage(ctx, f)
				if e != nil || actual == nil || *actual != *b {
					return ErrIdentityCompactionPreview
				}
				if e = verifyRotationPreimage(ctx, root, w.witnessOwner, f, *b); e != nil {
					return e
				}
				_, free, e := compactionPageStats(ctx, f)
				if e != nil || free != 0 {
					return ErrIdentityCompactionPreview
				}
				return nil
			})
			if e != nil {
				return e
			}
			if after.IdentityBytes > compactionIdentityLimit || after.MailboxBytes != before.MailboxBytes || after.MailboxPresent != before.MailboxPresent {
				return ErrIdentityCompactionPreview
			}
			result.PreviewDigest = after.Digest
			result.PreviewBytes = after.IdentityBytes
			result.ReclaimableBytes = max(0, before.IdentityBytes-after.IdentityBytes)
		}
		checked, e := compactionCheckpoint(ctx, root, info, lease, source)
		if e != nil || checked != before {
			return ErrIdentityCompactionPreview
		}
		return nil
	})
	if err != nil {
		result = wire.IdentityCompactionPreview{}
	}
	return result, err
}

func compactionPageStats(ctx context.Context, source *os.File) (size, free int64, err error) {
	i, e := source.Stat()
	if e != nil {
		return 0, 0, e
	}
	name, owner, e := vfs.New(archivePinnedFS{file: source, size: i.Size()})
	if e != nil {
		return 0, 0, e
	}
	defer func() { err = errors.Join(err, owner.Close()) }()
	db, e := sql.Open("sqlite", "file:identity.db?mode=ro&immutable=1&_pragma=query_only(1)&vfs="+name)
	if e != nil {
		return 0, 0, e
	}
	db.SetMaxOpenConns(1)
	defer func() { err = errors.Join(err, db.Close()) }()
	var count int64
	if e = db.QueryRowContext(ctx, "PRAGMA main.page_size").Scan(&size); e != nil {
		return 0, 0, e
	}
	if e = db.QueryRowContext(ctx, "PRAGMA main.page_count").Scan(&count); e != nil {
		return 0, 0, e
	}
	if e = db.QueryRowContext(ctx, "PRAGMA main.freelist_count").Scan(&free); e != nil {
		return 0, 0, e
	}
	if size < 512 || size > 65536 || size&(size-1) != 0 || count <= 0 || count > backupMaxFileBytes/size || count*size != i.Size() || free < 0 || free >= count {
		return 0, 0, ErrIdentityCompactionPreview
	}
	return size, free, nil
}

// Caller holds the installation lease and authorizes either a private copy
// or an independently precommitted protected image.
func vacuumIdentityImage(ctx context.Context, dir string, source *os.File) (err error) {
	path := filepath.Join(dir, "identity.db")
	i, e := os.Lstat(path)
	if e != nil {
		return e
	}
	if e = validateBackupHandle(backupFile{path, i}, source); e != nil {
		return e
	}
	u := sqlitefile.URL(path)
	q := u.Query()
	q.Set("mode", "rw")
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "synchronous(EXTRA)")
	q.Add("_pragma", "temp_store(MEMORY)")
	u.RawQuery = q.Encode()
	db, e := sql.Open("sqlite", u.String())
	if e != nil {
		return e
	}
	db.SetMaxOpenConns(1)
	defer func() { err = errors.Join(err, db.Close()) }()
	conn, e := db.Conn(ctx)
	if e != nil {
		return e
	}
	defer func() { err = errors.Join(err, conn.Close()) }()
	var journal string
	var sync, temp int
	if e = conn.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&journal); e != nil {
		return e
	}
	if e = conn.QueryRowContext(ctx, "PRAGMA synchronous").Scan(&sync); e != nil {
		return e
	}
	if e = conn.QueryRowContext(ctx, "PRAGMA temp_store").Scan(&temp); e != nil {
		return e
	}
	if journal != "delete" || sync != 3 || temp != 2 {
		return ErrIdentityCompactionPreview
	}
	if e = requireFenceIntegrity(ctx, conn); e != nil {
		return e
	}
	if _, e = conn.ExecContext(ctx, "VACUUM"); e != nil {
		return e
	}
	return requireFenceIntegrity(ctx, conn)
}
