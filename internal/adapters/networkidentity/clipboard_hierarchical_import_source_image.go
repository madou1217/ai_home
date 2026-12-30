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
	home  *archiveDirectory
	dir   *archiveDirectory
	file  *os.File
	after bool
}

func (i *hierarchicalImportImage) validate() error {
	if i == nil || i.home == nil || i.dir == nil || i.file == nil {
		return ErrClipboardHierarchicalImportSource
	}
	return errors.Join(i.home.validate(), i.dir.validate(), validateHierarchicalImportFile(filepath.Join(i.dir.path, "identity.db"), i.file), backupPrivateHandle(i.dir.lease, true))
}
func (i *hierarchicalImportImage) close() error {
	if i == nil {
		return nil
	}
	var e error
	if i.file != nil {
		e = errors.Join(e, i.file.Close())
		i.file = nil
	}
	if i.dir != nil {
		e = errors.Join(e, i.dir.lease.Close())
		i.dir = nil
	}
	if i.home != nil {
		e = errors.Join(e, i.home.lease.Close())
		i.home = nil
	}
	return e
}
func (i *hierarchicalImportImage) checkpoint(ctx context.Context) (wire.BackupCheckpoint, error) {
	if e := i.validate(); e != nil {
		return wire.BackupCheckpoint{}, e
	}
	return checkpointWithImages(ctx, i.dir.path, i.dir.info, i.dir.lease, i.file, nil)
}

func cloneHierarchicalImportImage(ctx context.Context, path, sourceRoot string, source *os.File, before wire.BackupCheckpoint) (result *hierarchicalImportImage, err error) {
	image := &hierarchicalImportImage{}
	defer func() {
		if err != nil {
			err = errors.Join(err, image.close())
			result = nil
		}
	}()
	var e error
	// Retain actual AIH homes: the normal CLI can later inspect each image
	// with AIH_HOME_DIR=<prediction>/before|after, without a symlink, copy,
	// custom test-only Store adapter or accidental empty-root creation.
	image.home, e = hierarchicalStageCreateRoot(path)
	if e != nil {
		return nil, e
	}
	path = filepath.Join(path, "network-fabric")
	image.dir, e = hierarchicalStageCreateRoot(path)
	if e != nil {
		return nil, e
	}
	// StageCreateRoot already owns the exclusive directory lease. Reuse it;
	// opening a second flock lease on this same fresh root would refuse.
	if e = copyBindingPreview(ctx, source, filepath.Join(path, "identity.db"), before.IdentityBytes); e != nil {
		return nil, e
	}
	if before.MailboxPresent {
		mailbox := filepath.Join(sourceRoot, "clipboard-mailbox.db")
		info, e := os.Lstat(mailbox)
		if e != nil {
			return nil, e
		}
		f, e := openPrivateMetadataRead(mailbox, info)
		if e != nil {
			return nil, e
		}
		e = copyBindingPreview(ctx, f, filepath.Join(path, "clipboard-mailbox.db"), before.MailboxBytes)
		e = errors.Join(e, f.Close())
		if e != nil {
			return nil, e
		}
	}
	copied, e := checkpointWithLease(ctx, path, image.dir.info, image.dir.lease)
	if e != nil || copied != before {
		return nil, ErrClipboardHierarchicalImportSource
	}
	image.file, e = openFenceImage(path)
	if e != nil {
		return nil, e
	}
	if e = syncWitnessDirectory(path); e != nil {
		return nil, e
	}
	if e = image.validate(); e != nil {
		return nil, e
	}
	return image, nil
}

type hierarchicalImportPrediction struct {
	dir           *archiveDirectory
	before, after *hierarchicalImportImage
}

func (p *hierarchicalImportPrediction) close() error {
	if p == nil {
		return nil
	}
	e := errors.Join(p.after.close(), p.before.close())
	if p.dir != nil {
		e = errors.Join(e, p.dir.lease.Close())
		p.dir = nil
	}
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
