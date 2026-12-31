package networkidentity

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
)

var ErrClipboardHierarchicalImportBundle = errors.New("clipboard_hierarchical_import_bundle_refused: retain WB/B/A, backing and original failure")

const hierarchicalImportBundleFormat = "w7-import-owned-bundle/1"

type hierarchicalImportBundleEvidence struct {
	Format               string `json:"format"`
	Owner                string `json:"owner"`
	Operation            string `json:"operation"`
	ManifestSHA256       string `json:"manifestSHA256"`
	ManifestBytes        int64  `json:"manifestBytes,string"`
	ChargedBytes         int64  `json:"chargedBytes,string"`
	AllocatedBytesAtSeal int64  `json:"allocatedBytesAtSeal,string"`
	BackedFiles          int    `json:"backedFiles"`
}

type hierarchicalImportBundleFile struct {
	Role     string                    `json:"role"`
	Path     string                    `json:"relativePath"`
	Bytes    int64                     `json:"bytes,string"`
	Capacity int64                     `json:"capacity,string"`
	Backing  hierarchicalImportBacking `json:"backing"`
	SHA256   string                    `json:"sha256"`
}

// The result receipt is owned/backed before copying, but it references the
// inventory hash and is written AFTER sealing. Its contents are deliberately
// not a self-input to that inventory or an authority/recovery selector.
type hierarchicalImportBundleAuxiliary struct {
	Path     string                    `json:"relativePath"`
	Capacity int64                     `json:"capacity,string"`
	Backing  hierarchicalImportBacking `json:"backing"`
}

type hierarchicalImportFileIdentity struct {
	Volume uint64 `json:"volume,string"`
	FileID uint64 `json:"fileID,string"`
}

type hierarchicalImportBundleInventory struct {
	Format                          string                            `json:"format"`
	Owner                           string                            `json:"owner"`
	Operation                       string                            `json:"operation"`
	SourceBinding                   hierarchicalImportSourceBinding   `json:"sourceBinding"`
	Before                          wire.BackupCheckpoint             `json:"before"`
	After                           wire.BackupCheckpoint             `json:"after"`
	OriginalWitnessPath             string                            `json:"originalWitnessPath"`
	OriginalWitnessBinding          string                            `json:"originalWitnessBinding"`
	OriginalWitnessRecord           wire.BackupWitnessStatus          `json:"originalWitnessRecord"`
	OriginalWitnessImage            hierarchicalImportFileIdentity    `json:"originalWitnessImage"`
	OriginalWitnessLease            hierarchicalImportFileIdentity    `json:"originalWitnessLease"`
	WitnessPhysical                 string                            `json:"witnessPhysicalSHA256"`
	WitnessSchema                   string                            `json:"witnessSchemaSHA256"`
	WitnessRows                     string                            `json:"witnessRowsSHA256"`
	ChargedBytes                    int64                             `json:"chargedBytes,string"`
	Files                           []hierarchicalImportBundleFile    `json:"files"`
	ResultReceipt                   hierarchicalImportBundleAuxiliary `json:"unsealedResultReceipt"`
	CreditIsNotSQLiteJournalBacking bool                              `json:"creditIsNotSQLiteJournalBacking"`
	LiveImportAdmitted              bool                              `json:"liveImportAdmitted"`
}

type hierarchicalImportBundle struct {
	reservation                         *hierarchicalImportReservation
	prediction                          *hierarchicalImportPrediction // borrowed, never closed here
	parent                              *os.File
	parentInfo                          os.FileInfo
	beforeWB                            hierarchicalImportWitnessBefore
	beforeSource                        wire.BackupCheckpoint
	witness, credit, inventory, receipt *hierarchicalImportReservedFile
	sealed                              bool
	parentCloseAttempted                bool
	parentCloseErr                      error
}

// Account retained WB/B/A + physically held finish credit + the private SQL
// rollback journal's separate worst-case obligation + directory/allocator
// slack. The journal headroom is NOT labelled a backed VFS reservation.
// No cap from the legacy history/authority format is increased.
func hierarchicalImportBundleImageLimit(wb hierarchicalImportWitnessBefore, before wire.BackupCheckpoint, budget int64) (int64, error) {
	if wb.file == nil || wb.file.Size() < 100 || wb.file.Size() > schemaFenceWitnessLimit || before.IdentityBytes < 100 || before.IdentityBytes > compactionIdentityLimit || before.MailboxBytes < 0 || before.MailboxPresent && before.MailboxBytes < 100 || before.MailboxBytes > compactionCombinedLimit-before.IdentityBytes || !before.MailboxPresent && before.MailboxBytes != 0 || budget <= 0 {
		return 0, ErrClipboardHierarchicalImportBundle
	}
	fixed := int64(schemaFenceWitnessLimit) + 24*hierarchicalImportAllocationUnit
	for _, n := range []int64{wb.file.Size(), before.IdentityBytes, before.MailboxBytes, before.MailboxBytes} {
		if n == 0 {
			continue
		}
		rounded, e := hierarchicalImportRounded(n)
		if e != nil || rounded > math.MaxInt64-fixed {
			return 0, ErrClipboardHierarchicalLimit
		}
		fixed += rounded
	}
	if fixed >= budget {
		return 0, ErrClipboardHierarchicalLimit
	}
	// A plus two nonborrowable credit slices plus one actual SQL-journal
	// obligation. All coexist; do not take max or release credit to make room.
	limit := (budget - fixed) / 4 / hierarchicalImportAllocationUnit * hierarchicalImportAllocationUnit
	if limit > compactionIdentityLimit {
		limit = compactionIdentityLimit
	}
	if limit < before.IdentityBytes || limit < 64<<10 {
		return 0, ErrClipboardHierarchicalLimit
	}
	return limit, nil
}

func captureHierarchicalImportBundle(ctx context.Context, p *hierarchicalImportPrediction, sourceRoot, op string, source *os.File, w *fenceWitness, wb hierarchicalImportWitnessBefore, before wire.BackupCheckpoint, budget, limit int64) error {
	if p == nil || p.dir == nil || p.bundle != nil || source == nil || wb.record.Digest != before.Digest {
		return ErrClipboardHierarchicalImportBundle
	}
	checked, e := hierarchicalImportBundleImageLimit(wb, before, budget)
	if e != nil || checked != limit {
		return errors.Join(ErrClipboardHierarchicalImportBundle, e)
	}
	b := &hierarchicalImportBundle{prediction: p, beforeWB: wb, beforeSource: before}
	p.bundle = b // register partial ownership BEFORE any subsequent acquire
	parentPath := filepath.Dir(p.dir.path)
	b.parent, e = openArchiveReadHandle(parentPath)
	if e != nil {
		return e
	}
	b.parentInfo, e = b.parent.Stat()
	if e != nil {
		return e
	}
	if e = errors.Join(syncHierarchicalImportDirectory(b.parent), p.dir.validate(), b.validateParent()); e != nil {
		return e
	}
	p.before, e = prepareHierarchicalImportImage(filepath.Join(p.dir.path, "before"))
	if e != nil {
		return e
	}
	p.after, e = prepareHierarchicalImportImage(filepath.Join(p.dir.path, "after"))
	if e != nil {
		return e
	}
	needs := []hierarchicalImportFileNeed{
		{"WB", "witness-before.db", p.dir, wb.file.Size()},
		{"B.identity", "identity.db", p.before.dir, before.IdentityBytes},
		{"A.identity", "identity.db", p.after.dir, limit},
		{"finish-credit", "finish.credit", p.dir, 2*limit + schemaFenceWitnessLimit},
		{"inventory", "import-bundle.json", p.dir, hierarchicalStageSealLimit},
		{"source-receipt", "source-prediction.json", p.dir, hierarchicalStageSealLimit},
	}
	if before.MailboxPresent {
		needs = append(needs, hierarchicalImportFileNeed{"B.mailbox", "clipboard-mailbox.db", p.before.dir, before.MailboxBytes}, hierarchicalImportFileNeed{"A.mailbox", "clipboard-mailbox.db", p.after.dir, before.MailboxBytes})
	}
	b.reservation, e = newHierarchicalImportReservation(op, needs, budget)
	if e != nil {
		return e
	}
	if e = b.reservation.acquire(ctx); e != nil {
		return e
	}
	b.witness, e = b.reservation.child("WB")
	if e != nil {
		return e
	}
	b.credit, e = b.reservation.child("finish-credit")
	if e != nil {
		return e
	}
	b.inventory, e = b.reservation.child("inventory")
	if e != nil {
		return e
	}
	b.receipt, e = b.reservation.child("source-receipt")
	if e != nil {
		return e
	}
	p.before.backing, e = b.reservation.child("B.identity")
	if e != nil {
		return e
	}
	p.after.backing, e = b.reservation.child("A.identity")
	if e != nil {
		return e
	}
	p.before.file = p.before.backing.file
	p.after.file = p.after.backing.file
	// The credit retains a real allocated logical range across Close/restart;
	// it is not a sparse length or a promise to release space before SQLite.
	if e = b.credit.file.Truncate(b.credit.need.limit); e != nil {
		return e
	}
	if e = errors.Join(syncHierarchicalImportFile(b.credit.file), b.credit.validate()); e != nil {
		return e
	}
	if e = captureHierarchicalImportWitnessSnapshot(ctx, b.witness, wb, w); e != nil {
		return e
	}
	if _, e = copyHierarchicalImportReserved(ctx, p.before.backing, source, before.IdentityBytes); e != nil {
		return e
	}
	if _, e = copyHierarchicalImportReserved(ctx, p.after.backing, source, before.IdentityBytes); e != nil {
		return e
	}
	if before.MailboxPresent {
		path := filepath.Join(sourceRoot, "clipboard-mailbox.db")
		info, e := os.Lstat(path)
		if e != nil {
			return e
		}
		if info.Size() != before.MailboxBytes {
			return ErrClipboardHierarchicalImportBundle
		}
		mailbox, e := openPrivateMetadataRead(path, info)
		if e != nil {
			return e
		}
		copyErr := func() error {
			for _, role := range []string{"B.mailbox", "A.mailbox"} {
				dst, e := b.reservation.child(role)
				if e != nil {
					return e
				}
				if _, e = copyHierarchicalImportReserved(ctx, dst, mailbox, before.MailboxBytes); e != nil {
					return e
				}
			}
			return nil
		}()
		if e = errors.Join(copyErr, mailbox.Close()); e != nil {
			return e
		}
	}
	for _, image := range []*hierarchicalImportImage{p.before, p.after} {
		checkpoint, e := image.checkpoint(ctx)
		if e != nil || checkpoint != before {
			return errors.Join(ErrClipboardHierarchicalImportBundle, e)
		}
	}
	return errors.Join(b.reservation.validate(), wb.verify(ctx, w))
}

func (b *hierarchicalImportBundle) seal(ctx context.Context, w *fenceWitness, before, after wire.BackupCheckpoint, target hierarchicalImportSourceBinding) (evidence *hierarchicalImportBundleEvidence, err error) {
	if b == nil || b.reservation == nil || b.prediction == nil || b.sealed || !target.valid() {
		return nil, ErrClipboardHierarchicalImportBundle
	}
	p := b.prediction
	if target.OpID != b.reservation.operation || target.OpSeq != 1 || before != b.beforeSource || before.Digest != b.beforeWB.record.Digest || after.Digest == before.Digest || !p.after.after {
		return nil, ErrClipboardHierarchicalImportBundle
	}
	if e := inspectHierarchicalImportSource(ctx, p.after.file, target); e != nil {
		return nil, e
	}
	if e := errors.Join(b.reservation.validate(), b.beforeWB.verify(ctx, w), verifyHierarchicalImportWitnessSnapshot(ctx, b.witness, b.beforeWB)); e != nil {
		return nil, e
	}
	for side, image := range []*hierarchicalImportImage{p.before, p.after} {
		actual, e := image.checkpoint(ctx)
		expected := before
		if side == 1 {
			expected = after
		}
		if e != nil || actual != expected {
			return nil, errors.Join(ErrClipboardHierarchicalImportBundle, e)
		}
	}
	refs := make([]hierarchicalImportBundleFile, 0, len(b.reservation.files)-2)
	allocated := int64(0)
	for _, child := range b.reservation.files {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		if e := child.validate(); e != nil {
			return nil, e
		}
		backing, e := inspectHierarchicalImportBacking(child.file)
		if e != nil {
			return nil, e
		}
		if backing.Bytes > math.MaxInt64-allocated {
			return nil, ErrClipboardHierarchicalLimit
		}
		allocated += backing.Bytes
		if child == b.inventory || child == b.receipt {
			continue
		} // no self-hash/reference cycle
		info, e := child.file.Stat()
		if e != nil {
			return nil, e
		}
		sum, e := hashHierarchicalImportBundleFile(ctx, child)
		if e != nil {
			return nil, e
		}
		rel, e := filepath.Rel(p.dir.path, filepath.Join(child.need.dir.path, child.need.name))
		if e != nil || rel == "." || filepath.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return nil, errors.Join(ErrClipboardHierarchicalImportBundle, e)
		}
		refs = append(refs, hierarchicalImportBundleFile{Role: child.need.role, Path: filepath.ToSlash(rel), Bytes: info.Size(), Capacity: child.need.limit, Backing: backing, SHA256: hex.EncodeToString(sum[:])})
		if e = syncHierarchicalImportFile(child.file); e != nil {
			return nil, e
		}
	}
	imageIdentity, e := inspectHierarchicalImportBacking(b.beforeWB.image)
	if e != nil {
		return nil, e
	}
	leaseIdentity, e := inspectHierarchicalImportBacking(b.beforeWB.lease)
	if e != nil {
		return nil, e
	}
	raw, e := json.Marshal(hierarchicalImportBundleInventory{
		Format: hierarchicalImportBundleFormat, Owner: b.reservation.id, Operation: b.reservation.operation,
		SourceBinding: target, Before: before, After: after,
		OriginalWitnessPath: b.beforeWB.path, OriginalWitnessBinding: b.beforeWB.binding, OriginalWitnessRecord: b.beforeWB.record,
		OriginalWitnessImage: hierarchicalImportFileIdentity{Volume: imageIdentity.Volume, FileID: imageIdentity.FileID},
		OriginalWitnessLease: hierarchicalImportFileIdentity{Volume: leaseIdentity.Volume, FileID: leaseIdentity.FileID},
		WitnessPhysical:      hex.EncodeToString(b.beforeWB.physical[:]), WitnessSchema: hex.EncodeToString(b.beforeWB.schema[:]), WitnessRows: hex.EncodeToString(b.beforeWB.rows[:]),
		ChargedBytes: b.reservation.chargedBytes, Files: refs,
		ResultReceipt:                   hierarchicalImportBundleAuxiliary{Path: b.receipt.need.name, Capacity: b.receipt.need.limit, Backing: b.receipt.backing},
		CreditIsNotSQLiteJournalBacking: true,
	})
	if e != nil {
		return nil, e
	}
	raw = append(raw, '\n')
	if len(raw) > hierarchicalStageSealLimit {
		return nil, ErrClipboardHierarchicalLimit
	}
	wrote, e := b.inventory.file.WriteAt(raw, 0)
	if e != nil || wrote != len(raw) {
		return nil, errors.Join(io.ErrShortWrite, e)
	}
	if e = syncHierarchicalImportFile(b.inventory.file); e != nil {
		return nil, e
	}
	// Leaf-to-ancestor barriers use the actual retained directory handles.
	for _, dir := range []*archiveDirectory{p.before.dir, p.before.home, p.after.dir, p.after.home, p.dir} {
		if e = errors.Join(dir.validate(), syncHierarchicalImportDirectory(dir.lease)); e != nil {
			return nil, e
		}
	}
	if e = errors.Join(b.validateParent(), syncHierarchicalImportDirectory(b.parent)); e != nil {
		return nil, e
	}
	// On Darwin FULLFSYNC here follows the directory fsyncs. Platform/FS/power
	// qualification is still required before this can admit a live IMPORT.
	if e = errors.Join(syncHierarchicalImportFile(b.inventory.file), b.reservation.validate(), b.beforeWB.verify(ctx, w), b.validateParent()); e != nil {
		return nil, e
	}
	sum, e := hashHierarchicalImportBundleFile(ctx, b.inventory)
	if e != nil {
		return nil, e
	}
	if sum != sha256.Sum256(raw) {
		return nil, ErrClipboardHierarchicalImportBundle
	}
	allocated = 0
	for _, child := range b.reservation.files {
		current, e := inspectHierarchicalImportBacking(child.file)
		if e != nil {
			return nil, e
		}
		if current.Bytes > math.MaxInt64-allocated {
			return nil, ErrClipboardHierarchicalLimit
		}
		allocated += current.Bytes
	}
	b.sealed = true
	return &hierarchicalImportBundleEvidence{Format: hierarchicalImportBundleFormat, Owner: b.reservation.id, Operation: b.reservation.operation, ManifestSHA256: hex.EncodeToString(sum[:]), ManifestBytes: int64(len(raw)), ChargedBytes: b.reservation.chargedBytes, AllocatedBytesAtSeal: allocated, BackedFiles: len(b.reservation.files)}, nil
}

func hashHierarchicalImportBundleFile(ctx context.Context, f *hierarchicalImportReservedFile) (sum [32]byte, err error) {
	if e := f.validate(); e != nil {
		return sum, e
	}
	info, e := f.file.Stat()
	if e != nil {
		return sum, e
	}
	h := sha256.New()
	buffer := make([]byte, 64<<10)
	defer clear(buffer)
	for off := int64(0); off < info.Size(); {
		if e := ctx.Err(); e != nil {
			return sum, e
		}
		count := int64(len(buffer))
		if info.Size()-off < count {
			count = info.Size() - off
		}
		n, e := f.file.ReadAt(buffer[:count], off)
		if e != nil && !(e == io.EOF && int64(n) == count) {
			return sum, e
		}
		if int64(n) != count {
			return sum, io.ErrUnexpectedEOF
		}
		_, _ = h.Write(buffer[:n])
		off += int64(n)
	}
	var extra [1]byte
	if n, e := f.file.ReadAt(extra[:], info.Size()); n != 0 || e != io.EOF {
		return sum, ErrClipboardHierarchicalImportBundle
	}
	after, e := f.file.Stat()
	if e != nil || !sameBackupFile(info, after) {
		return sum, errors.Join(ErrClipboardHierarchicalImportBundle, e)
	}
	copy(sum[:], h.Sum(nil))
	return sum, f.validate()
}

func (b *hierarchicalImportBundle) close() error {
	if b == nil {
		return nil
	}
	e := b.reservation.close()
	if b.parent != nil && !b.parentCloseAttempted {
		b.parentCloseAttempted = true
		b.parentCloseErr = b.parent.Close()
	}
	return errors.Join(e, b.parentCloseErr)
}

func (b *hierarchicalImportBundle) validateParent() error {
	if b == nil || b.parent == nil || b.parentInfo == nil || b.prediction == nil || b.prediction.dir == nil {
		return ErrClipboardHierarchicalImportBundle
	}
	path := filepath.Dir(b.prediction.dir.path)
	named, e := os.Lstat(path)
	if e != nil {
		return e
	}
	actual, e := b.parent.Stat()
	if e != nil {
		return e
	}
	if !os.SameFile(named, b.parentInfo) || !os.SameFile(actual, b.parentInfo) {
		return ErrClipboardHierarchicalImportBundle
	}
	return b.prediction.dir.validate()
}

func (b *hierarchicalImportBundle) writeResult(ctx context.Context, raw []byte) error {
	if b == nil || !b.sealed || b.receipt == nil || int64(len(raw)) > b.receipt.need.limit || len(raw) == 0 {
		return ErrClipboardHierarchicalImportBundle
	}
	if e := errors.Join(ctx.Err(), b.reservation.validate(), b.validateParent()); e != nil {
		return e
	}
	before, e := b.receipt.file.Stat()
	if e != nil || before.Size() != 0 {
		return errors.Join(ErrClipboardHierarchicalImportBundle, e)
	}
	n, e := b.receipt.file.WriteAt(raw, 0)
	if e != nil || n != len(raw) {
		return errors.Join(io.ErrShortWrite, e)
	}
	if e = syncHierarchicalImportFile(b.receipt.file); e != nil {
		return e
	}
	if e = errors.Join(syncHierarchicalImportDirectory(b.prediction.dir.lease), syncHierarchicalImportDirectory(b.parent)); e != nil {
		return e
	}
	if e = syncHierarchicalImportFile(b.receipt.file); e != nil {
		return e
	}
	sum, e := hashHierarchicalImportBundleFile(ctx, b.receipt)
	if e != nil || sum != sha256.Sum256(raw) {
		return errors.Join(ErrClipboardHierarchicalImportBundle, e)
	}
	return errors.Join(b.reservation.validate(), b.validateParent(), ctx.Err())
}
