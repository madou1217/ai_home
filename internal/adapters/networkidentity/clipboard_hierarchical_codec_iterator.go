package networkidentity

import (
	"context"
	"errors"
	"io"
	"strconv"
)

// ClipboardHierarchicalOpen supplies bytes for one exact reference. The caller
// must honor ctx, enforce filesystem identity/stability and, for admitted
// reads, Q3's independent-copy contract. No paths or on-disk format selection
// are accepted by this codec. Each returned handle is closed before a page is
// used, including all failure paths; a close failure is not a successful read.
type ClipboardHierarchicalOpen func(context.Context, ClipboardHierarchicalRef) (io.ReadCloser, error)

// ClipboardHierarchicalBudget is explicit per-iteration work, not a default
// resource profile. All fields must be positive. Bytes count all attempted
// directory loads cumulatively; the DFS retains at most eight decoded pages,
// each at most 128 entries, and reads one <=64KiB object at a time. Typed JSON
// allocations/Go runtime RSS and leaf payload budgets are not a Q4 proof.
type ClipboardHierarchicalBudget struct {
	MaxPages  int64
	MaxBytes  int64
	MaxLeaves int64
}

type ClipboardHierarchicalStats struct {
	Pages    int64
	Bytes    int64
	Leaves   int64
	Complete bool
}

// ClipboardHierarchicalLeaf is a structural directory result only. For point
// trees Key is set. For an index tree Key is empty and Lower/Upper describe
// the referenced shard's exact expected interval; the shard MUST subsequently
// be read and its binding/lane/range/records checked. No result here proves a
// business HIT/MISS, legacy row validity, totals or the F0-F5 bijection.
type ClipboardHierarchicalLeaf struct {
	Key       string
	Lower     *string
	Upper     *string
	Reference ClipboardHierarchicalRef
}

type clipboardHierarchicalFrame struct {
	page ClipboardHierarchicalPage
	next int
}

// ClipboardHierarchicalIterator is a single-operation, non-concurrent DFS.
// Partial leaves are not a complete traversal certificate. Only EOF with
// Stats().Complete true denotes structural completion; errors are sticky.
// It never opens leaf payloads or keeps an FD between calls to Next.
type ClipboardHierarchicalIterator struct {
	ctx     context.Context
	open    ClipboardHierarchicalOpen
	budget  ClipboardHierarchicalBudget
	stats   ClipboardHierarchicalStats
	stack   []clipboardHierarchicalFrame
	lastKey string
	lastSeq uint64
	closed  bool
	err     error
}

// NewClipboardHierarchicalIterator requires an independently selected root
// reference and expected binding/namespace. It checks the root's full range,
// not a self-described narrow subtree. There are no implicit budget defaults.
func NewClipboardHierarchicalIterator(ctx context.Context, open ClipboardHierarchicalOpen, root ClipboardHierarchicalRef, binding, namespace string, budget ClipboardHierarchicalBudget) (*ClipboardHierarchicalIterator, error) {
	if ctx == nil || open == nil || !clipboardHierarchicalHex(binding, 64, true) ||
		budget.MaxPages <= 0 || budget.MaxBytes <= 0 || budget.MaxLeaves <= 0 {
		return nil, ErrClipboardHierarchicalLimit
	}
	it := &ClipboardHierarchicalIterator{ctx: ctx, open: open, budget: budget}
	page, err := it.readPage(root)
	if err != nil {
		return nil, err
	}
	if page.Binding != binding || page.Lower != nil || page.Upper != nil ||
		(page.Tree != namespace && page.Lane != namespace) || namespace == "" {
		return nil, ErrClipboardHierarchicalFormat
	}
	it.stack = make([]clipboardHierarchicalFrame, 1, clipboardHierarchicalLevels)
	it.stack[0].page = page
	return it, nil
}

// clipboardHierarchicalReadFull also rejects a broken Reader that repeatedly
// returns (0,nil). A blocking Read must honor ctx in the supplied opener; this
// helper cannot invent cancellation for an arbitrary third-party Reader.
func clipboardHierarchicalReadFull(ctx context.Context, r io.Reader, raw []byte) error {
	stalls := 0
	for len(raw) != 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, err := r.Read(raw)
		if n < 0 || n > len(raw) {
			return ErrClipboardHierarchicalIntegrity
		}
		raw = raw[n:]
		if err != nil {
			if len(raw) == 0 && err == io.EOF {
				return nil
			}
			return err
		}
		if n == 0 {
			stalls++
			if stalls == 100 {
				return io.ErrNoProgress
			}
		} else {
			stalls = 0
		}
	}
	return nil
}

func (it *ClipboardHierarchicalIterator) readPage(ref ClipboardHierarchicalRef) (page ClipboardHierarchicalPage, err error) {
	defer func() {
		// EOF from an opener, truncated body or Close is a failed load,
		// NEVER the iterator's successful end-of-directory sentinel.
		if errors.Is(err, io.EOF) {
			err = errors.Join(ErrClipboardHierarchicalIntegrity, io.ErrUnexpectedEOF)
		}
		if err != nil {
			page = ClipboardHierarchicalPage{}
		}
	}()
	if (ref.Kind != "page" && ref.Kind != "index-page") || !clipboardHierarchicalValidRef(ref, ref.Kind) {
		return page, ErrClipboardHierarchicalFormat
	}
	if err := it.ctx.Err(); err != nil {
		return page, err
	}
	// Subtraction-first checks avoid overflow and reserve before open/allocation.
	if it.stats.Pages >= it.budget.MaxPages || ref.ByteLength > it.budget.MaxBytes-it.stats.Bytes {
		return page, ErrClipboardHierarchicalLimit
	}
	it.stats.Pages++
	it.stats.Bytes += ref.ByteLength
	r, err := it.open(it.ctx, ref)
	if err != nil {
		if r != nil {
			err = errors.Join(err, r.Close())
		}
		return page, err
	}
	if r == nil {
		return page, ErrClipboardHierarchicalIntegrity
	}
	defer func() { err = errors.Join(err, r.Close()) }()
	raw := make([]byte, int(ref.ByteLength))
	if err = clipboardHierarchicalReadFull(it.ctx, r, raw); err != nil {
		return page, err
	}
	// Probe for actual EOF, not just LimitReader's synthetic end. No second
	// open/path lookup and no partial page may escape before this and Close.
	var extra [1]byte
	err = clipboardHierarchicalReadFull(it.ctx, r, extra[:])
	if err != io.EOF {
		return page, errors.Join(ErrClipboardHierarchicalIntegrity, err)
	}
	page, err = DecodeClipboardHierarchicalPage(raw, ref)
	if err == nil {
		err = it.ctx.Err()
	}
	return page, err
}

func clipboardHierarchicalBoundCopy(bound *string) *string {
	if bound == nil {
		return nil
	}
	copy := *bound
	return &copy
}

func (it *ClipboardHierarchicalIterator) fail(err error) (ClipboardHierarchicalLeaf, error) {
	it.err = err
	it.stack = nil
	return ClipboardHierarchicalLeaf{}, err
}

func (it *ClipboardHierarchicalIterator) emit(leaf ClipboardHierarchicalLeaf) (ClipboardHierarchicalLeaf, error) {
	if it.stats.Leaves >= it.budget.MaxLeaves {
		return it.fail(ErrClipboardHierarchicalLimit)
	}
	if leaf.Key != "" {
		if it.lastKey != "" && leaf.Key <= it.lastKey {
			return it.fail(ErrClipboardHierarchicalFormat)
		}
		if it.stack[0].page.Tree != "provenance" {
			n, err := strconv.ParseUint(leaf.Key, 16, 63)
			if err != nil || n != it.lastSeq+1 {
				return it.fail(ErrClipboardHierarchicalFormat)
			}
			it.lastSeq = n
		}
		it.lastKey = leaf.Key
	}
	it.stats.Leaves++
	return leaf, nil
}

func (it *ClipboardHierarchicalIterator) Next() (ClipboardHierarchicalLeaf, error) {
	if it.err != nil {
		return ClipboardHierarchicalLeaf{}, it.err
	}
	if it.closed {
		return ClipboardHierarchicalLeaf{}, ErrClipboardHierarchicalClosed
	}
	if it.stats.Complete {
		return ClipboardHierarchicalLeaf{}, io.EOF
	}
	for len(it.stack) != 0 {
		if err := it.ctx.Err(); err != nil {
			return it.fail(err)
		}
		frame := &it.stack[len(it.stack)-1]
		page := &frame.page
		if page.Points != nil {
			if frame.next < len(page.Points) {
				point := page.Points[frame.next]
				frame.next++
				return it.emit(ClipboardHierarchicalLeaf{Key: point.Key, Reference: point.Value})
			}
		} else if frame.next < len(page.Branches) {
			branch := page.Branches[frame.next]
			lower := page.Lower
			if frame.next != 0 {
				lower = page.Branches[frame.next-1].Upper
			}
			frame.next++
			if page.Level == 0 {
				return it.emit(ClipboardHierarchicalLeaf{Lower: clipboardHierarchicalBoundCopy(lower), Upper: clipboardHierarchicalBoundCopy(branch.Upper), Reference: branch.Child})
			}
			child, err := it.readPage(branch.Child)
			if err != nil {
				return it.fail(err)
			}
			if child.Binding != page.Binding || child.Tree != page.Tree || child.Lane != page.Lane || child.Level != page.Level-1 ||
				!clipboardHierarchicalSameBound(child.Lower, lower) || !clipboardHierarchicalSameBound(child.Upper, branch.Upper) ||
				child.Points != nil && len(child.Points) == 0 || len(it.stack) >= clipboardHierarchicalLevels {
				return it.fail(ErrClipboardHierarchicalFormat)
			}
			it.stack = append(it.stack, clipboardHierarchicalFrame{page: child})
			continue
		}
		// Clear the backing-array slot too; reslicing alone retains decoded pages.
		it.stack[len(it.stack)-1] = clipboardHierarchicalFrame{}
		it.stack = it.stack[:len(it.stack)-1]
	}
	if err := it.ctx.Err(); err != nil {
		return it.fail(err)
	}
	it.stack = nil
	it.stats.Complete = true
	return ClipboardHierarchicalLeaf{}, io.EOF
}

func (it *ClipboardHierarchicalIterator) Stats() ClipboardHierarchicalStats {
	return it.stats
}

// Close releases decoded pages, not an authority/lease. Early Close does not
// imply Complete, and it cannot convert a prior read/close/format error to EOF.
func (it *ClipboardHierarchicalIterator) Close() error {
	it.stack = nil
	it.closed = true
	return it.err
}
