package networkidentity

import (
	"context"
	"errors"
	"os"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
)

type migrationArchiveEntry struct {
	dir  *archiveDirectory
	info os.FileInfo
	file *os.File
}
type migrationArchivePair struct {
	record  wire.MetadataArchiveRecord
	entries [2]migrationArchiveEntry
}

// Hold both cooperative archive-directory leases and exact file descriptors
// until the caller finishes the witnessed operation. No other archive
// maintenance can acquire either lease during the protected write.
func openMigrationReplicaPair(ctx context.Context, root string, w *witnessOwner, b wire.ReceiptIndexBinding, replica string) (result *migrationArchivePair, err error) {
	record, e := findArchive(ctx, w, b.Revision)
	if e != nil || record.Digest != b.Digest {
		return nil, ErrReceiptIndexRequired
	}
	p := &migrationArchivePair{record: record}
	defer func() {
		if result == nil {
			err = errors.Join(err, p.close())
		}
	}()
	for i, path := range []string{b.Directory, replica} {
		d, e := openArchiveDirectory(root, w.path, path)
		if e != nil {
			return nil, e
		}
		p.entries[i].dir = d
		f, info, e := openMigrationArchive(d, record)
		if e != nil {
			return nil, e
		}
		p.entries[i].file = f
		p.entries[i].info = info
	}
	if os.SameFile(p.entries[0].dir.info, p.entries[1].dir.info) || os.SameFile(p.entries[0].info, p.entries[1].info) {
		return nil, ErrReceiptIndexRequired
	}
	return p, nil
}
func (p *migrationArchivePair) close() (err error) {
	for i := len(p.entries) - 1; i >= 0; i-- {
		e := p.entries[i]
		if e.file != nil {
			err = errors.Join(err, e.file.Close())
		}
		if e.dir != nil {
			err = errors.Join(err, e.dir.lease.Close())
		}
	}
	return err
}
func (p *migrationArchivePair) verify(ctx context.Context) error {
	for _, x := range p.entries {
		if e := verifyArchiveHandle(ctx, x.dir, p.record, x.info, x.file, nil); e != nil {
			return e
		}
		if e := syncMigrationArchive(ctx, x.dir, p.record, x.info, x.file); e != nil {
			return e
		}
	}
	for _, x := range p.entries {
		if e := validateBackupHandle(backupFile{x.dir.filename(p.record.Revision), x.info}, x.file); e != nil {
			return e
		}
		current, e := os.Lstat(x.dir.filename(p.record.Revision))
		if e != nil || !sameBackupFile(x.info, current) {
			return ErrReceiptIndexRequired
		}
		if e = x.dir.validate(); e != nil {
			return e
		}
	}
	return ctx.Err()
}
