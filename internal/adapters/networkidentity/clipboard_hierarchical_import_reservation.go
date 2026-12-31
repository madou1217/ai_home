package networkidentity

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
)

var ErrClipboardHierarchicalImportReservation = errors.New("clipboard_hierarchical_import_reservation_refused: retain owned material and uncertain resources")
var ErrClipboardHierarchicalImportReservationProfile = errors.New("clipboard_hierarchical_import_reservation_profile_unsupported")

// This is an operation-local owner, not a process-wide Q4 admission grant.
// All children are charged together BEFORE any backing or copying. Actual
// files back the grant; no credit is released or borrowed on cancellation.
// In particular a credit file is NOT backing for SQLite's separate journal.
// The future live IMPORT must supply its VFS/volume/coordinator contract too.
const hierarchicalImportAllocationUnit int64 = 64 << 10

type hierarchicalImportBacking struct {
	Volume  uint64 `json:"volume,string"`
	FileID  uint64 `json:"fileID,string"`
	Bytes   int64  `json:"bytes,string"`
	Profile string `json:"profile"`
}

type hierarchicalImportFileNeed struct {
	role, name string
	dir        *archiveDirectory // borrowed; original owner outlives this reservation
	limit      int64
}

type hierarchicalImportReservedFile struct {
	need    hierarchicalImportFileNeed
	owner   *hierarchicalImportReservation
	file    *os.File
	backing hierarchicalImportBacking
	// OPEN -> CLOSING -> CLOSED or CLOSE_UNCERTAIN, exactly one actual Close.
	state             string
	closeErr          error
	allocationCeiling int64
}

type hierarchicalImportReservation struct {
	id, operation  string
	files          []*hierarchicalImportReservedFile // fixed, at most eight children
	chargedBytes   int64
	allocatedBytes int64
	volume         uint64
	state          string
	closeErr       error
	closeAttempted bool
	uncertain      bool
}

func hierarchicalImportRounded(n int64) (int64, error) {
	if n <= 0 || n > math.MaxInt64-2*hierarchicalImportAllocationUnit {
		return 0, ErrClipboardHierarchicalImportReservation
	}
	return (n + hierarchicalImportAllocationUnit - 1) / hierarchicalImportAllocationUnit * hierarchicalImportAllocationUnit, nil
}

func newHierarchicalImportReservation(op string, needs []hierarchicalImportFileNeed, capBytes int64) (*hierarchicalImportReservation, error) {
	if !hierarchicalStageUUID(op) || len(needs) < 6 || len(needs) > 8 || capBytes <= 0 {
		return nil, ErrClipboardHierarchicalImportReservation
	}
	r := &hierarchicalImportReservation{operation: op, state: "RESERVED"}
	var nonce [16]byte
	if _, e := rand.Read(nonce[:]); e != nil {
		return nil, e
	}
	r.id = hex.EncodeToString(nonce[:])
	for _, need := range needs {
		if need.dir == nil || !hierarchicalImportReservationComponent(need.name) || need.role == "" {
			return nil, ErrClipboardHierarchicalImportReservation
		}
		for _, old := range r.files {
			if old.need.role == need.role || old.need.dir == need.dir && old.need.name == need.name {
				return nil, ErrClipboardHierarchicalImportReservation
			}
		}
		rounded, e := hierarchicalImportRounded(need.limit)
		if e != nil || rounded > capBytes-r.chargedBytes-hierarchicalImportAllocationUnit {
			return nil, ErrClipboardHierarchicalImportReservation
		}
		// One allocation-unit slop per file is charged in advance, not guessed
		// after an oversize allocation. An unsupported allocator fails closed.
		ceiling := rounded + hierarchicalImportAllocationUnit
		r.chargedBytes += ceiling
		r.files = append(r.files, &hierarchicalImportReservedFile{need: need, owner: r, state: "RESERVED", allocationCeiling: ceiling})
	}
	return r, nil
}

func (r *hierarchicalImportReservation) acquire(ctx context.Context) error {
	if r == nil || r.state != "RESERVED" {
		return ErrClipboardHierarchicalImportReservation
	}
	r.state = "ACQUIRING"
	for index, child := range r.files {
		if e := ctx.Err(); e != nil {
			r.state = "RETAINED_UNKNOWN"
			r.uncertain = true
			return e
		}
		if e := child.need.dir.validate(); e != nil {
			r.state = "RETAINED_UNKNOWN"
			r.uncertain = true
			return e
		}
		// Record the attempt before the syscall. A failed/unknown create is never
		// used as proof that no name or physical obligation exists.
		child.state = "CREATING"
		f, e := openHierarchicalImportReservationFile(child.need.dir.lease, child.need.name)
		child.file = f
		if e != nil {
			child.state = "CREATE_UNCERTAIN"
			r.state = "RETAINED_UNKNOWN"
			r.uncertain = true
			return e
		}
		child.state = "OPEN"
		rounded, _ := hierarchicalImportRounded(child.need.limit)
		backing, allocationErr := allocateHierarchicalImportFile(f, rounded)
		observed, inspectErr := inspectHierarchicalImportBacking(f)
		if inspectErr == nil {
			backing = observed
		}
		e = errors.Join(allocationErr, inspectErr)
		child.backing = backing
		if backing.Bytes > 0 {
			if backing.Bytes > math.MaxInt64-r.allocatedBytes {
				r.state = "RETAINED_UNKNOWN"
				r.uncertain = true
				return ErrClipboardHierarchicalImportReservation
			}
			r.allocatedBytes += backing.Bytes
		}
		if e != nil || backing.Bytes < rounded || backing.Bytes > child.allocationCeiling || backing.Profile == "" {
			r.state = "RETAINED_UNKNOWN"
			r.uncertain = true
			return errors.Join(ErrClipboardHierarchicalImportReservation, e)
		}
		if index == 0 {
			r.volume = backing.Volume
		}
		if backing.Volume != r.volume {
			r.state = "RETAINED_UNKNOWN"
			r.uncertain = true
			return ErrClipboardHierarchicalImportReservation
		}
	}
	// No copying/SQL may begin before every child is actually backed.
	r.state = "ACTIVE"
	return r.validate()
}

func (r *hierarchicalImportReservation) child(role string) (*hierarchicalImportReservedFile, error) {
	if r == nil || r.state != "ACTIVE" {
		return nil, ErrClipboardHierarchicalImportReservation
	}
	for _, f := range r.files {
		if f.need.role == role {
			return f, nil
		}
	}
	return nil, ErrClipboardHierarchicalImportReservation
}

func (f *hierarchicalImportReservedFile) validate() error {
	if f == nil || f.owner == nil || f.file == nil || f.state != "OPEN" {
		return ErrClipboardHierarchicalImportReservation
	}
	if e := errors.Join(f.need.dir.validate(), validateHierarchicalImportFile(filepath.Join(f.need.dir.path, f.need.name), f.file)); e != nil {
		return e
	}
	actual, e := inspectHierarchicalImportBacking(f.file)
	if e != nil {
		return e
	}
	// Never turn a reflink/sparse/logical length into an allocation assertion.
	rounded, _ := hierarchicalImportRounded(f.need.limit)
	if actual.Volume != f.backing.Volume || actual.FileID != f.backing.FileID || actual.Profile != f.backing.Profile || actual.Bytes < rounded || actual.Bytes > f.allocationCeiling {
		return ErrClipboardHierarchicalImportReservation
	}
	info, e := f.file.Stat()
	if e != nil || info.Size() < 0 || info.Size() > f.need.limit {
		return errors.Join(ErrClipboardHierarchicalImportReservation, e)
	}
	return nil
}

func (r *hierarchicalImportReservation) validate() error {
	if r == nil || r.state != "ACTIVE" {
		return ErrClipboardHierarchicalImportReservation
	}
	for _, f := range r.files {
		if e := f.validate(); e != nil {
			return e
		}
	}
	return nil
}

func (f *hierarchicalImportReservedFile) close() error {
	if f == nil {
		return nil
	}
	if f.state == "CLOSED" || f.state == "CLOSE_UNCERTAIN" {
		return f.closeErr
	}
	if f.file == nil {
		return f.closeErr
	} // no FD number is fabricated/reused
	f.state = "CLOSING"
	f.closeErr = f.file.Close()
	if f.closeErr != nil {
		f.state = "CLOSE_UNCERTAIN"
	} else {
		f.state = "CLOSED"
	}
	return f.closeErr
}

func (r *hierarchicalImportReservation) close() error {
	if r == nil {
		return nil
	}
	if r.closeAttempted {
		return r.closeErr
	}
	r.closeAttempted = true
	// Disk obligation remains charged: Close never means extent release/delete.
	// Every remaining child is visited even when an earlier close failed.
	var e error
	for i := len(r.files) - 1; i >= 0; i-- {
		e = errors.Join(e, r.files[i].close())
	}
	r.closeErr = e
	if e != nil || r.uncertain {
		r.state = "RETAINED_UNKNOWN"
		r.uncertain = true
	} else {
		r.state = "RETAINED_CLOSED"
	}
	return e
}

func copyHierarchicalImportReserved(ctx context.Context, dst *hierarchicalImportReservedFile, src *os.File, size int64) (sum [32]byte, err error) {
	if dst == nil || src == nil || size < 0 || size > dst.need.limit {
		return sum, ErrClipboardHierarchicalImportReservation
	}
	if e := dst.validate(); e != nil {
		return sum, e
	}
	stat, e := dst.file.Stat()
	if e != nil || stat.Size() != 0 {
		return sum, errors.Join(ErrClipboardHierarchicalImportReservation, e)
	}
	source, e := src.Stat()
	if e != nil || source.Size() != size {
		return sum, errors.Join(ErrClipboardHierarchicalImportReservation, e)
	}
	h := sha256.New()
	buf := make([]byte, 64<<10)
	defer clear(buf)
	for off := int64(0); off < size; {
		if e := ctx.Err(); e != nil {
			return sum, e
		}
		n := int64(len(buf))
		if size-off < n {
			n = size - off
		}
		read, e := src.ReadAt(buf[:n], off)
		if e != nil && !(e == io.EOF && int64(read) == n) {
			return sum, e
		}
		if int64(read) != n {
			return sum, io.ErrUnexpectedEOF
		}
		wrote, e := dst.file.WriteAt(buf[:read], off)
		if e != nil || wrote != read {
			return sum, errors.Join(io.ErrShortWrite, e)
		}
		_, _ = h.Write(buf[:read])
		off += int64(read)
	}
	copy(sum[:], h.Sum(nil))
	if e := errors.Join(syncHierarchicalImportFile(dst.file), syncHierarchicalImportDirectory(dst.need.dir.lease)); e != nil {
		return sum, e
	}
	return sum, dst.validate()
}

func hierarchicalImportReservationComponent(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, "/\\\x00\r\n")
}
