//go:build windows

package remotefs

import (
	"context"
	"errors"
	"os"
	"unsafe"

	"github.com/madou1217/ai_home/internal/adapters/remotefs/journal"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
	"golang.org/x/sys/windows"
)

// Only simple regular file attributes are accepted for modification. Never
// clear compression, encryption, sparse, reparse or other special flags.
func readonlyAttributes(current uint32, readonly bool) (uint32, error) {
	const allowed = windows.FILE_ATTRIBUTE_READONLY | windows.FILE_ATTRIBUTE_HIDDEN | windows.FILE_ATTRIBUTE_SYSTEM | windows.FILE_ATTRIBUTE_ARCHIVE | windows.FILE_ATTRIBUTE_NORMAL | windows.FILE_ATTRIBUTE_NOT_CONTENT_INDEXED
	if current == 0 || current&^uint32(allowed) != 0 {
		return 0, p.NewProtocolError(p.CodeUnsupportedOperation, "special NTFS attributes cannot be changed by the readonly projection")
	}
	next := current &^ uint32(windows.FILE_ATTRIBUTE_READONLY|windows.FILE_ATTRIBUTE_NORMAL)
	if readonly {
		next |= windows.FILE_ATTRIBUTE_READONLY
	}
	if next == 0 {
		next = windows.FILE_ATTRIBUTE_NORMAL
	}
	return next, nil
}

func winBasicInfo(f *os.File) (winBasic, error) {
	var b winBasic
	err := windows.GetFileInformationByHandleEx(windows.Handle(f.Fd()), windows.FileBasicInfo, (*byte)(unsafe.Pointer(&b)), uint32(unsafe.Sizeof(b)))
	return b, err
}

func sameReadonlyContent(after, before p.MountMetadata, mode uint32) bool {
	return winSameACL(after, before) && after.Identity == before.Identity && after.Kind == "file" && before.Kind == "file" && after.Size == before.Size && after.ModifiedNS == before.ModifiedNS && after.Mode == mode
}

// changeReadonlyAttribute does not claim durability. The caller must flush
// the actual file and verify again before committing the mutation receipt.
func changeReadonlyAttribute(f *os.File, mode uint32, before p.MountMetadata) (p.MountMetadata, bool, error) {
	var empty p.MountMetadata
	if !p.NativeReadonlyMode(mode) || before.Kind != "file" || before.Mode&^uint32(0222) != mode&^uint32(0222) {
		return empty, false, p.NewProtocolError(p.CodeUnsupportedOperation, "only readonly toggles preserving the regular-file ACL projection are supported")
	}
	current, links, err := winMeta(f)
	if err != nil {
		return empty, false, err
	}
	if links != 1 || current != before.Version() {
		return empty, false, stale()
	}
	if current.Mode == mode {
		attr, err := winMountAttributes(f, current)
		return attr, false, err
	}
	previous, err := winBasicInfo(f)
	if err != nil {
		return empty, false, err
	}
	next, err := readonlyAttributes(previous.Attributes, mode&0222 == 0)
	if err != nil {
		return empty, false, err
	}
	// Zero times preserve timestamps; no ACL/DACL is edited.
	update := winBasic{Attributes: next}
	if err = windows.SetFileInformationByHandle(windows.Handle(f.Fd()), windows.FileBasicInfo, (*byte)(unsafe.Pointer(&update)), uint32(unsafe.Sizeof(update))); err != nil {
		return empty, true, err
	}
	actual, links, err := winMeta(f)
	if err != nil || links != 1 || !sameReadonlyContent(actual, before, mode) {
		return empty, true, errReadonlyVerification
	}
	b, err := winBasicInfo(f)
	if err != nil || b.Attributes != next || b.Creation != previous.Creation {
		return empty, true, errReadonlyVerification
	}
	attr, err := winMountAttributes(f, actual)
	return attr, true, err
}

var errReadonlyVerification = errors.New("NTFS readonly attribute verification failed")

// An already-open writer has the access needed for FlushFileBuffers both
// before and after toggling READONLY. Never commit a metadata-only syscall.
func setWinReadonly(f *os.File, mode uint32, before p.MountMetadata) (p.MountMetadata, bool, error) {
	if !p.NativeReadonlyMode(mode) || before.Kind != "file" || before.Mode&^uint32(0222) != mode&^uint32(0222) {
		return p.MountMetadata{}, false, p.NewProtocolError(p.CodeUnsupportedOperation, "unsupported NTFS mode")
	}
	if err := f.Sync(); err != nil {
		return p.MountMetadata{}, false, err
	}
	original, err := winBasicInfo(f)
	if err != nil {
		return p.MountMetadata{}, false, err
	}
	md, attempted, err := changeReadonlyAttribute(f, mode, before)
	if err != nil || !attempted {
		return md, attempted, err
	}
	if err = f.Sync(); err != nil {
		return p.MountMetadata{}, true, err
	}
	current, links, err := winMeta(f)
	if err != nil || links != 1 || !sameReadonlyContent(current, before, mode) {
		return p.MountMetadata{}, true, errReadonlyVerification
	}
	finalBasic, basicErr := winBasicInfo(f)
	desired, desiredErr := readonlyAttributes(original.Attributes, mode&0222 == 0)
	if basicErr != nil || desiredErr != nil || finalBasic.Attributes != desired || finalBasic.Creation != original.Creation {
		return p.MountMetadata{}, true, errReadonlyVerification
	}
	current, err = winMountAttributes(f, current)
	return current, true, err
}

func (m *Mutator) changeWinReadonly(ctx context.Context, r p.MutationRequest, parent *winParents, name string) p.MutationResult {
	reject := func(code string) p.MutationResult { return result(r, journal.Rejected, code) }
	unknown := func() p.MutationResult { return result(r, journal.Ambiguous, p.CodeMutationUnresolved) }
	if r.Expected == nil || r.Expected.Kind != "file" || !p.NativeReadonlyMode(r.Mode) || r.Expected.Mode&^uint32(0222) != r.Mode&^uint32(0222) {
		return reject(p.CodeUnsupportedOperation)
	}
	// The setting is not a directory permission, and the operation never
	// alters a DACL. A no-op requires only a verified attribute read.
	if r.Expected.Mode == r.Mode {
		f, err := winOpenAt(parent.parent, name, winAttrAccess, winShareAll, windows.FILE_OPEN, windows.FILE_NON_DIRECTORY_FILE)
		if err != nil {
			return reject(rejectionCode(err))
		}
		md, links, err := winMeta(f)
		if err == nil {
			md, err = winMountAttributes(f, md)
		}
		closeErr := f.Close()
		if err != nil || links != 1 || md.Version() != *r.Expected || closeErr != nil || !m.rootValid() {
			return reject(p.CodeVersionConflict)
		}
		out := result(r, journal.Committed, "")
		out.Metadata = &md
		return out
	}
	if ctx.Err() != nil {
		return reject(p.CodeRequestTimeout)
	}
	if !m.rootValid() {
		return reject(p.CodeStaleHandle)
	}
	if err := flushWinDir(parent.parent); err != nil {
		return reject(p.CodePermissionDenied)
	}
	options := uint32(windows.FILE_NON_DIRECTORY_FILE | windows.FILE_WRITE_THROUGH)
	access := uint32(windows.FILE_GENERIC_READ | windows.FILE_GENERIC_WRITE)
	// A readonly file may refuse a data-write handle. Use only native
	// attribute rights for the clear operation, then obtain a fresh
	// exclusive writable handle and flush the same verified file.
	clearing := r.Expected.Mode&0222 == 0 && r.Mode&0222 != 0
	if clearing {
		access = winAttrAccess | windows.FILE_WRITE_ATTRIBUTES
	}
	f, err := winOpenAt(parent.parent, name, access, windows.FILE_SHARE_READ, windows.FILE_OPEN, options)
	if err != nil {
		return reject(rejectionCode(err))
	}
	defer f.Close()
	original, err := winBasicInfo(f)
	if err != nil {
		return reject(rejectionCode(err))
	}
	desired, err := readonlyAttributes(original.Attributes, r.Mode&0222 == 0)
	if err != nil {
		return reject(rejectionCode(err))
	}
	if ctx.Err() != nil {
		return reject(p.CodeRequestTimeout)
	}
	if !m.rootValid() {
		return reject(p.CodeStaleHandle)
	}
	var md p.MountMetadata
	var attempted bool
	if clearing {
		md, attempted, err = changeReadonlyAttribute(f, r.Mode, *r.Expected)
	} else {
		md, attempted, err = setWinReadonly(f, r.Mode, *r.Expected)
	}
	if err != nil {
		if attempted {
			return unknown()
		}
		return reject(rejectionCode(err))
	}
	if err = f.Close(); err != nil {
		return unknown()
	}
	if clearing && attempted {
		check, err := winOpenAt(parent.parent, name, windows.FILE_GENERIC_READ|windows.FILE_GENERIC_WRITE, windows.FILE_SHARE_READ, windows.FILE_OPEN, options)
		if err != nil {
			return unknown()
		}
		current, links, metaErr := winMeta(check)
		if metaErr != nil || links != 1 || !sameReadonlyContent(current, *r.Expected, r.Mode) || current != md.Version() {
			_ = check.Close()
			return unknown()
		}
		if err = errors.Join(check.Sync(), check.Close()); err != nil {
			return unknown()
		}
	}
	if err = flushWinDir(parent.parent); err != nil {
		return unknown()
	}
	// Reopen the exact final name and verify every observed attribute,
	// file identity and link count, not just the synthetic write bit.
	final, err := winOpenAt(parent.parent, name, winAttrAccess, winShareAll, windows.FILE_OPEN, windows.FILE_NON_DIRECTORY_FILE)
	if err != nil {
		return unknown()
	}
	fresh, links, err := winMeta(final)
	basic, basicErr := winBasicInfo(final)
	if err == nil {
		fresh, err = winMountAttributes(final, fresh)
	}
	closeErr := final.Close()
	if err != nil || basicErr != nil || closeErr != nil || links != 1 || basic.Attributes != desired || basic.Creation != original.Creation || !sameReadonlyContent(fresh, *r.Expected, r.Mode) || !m.rootValid() {
		return unknown()
	}
	out := result(r, journal.Committed, "")
	out.Metadata = &fresh
	return out
}
