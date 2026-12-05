package networkidentity

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
)

// Index preflight runs BEFORE the first witness admission. Both leases
// remain held from the exact read-only snapshot through ordinary startup.
// Only the verified immutable map escapes; no lookup from an untrusted
// file on the request path.
func beginReceiptIndexedOpen(ctx context.Context, root string, info os.FileInfo, lease *os.File, required string, cfg ReceiptIndexConfig) (result *witnessOwner, index *receiptIndex, err error) {
	if !cfg.Valid() || !filepath.IsAbs(required) {
		return nil, nil, ErrReceiptIndex
	}
	path, e := readWitnessPolicy(root)
	if e != nil {
		return nil, nil, e
	}
	_, canonical, e := witnessLocations(root, required)
	if e != nil || path == "" || path != canonical || required != canonical {
		return nil, nil, wire.ErrBackupWitness
	}
	w, e := openFenceWitness(ctx, root, path)
	if e != nil {
		return nil, nil, e
	}
	defer func() {
		if result == nil {
			err = errors.Join(err, w.close())
			index = nil
		}
	}()
	source, e := openFenceImage(root)
	if e != nil {
		return nil, nil, e
	}
	defer func() {
		if source != nil {
			err = errors.Join(err, source.Close())
		}
	}()
	before, e := checkpointWithImages(ctx, root, info, lease, source, nil)
	if e != nil || before.Digest != w.record.Digest {
		return nil, nil, wire.ErrBackupMismatch
	}
	binding, e := bindingFromImage(ctx, source)
	if e != nil {
		return nil, nil, e
	}
	if e = checkReceiptPublicationPolicy(ctx, w.witnessOwner, binding); e != nil {
		return nil, nil, e
	}
	var idx *receiptIndex
	defer func() {
		if result == nil && idx != nil {
			err = errors.Join(err, idx.closeRuntimeDisk())
		}
	}()
	if binding != nil && binding.SegmentedHistory {
		idx, e = loadSegmentAuthorityRuntime(ctx, root, w.witnessOwner, *binding, cfg)
	} else {
		idx, e = loadReceiptIndex(ctx, root, w.witnessOwner, cfg)
	}
	if e != nil {
		return nil, nil, errors.Join(ErrReceiptIndex, e)
	}
	if e = idx.reconcile(ctx, source); e != nil {
		return nil, nil, errors.Join(ErrReceiptIndex, e)
	}
	if e = verifyReceiptBindingConfig(ctx, source, cfg, idx); e != nil {
		return nil, nil, e
	}
	if binding != nil && binding.SegmentedHistory {
		if e = idx.spillRuntime(ctx, root); e != nil {
			return nil, nil, e
		}
	}
	checked, e := checkpointWithImages(ctx, root, info, lease, source, nil)
	if e != nil || checked != before {
		return nil, nil, ErrReceiptIndex
	}
	pages, e := fencePageBudget(ctx, w.db, schemaFenceWitnessLimit, 512<<10)
	if e != nil {
		return nil, nil, e
	}
	if e = w.validatePolicy(root); e != nil {
		return nil, nil, e
	}
	// Reject known write-access problems before witness admission,
	// without opening a writable SQLite source or mutating either DB.
	si, e := source.Stat()
	if e != nil {
		return nil, nil, e
	}
	writable, e := openFenceWritable(filepath.Join(root, "identity.db"), si)
	if e != nil {
		return nil, nil, e
	}
	if e = writable.Close(); e != nil {
		return nil, nil, e
	}
	if e = checkFenceDirectoryWritable(root); e != nil {
		return nil, nil, e
	}
	if e = checkFenceDirectoryWritable(w.path); e != nil {
		return nil, nil, e
	}
	if e = w.promote(ctx, pages); e != nil {
		return nil, nil, e
	}
	checked, e = checkpointWithImages(ctx, root, info, lease, source, nil)
	if e != nil || checked != before {
		return nil, nil, ErrReceiptIndex
	}
	if e = source.Close(); e != nil {
		source = nil
		return nil, nil, e
	}
	source = nil
	if e = w.validatePolicy(root); e != nil {
		return nil, nil, e
	}
	if e = ctx.Err(); e != nil {
		return nil, nil, e
	}
	// Preserve synchronous ownership across short admission transactions.
	if e = w.transition(context.WithoutCancel(ctx), "running", before.Digest, false); e != nil {
		return nil, nil, e
	}
	if e = syncWitnessDirectory(w.path); e != nil {
		return nil, nil, e
	}
	if e = w.consumeAdmission(context.WithoutCancel(ctx)); e != nil {
		return nil, nil, e
	}
	if e = syncWitnessDirectory(w.path); e != nil {
		return nil, nil, e
	}
	w.rootInfo = info
	// Transfer the same live SQL owner and pinned descriptor; close after
	// all witness SQL and before releasing its independent lease.
	w.witnessOwner.pinnedImage = w.image
	w.image = nil
	return w.witnessOwner, idx, nil
}
