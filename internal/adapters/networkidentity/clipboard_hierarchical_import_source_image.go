package networkidentity

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
)

// These owners contain only NEW retained private copies. They never borrow a
// live source writer, witness connection or callable mutation from the CLI.
type hierarchicalImportImage struct {
	home           *archiveDirectory
	dir            *archiveDirectory
	file           *os.File
	after          bool
	backing        *hierarchicalImportReservedFile
	closeAttempted bool
	closeErr       error
}

func (i *hierarchicalImportImage) validate() error {
	if i == nil || i.closeAttempted || i.home == nil || i.dir == nil || i.file == nil {
		return ErrClipboardHierarchicalImportSource
	}
	return errors.Join(i.home.validate(), i.dir.validate(), validateHierarchicalImportFile(filepath.Join(i.dir.path, "identity.db"), i.file), backupPrivateHandle(i.dir.lease, true))
}
func (i *hierarchicalImportImage) close() error {
	if i == nil {
		return nil
	}
	if i.closeAttempted {
		return i.closeErr
	}
	i.closeAttempted = true
	var e error
	if i.file != nil {
		if i.backing != nil {
			e = errors.Join(e, i.backing.close())
		} else {
			e = errors.Join(e, i.file.Close())
		}
	}
	if i.dir != nil {
		e = errors.Join(e, i.dir.lease.Close())
	}
	if i.home != nil {
		e = errors.Join(e, i.home.lease.Close())
	}
	i.closeErr = e
	return e
}
func (i *hierarchicalImportImage) checkpoint(ctx context.Context) (wire.BackupCheckpoint, error) {
	if e := i.validate(); e != nil {
		return wire.BackupCheckpoint{}, e
	}
	return checkpointWithImages(ctx, i.dir.path, i.dir.info, i.dir.lease, i.file, nil)
}

type hierarchicalImportPrediction struct {
	dir            *archiveDirectory
	before, after  *hierarchicalImportImage
	bundle         *hierarchicalImportBundle
	closeAttempted bool
	closeErr       error
}

func (p *hierarchicalImportPrediction) close() error {
	if p == nil {
		return nil
	}
	if p.closeAttempted {
		return p.closeErr
	}
	p.closeAttempted = true
	e := errors.Join(p.after.close(), p.before.close(), p.bundle.close())
	if p.dir != nil {
		e = errors.Join(e, p.dir.lease.Close())
	}
	p.closeErr = e
	return e
}

func hierarchicalImportPredictionPath(root, witness, path string, head segmentAuthorityHead, material ...[2]string) error {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || strings.TrimSpace(path) != path || len(path) > 4096 || strings.ContainsAny(path, "\x00\r\n") {
		return ErrClipboardHierarchicalImportSource
	}
	parent := filepath.Dir(path)
	canonical, e := filepath.EvalSymlinks(parent)
	if e != nil || canonical != parent {
		return ErrClipboardHierarchicalImportSource
	}
	protected := []string{filepath.Dir(root), witness, head.Primary, head.Replica, head.OldDirectory, head.OldReplica}
	for _, pair := range material {
		protected = append(protected, pair[0], pair[1])
	}
	related := func(a, b string) bool {
		rel, e := filepath.Rel(a, b)
		return e == nil && (rel == "." || rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
	}
	for _, old := range protected {
		if old == "" {
			continue
		}
		if related(old, path) || related(path, old) {
			return ErrClipboardHierarchicalImportSource
		}
		info, e := os.Stat(old)
		if errors.Is(e, os.ErrNotExist) {
			continue
		}
		if e != nil {
			return e
		}
		for ancestor := parent; ; ancestor = filepath.Dir(ancestor) {
			i, e := os.Stat(ancestor)
			if e != nil || os.SameFile(i, info) {
				return ErrClipboardHierarchicalImportSource
			}
			if filepath.Dir(ancestor) == ancestor {
				break
			}
		}
	}
	if _, e = os.Lstat(path); !errors.Is(e, os.ErrNotExist) {
		return ErrClipboardHierarchicalImportSource
	}
	return nil
}

func equalHierarchicalImportMailbox(ctx context.Context, a, b *hierarchicalImportImage, before wire.BackupCheckpoint) (err error) {
	if !before.MailboxPresent {
		return nil
	}
	sums := [2][32]byte{}
	for side, image := range []*hierarchicalImportImage{a, b} {
		path := filepath.Join(image.dir.path, "clipboard-mailbox.db")
		info, e := os.Lstat(path)
		if e != nil {
			return e
		}
		if info.Size() != before.MailboxBytes {
			return ErrClipboardHierarchicalImportSource
		}
		f, e := openPrivateMetadataRead(path, info)
		if e != nil {
			return e
		}
		h := sha256.New()
		buf := make([]byte, 64<<10)
		r := io.NewSectionReader(f, 0, before.MailboxBytes)
		var n int64
		for n < before.MailboxBytes {
			if e = ctx.Err(); e != nil {
				break
			}
			var read int
			read, e = r.Read(buf)
			if read > 0 {
				h.Write(buf[:read])
				n += int64(read)
			}
			if e != nil || read == 0 {
				break
			}
		}
		clear(buf)
		closeErr := f.Close()
		if e != nil && e != io.EOF {
			return errors.Join(e, closeErr)
		}
		if closeErr != nil {
			return closeErr
		}
		if n != before.MailboxBytes {
			return io.ErrUnexpectedEOF
		}
		copy(sums[side][:], h.Sum(nil))
	}
	if sums[0] != sums[1] {
		return ErrClipboardHierarchicalImportSource
	}
	return nil
}

// Create only fresh private homes/leases. Backing for ALL fixed files is
// acquired by the bundle before any image bytes or private SQL are written.
func prepareHierarchicalImportImage(path string) (image *hierarchicalImportImage, err error) {
	image = &hierarchicalImportImage{}
	// Keep the partial owner on error: the original caller closes it once and
	// retains the created names; it must never delete/retry a failed capture.
	image.home, err = hierarchicalStageCreateRoot(path)
	if err != nil {
		return image, err
	}
	image.dir, err = hierarchicalStageCreateRoot(filepath.Join(path, "network-fabric"))
	return image, err
}
