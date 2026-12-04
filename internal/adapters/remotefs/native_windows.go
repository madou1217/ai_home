//go:build windows

package remotefs

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unsafe"

	p "github.com/madou1217/ai_home/internal/remoteconnector"
	"golang.org/x/sys/windows"
)

// Windows authority is implemented using native handles, not reflection into
// os.FileInfo's private file ID fields. Legacy stat/read still uses os.Root.
func MountSupported() bool            { return true }
func fileIdentity(os.FileInfo) string { return "" }

func platformPathValid(name string) bool {
	if name == "." {
		return true
	}
	if !filepath.IsLocal(name) {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if part == "" || strings.TrimRight(part, " .") != part || strings.ContainsAny(part, "<>:\"\\|?*") {
			return false
		}
		for _, r := range part {
			if r < 32 {
				return false
			}
		}
		base := strings.ToUpper(strings.SplitN(part, ".", 2)[0])
		switch base {
		case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
			return false
		}
		if len(base) > 3 && (strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT")) && strings.Contains(" 1 2 3 4 5 6 7 8 9 ¹ ² ³ ", " "+base[3:]+" ") {
			return false
		}
	}
	return true
}

const winShareAll = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE
const winSharePinned = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE
const winAttrAccess = windows.FILE_READ_ATTRIBUTES | windows.READ_CONTROL | windows.SYNCHRONIZE
const winDirAccess = windows.FILE_GENERIC_READ | windows.FILE_TRAVERSE
const winDirMutationAccess = windows.FILE_GENERIC_READ | windows.FILE_GENERIC_WRITE | windows.FILE_TRAVERSE

type winFileID struct {
	Volume uint64
	ID     [16]byte
}
type winBasic struct {
	Creation, Access, Write, Change int64
	Attributes                      uint32
	_                               uint32
}

func winTime(v int64) (int64, bool) {
	const epoch int64 = 116444736000000000
	if v <= 0 {
		return 0, false
	}
	delta := v - epoch
	if delta < -92233720368547758 || delta > 92233720368547758 {
		return 0, false
	}
	return delta * 100, true
}
func winMeta(f *os.File) (p.MountMetadata, uint32, error) {
	var out p.MountMetadata
	h := windows.Handle(f.Fd())
	typ, err := windows.GetFileType(h)
	if err != nil || typ != windows.FILE_TYPE_DISK {
		return out, 0, fs.ErrInvalid
	}
	var id winFileID
	if err = windows.GetFileInformationByHandleEx(h, windows.FileIdInfo, (*byte)(unsafe.Pointer(&id)), uint32(unsafe.Sizeof(id))); err != nil {
		return out, 0, err
	}
	if id.ID == ([16]byte{}) {
		return out, 0, fs.ErrInvalid
	}
	var b winBasic
	if err = windows.GetFileInformationByHandleEx(h, windows.FileBasicInfo, (*byte)(unsafe.Pointer(&b)), uint32(unsafe.Sizeof(b))); err != nil {
		return out, 0, err
	}
	if b.Attributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return out, 0, p.NewProtocolError(p.CodePathOutsideWorkspace, "reparse points are not supported by Windows native authority")
	}
	var info windows.ByHandleFileInformation
	if err = windows.GetFileInformationByHandle(h, &info); err != nil {
		return out, 0, err
	}
	mode, kind := uint32(0666), "file"
	if b.Attributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0 {
		mode, kind = uint32(os.ModeDir|0777), "directory"
	}
	// READONLY does not enforce directory permissions on NTFS.
	// Directory access is governed by the native ACL instead.
	// Project only the exact known private DACL shape, never guess an
	// arbitrary ACL's POSIX permissions. Metadata reads must have READ_CONTROL.
	aclVersion, aclModel, private, err := winACLMetadata(f, kind == "directory")
	if err != nil {
		return out, 0, err
	}
	if private {
		mode = (mode &^ 0777) | (mode & 0700)
	}
	if kind == "file" && b.Attributes&windows.FILE_ATTRIBUTE_READONLY != 0 {
		mode &^= 0222
	}
	changed, changeOK := winTime(b.Change)
	modified, modifiedOK := winTime(b.Write)
	if !changeOK || !modifiedOK {
		return out, 0, errors.New("NTFS change timestamp unavailable")
	}
	// Reject a security/content observation that raced a metadata change.
	fresh, err := winBasicInfo(f)
	if err != nil || fresh.Change != b.Change || fresh.Write != b.Write || fresh.Attributes != b.Attributes {
		return out, 0, stale()
	}
	out = p.MountMetadata{NativeACLVersion: aclVersion, NativeACLModel: aclModel, Identity: fmt.Sprintf("%016x:%x", id.Volume, id.ID), ChangedNS: changed, RemoteFSMetadata: p.RemoteFSMetadata{Kind: kind, Mode: mode, Size: int64(info.FileSizeHigh)<<32 | int64(info.FileSizeLow), ModifiedNS: modified}}
	if kind == "directory" {
		out.Size = 0
	}
	return out, info.NumberOfLinks, nil
}
func winError(err error) error {
	switch {
	case errors.Is(err, windows.STATUS_OBJECT_NAME_NOT_FOUND), errors.Is(err, windows.STATUS_OBJECT_PATH_NOT_FOUND), errors.Is(err, windows.STATUS_NO_SUCH_FILE), errors.Is(err, windows.ERROR_FILE_NOT_FOUND), errors.Is(err, windows.ERROR_PATH_NOT_FOUND):
		return fs.ErrNotExist
	case errors.Is(err, windows.STATUS_OBJECT_NAME_COLLISION), errors.Is(err, windows.ERROR_ALREADY_EXISTS), errors.Is(err, windows.ERROR_FILE_EXISTS):
		return fs.ErrExist
	case errors.Is(err, windows.STATUS_ACCESS_DENIED), errors.Is(err, windows.STATUS_REPARSE_POINT_ENCOUNTERED), errors.Is(err, windows.ERROR_ACCESS_DENIED):
		return fs.ErrPermission
	case errors.Is(err, windows.STATUS_SHARING_VIOLATION), errors.Is(err, windows.ERROR_SHARING_VIOLATION), errors.Is(err, windows.ERROR_LOCK_VIOLATION):
		return p.NewProtocolError(p.CodeVersionConflict, "Windows sharing conflict")
	default:
		return err
	}
}
func winOpenAbsolute(name string, access, share uint32) (*os.File, error) {
	n, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(n, access, share, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, winError(err)
	}
	f := os.NewFile(uintptr(h), name)
	if f == nil {
		windows.CloseHandle(h)
		return nil, fs.ErrInvalid
	}
	return f, nil
}
func winOpenAt(parent *os.File, name string, access, share, disposition, options uint32) (*os.File, error) {
	return winOpenAtSecurity(parent, name, access, share, disposition, options, nil)
}

// A supplied SD is used only at exclusive creation, never on existing objects.
func winOpenAtSecurity(parent *os.File, name string, access, share, disposition, options uint32, sd *windows.SECURITY_DESCRIPTOR) (*os.File, error) {
	if sd != nil && disposition != windows.FILE_CREATE {
		return nil, fs.ErrInvalid
	}
	if parent == nil || !validPath(name) || strings.Contains(name, "/") || name == "." {
		return nil, fs.ErrInvalid
	}
	expectedOwner, restoreOwner, err := winPrepareOwnerForCreate(sd)
	if err != nil {
		return nil, err
	}
	if restoreOwner != nil {
		defer restoreOwner()
	}
	if expectedOwner != nil {
		// Keep a delete-capable handle so a failed owner verification can
		// remove the just-created, unpublished object rather than orphan it.
		access |= windows.DELETE | windows.WRITE_OWNER
	}
	n, err := windows.NewNTUnicodeString(name)
	if err != nil {
		return nil, err
	}
	oa := windows.OBJECT_ATTRIBUTES{RootDirectory: windows.Handle(parent.Fd()), ObjectName: n, Attributes: windows.OBJ_DONT_REPARSE, SecurityDescriptor: sd}
	oa.Length = uint32(unsafe.Sizeof(oa))
	var h windows.Handle
	err = windows.NtCreateFile(&h, access|windows.SYNCHRONIZE, &oa, &windows.IO_STATUS_BLOCK{}, nil, windows.FILE_ATTRIBUTE_NORMAL, share, disposition, options|windows.FILE_SYNCHRONOUS_IO_NONALERT|windows.FILE_OPEN_REPARSE_POINT, 0, 0)
	if err != nil {
		return nil, winError(err)
	}
	f := os.NewFile(uintptr(h), name)
	if f == nil {
		windows.CloseHandle(h)
		return nil, fs.ErrInvalid
	}
	if expectedOwner != nil {
		if ownerErr := winVerifyOwner(f, expectedOwner); ownerErr != nil {
			setErr := windows.SetSecurityInfo(windows.Handle(f.Fd()), windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION, expectedOwner, nil, nil, nil)
			if setErr == nil {
				ownerErr = winVerifyOwner(f, expectedOwner)
			} else {
				ownerErr = errors.Join(ownerErr, setErr)
			}
			if ownerErr != nil {
				flag := byte(1)
				delErr := windows.NtSetInformationFile(windows.Handle(f.Fd()), &windows.IO_STATUS_BLOCK{}, &flag, 1, windows.FileDispositionInformation)
				return nil, errors.Join(ownerErr, delErr, f.Close())
			}
		}
	}
	// Windows case-insensitive lookup and 8.3 aliases must not create
	// two independent Linux dentries for one native object. Ask the
	// kernel for the normalized name of the pinned handle, not a second
	// pathname lookup. A case-only rename can still target an absent exact
	// spelling and is verified using this same function after publication.
	if err = winExactLeaf(f, name); err != nil {
		return nil, errors.Join(err, f.Close())
	}
	return f, nil
}

// FILE_NAME_NORMALIZED (zero flags) expands short names. The returned path
// never leaves this function; only the final UTF-16 component is compared.
func winExactLeaf(f *os.File, expected string) error {
	buf := make([]uint16, 512)
	for {
		n, err := windows.GetFinalPathNameByHandle(windows.Handle(f.Fd()), &buf[0], uint32(len(buf)), 0)
		if err != nil {
			return winError(err)
		}
		if n == 0 || n > 32768 {
			return fs.ErrInvalid
		}
		if n >= uint32(len(buf)) {
			buf = make([]uint16, int(n)+1)
			continue
		}
		actual := windows.UTF16ToString(buf[:n])
		leaf := actual[strings.LastIndexByte(actual, '\\')+1:]
		if leaf != expected {
			return fs.ErrNotExist
		}
		return nil
	}
}

type winRoot struct {
	name      string
	file      *os.File
	identity  string
	dirAccess uint32
}

func openWinRoot(name string) (*winRoot, error) {
	return openWinRootWithAccess(name, winDirAccess)
}

func openWinRootForMutation(name string) (*winRoot, error) {
	return openWinRootWithAccess(name, winDirMutationAccess)
}

func openWinRootWithAccess(name string, access uint32) (*winRoot, error) {
	abs, err := filepath.Abs(name)
	if err != nil {
		return nil, err
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, err
	}
	vol := filepath.VolumeName(resolved)
	if len(vol) != 2 || vol[1] != ':' {
		return nil, errors.New("Windows authority requires a local drive")
	}
	drive, _ := windows.UTF16PtrFromString(vol + "\\")
	if windows.GetDriveType(drive) != windows.DRIVE_FIXED {
		return nil, errors.New("Windows authority requires fixed local disk")
	}
	f, err := winOpenAbsolute(resolved, access, winSharePinned)
	if err != nil {
		return nil, err
	}
	var fsName [32]uint16
	if err = windows.GetVolumeInformationByHandle(windows.Handle(f.Fd()), nil, 0, nil, nil, nil, &fsName[0], uint32(len(fsName))); err != nil || windows.UTF16ToString(fsName[:]) != "NTFS" {
		f.Close()
		return nil, errors.New("Windows native authority requires NTFS")
	}
	md, _, err := winMeta(f)
	if err != nil || md.Kind != "directory" {
		f.Close()
		return nil, errors.New("invalid NTFS authority root")
	}
	return &winRoot{name: resolved, file: f, identity: md.Identity, dirAccess: access}, nil
}
func (r *winRoot) valid() bool {
	if r == nil || r.file == nil {
		return false
	}
	access := r.dirAccess
	if access == 0 {
		access = winDirAccess
	}
	f, err := winOpenAbsolute(r.name, access, winSharePinned)
	if err != nil {
		return false
	}
	defer f.Close()
	md, _, err := winMeta(f)
	return err == nil && md.Identity == r.identity && md.Kind == "directory"
}
func (r *winRoot) close() error {
	if r == nil || r.file == nil {
		return nil
	}
	e := r.file.Close()
	r.file = nil
	return e
}

type winParents struct {
	parent *os.File
	held   []*os.File
}

func (c *winParents) close() error {
	if c == nil {
		return nil
	}
	var err error
	for i := len(c.held) - 1; i >= 0; i-- {
		err = errors.Join(err, c.held[i].Close())
	}
	c.held = nil
	c.parent = nil
	return err
}
func (r *winRoot) parent(name string) (*winParents, error) {
	if !validPath(name) || name == "." {
		return nil, fs.ErrInvalid
	}
	c := &winParents{parent: r.file}
	access := r.dirAccess
	if access == 0 {
		access = winDirAccess
	}
	dirname := path.Dir(name)
	if dirname == "." {
		return c, nil
	}
	for _, part := range strings.Split(dirname, "/") {
		f, err := winOpenAt(c.parent, part, access, winSharePinned, windows.FILE_OPEN, windows.FILE_DIRECTORY_FILE)
		if err != nil {
			c.close()
			return nil, err
		}
		md, _, err := winMeta(f)
		if err != nil || md.Kind != "directory" {
			f.Close()
			c.close()
			return nil, fs.ErrInvalid
		}
		c.held = append(c.held, f)
		c.parent = f
	}
	return c, nil
}
func (r *winRoot) open(name string, access, share, options uint32) (*os.File, *winParents, error) {
	if name == "." {
		f, e := winOpenAbsolute(r.name, access, share)
		if e != nil {
			return nil, nil, e
		}
		md, _, e := winMeta(f)
		if e != nil || md.Identity != r.identity {
			f.Close()
			return nil, nil, stale()
		}
		return f, &winParents{parent: r.file}, nil
	}
	c, e := r.parent(name)
	if e != nil {
		return nil, nil, e
	}
	f, e := winOpenAt(c.parent, path.Base(name), access, share, windows.FILE_OPEN, options)
	if e != nil {
		c.close()
		return nil, nil, e
	}
	return f, c, nil
}
func winLookupAt(parent *os.File, name string) (p.MountMetadata, error) {
	f, e := winOpenAt(parent, name, winAttrAccess, winShareAll, windows.FILE_OPEN, 0)
	if e != nil {
		return p.MountMetadata{}, e
	}
	md, _, e := winMeta(f)
	return md, errors.Join(e, f.Close())
}

type winRenameInfo struct {
	Replace uint32
	Root    windows.Handle
	Length  uint32
	Name    [1]uint16
}

func winRename(source, dest *os.File, name string) error {
	if !validPath(name) || strings.Contains(name, "/") || name == "." {
		return fs.ErrInvalid
	}
	chars, e := windows.UTF16FromString(name)
	if e != nil {
		return e
	}
	chars = chars[:len(chars)-1]
	var dummy winRenameInfo
	size := int(unsafe.Offsetof(dummy.Name)) + len(chars)*2
	raw := make([]byte, max(size, int(unsafe.Sizeof(dummy))))
	x := (*winRenameInfo)(unsafe.Pointer(&raw[0]))
	x.Root = windows.Handle(dest.Fd())
	x.Length = uint32(len(chars) * 2)
	copy(unsafe.Slice(&x.Name[0], len(chars)), chars)
	// No replace. The exact pinned source handle is renamed, never a fresh pathname.
	return winError(windows.NtSetInformationFile(windows.Handle(source.Fd()), &windows.IO_STATUS_BLOCK{}, &raw[0], uint32(size), windows.FileRenameInformation))
}

// winLink creates one hard link to the exact opened file handle in a pinned
// directory. The target name must not already exist; no pathname is reopened.
func winLink(source, dest *os.File, name string) error {
	if source == nil || dest == nil || !validPath(name) || strings.Contains(name, "/") || name == "." {
		return fs.ErrInvalid
	}
	chars, err := windows.UTF16FromString(name)
	if err != nil {
		return err
	}
	chars = chars[:len(chars)-1]
	var dummy winRenameInfo
	size := int(unsafe.Offsetof(dummy.Name)) + len(chars)*2
	raw := make([]byte, max(size, int(unsafe.Sizeof(dummy))))
	x := (*winRenameInfo)(unsafe.Pointer(&raw[0]))
	x.Root = windows.Handle(dest.Fd())
	x.Length = uint32(len(chars) * 2)
	copy(unsafe.Slice(&x.Name[0], len(chars)), chars)
	return winError(windows.NtSetInformationFile(windows.Handle(source.Fd()), &windows.IO_STATUS_BLOCK{}, &raw[0], uint32(size), windows.FileLinkInformation))
}

// winRenameReplace publishes a source handle over an existing regular file
// in one handle-relative NTFS rename. POSIX semantics keep existing read
// handles valid; the caller separately retains the displaced object first.
const winFileRenameInformationEx = 65

type winRenameInfoEx struct {
	Flags  uint32
	Root   windows.Handle
	Length uint32
	Name   [windows.MAX_PATH]uint16
}

// winRenameReplace publishes a source handle over an existing regular file
// in one handle-relative NTFS rename. POSIX semantics keep existing read
// handles valid; the caller separately retains the displaced object first.
func winRenameReplace(source, dest *os.File, name string) error {
	if source == nil || dest == nil || !validPath(name) || strings.Contains(name, "/") || name == "." {
		return fs.ErrInvalid
	}
	chars, err := windows.UTF16FromString(name)
	if err != nil {
		return err
	}
	if len(chars) > len((winRenameInfoEx{}).Name) {
		return fs.ErrInvalid
	}
	var info winRenameInfoEx
	info.Flags = windows.FILE_RENAME_REPLACE_IF_EXISTS | windows.FILE_RENAME_POSIX_SEMANTICS
	info.Root = windows.Handle(dest.Fd())
	info.Length = uint32((len(chars) - 1) * 2)
	copy(info.Name[:], chars)
	// Use the native FileRenameInformationEx class (65), matching Go's
	// Windows Renameat implementation. The fixed header avoids ambiguous
	// FILE_RENAME_INFO_EX variable-buffer sizing across Win32 wrappers.
	return winError(windows.NtSetInformationFile(
		windows.Handle(source.Fd()),
		&windows.IO_STATUS_BLOCK{},
		(*byte)(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
		winFileRenameInformationEx,
	))
}

func winSupportsRenameInfoExVersion(major, build uint32) bool {
	return major > 10 || (major == 10 && build >= 14393)
}
func winAtomicReplaceSupported() bool {
	major, _, build := windows.RtlGetNtVersionNumbers()
	return winSupportsRenameInfoExVersion(major, build)
}

// winQuarantineLinkMatches permits the one temporary extra NTFS hard link
// created by an active atomic replacement. The private quarantine directory
// must contain exactly one UUID entry for this identity, and the kernel link
// count must be exactly two; external or multiply-linked files remain denied.
func winQuarantineLinkMatches(q *winRoot, identity string) bool {
	if q == nil || identity == "" || !q.valid() {
		return false
	}
	dir, _, err := q.open(".", winDirAccess, winShareAll, windows.FILE_DIRECTORY_FILE)
	if err != nil {
		return false
	}
	entries, readErr := dir.ReadDir(maxRetainedInspectionEntries + 1)
	closeErr := dir.Close()
	if len(entries) > maxRetainedInspectionEntries || (readErr != nil && !errors.Is(readErr, io.EOF)) || closeErr != nil {
		return false
	}
	matches := 0
	for _, entry := range entries {
		if !validUUID(entry.Name()) {
			return false
		}
		if entry.IsDir() {
			continue
		}
		f, openErr := winOpenAt(q.file, entry.Name(), winAttrAccess, winShareAll, windows.FILE_OPEN, windows.FILE_NON_DIRECTORY_FILE)
		if openErr != nil {
			return false
		}
		md, links, metaErr := winMeta(f)
		fileCloseErr := f.Close()
		if metaErr != nil || fileCloseErr != nil {
			return false
		}
		if md.Identity == identity {
			if md.Kind != "file" || links != 2 {
				return false
			}
			matches++
		}
	}
	return matches == 1 && q.valid()
}

// Keep the volatile access timestamp outside winMeta's content version.
func winMountAttributes(f *os.File, md p.MountMetadata) (p.MountMetadata, error) {
	var b winBasic
	if err := windows.GetFileInformationByHandleEx(windows.Handle(f.Fd()), windows.FileBasicInfo, (*byte)(unsafe.Pointer(&b)), uint32(unsafe.Sizeof(b))); err != nil {
		return p.MountMetadata{}, err
	}
	changed, changeOK := winTime(b.Change)
	modified, modifiedOK := winTime(b.Write)
	access, accessOK := winTime(b.Access)
	if !changeOK || !modifiedOK || changed != md.ChangedNS || modified != md.ModifiedNS {
		return p.MountMetadata{}, stale()
	}
	// Old/exceptional access timestamps need not make the file unreadable.
	// An explicit atime mutation still requires a known observation.
	md.AccessTimeKnown = accessOK
	if accessOK {
		md.AccessedNS = access
	}
	return md, nil
}

// Attribute observation for callers that need atime. winLookupAt remains
// version-only for all identity and durability checks.
func winLookupAttributesAt(parent *os.File, name string) (p.MountMetadata, error) {
	f, err := winOpenAt(parent, name, winAttrAccess, winShareAll, windows.FILE_OPEN, 0)
	if err != nil {
		return p.MountMetadata{}, err
	}
	defer f.Close()
	md, _, err := winMeta(f)
	if err != nil {
		return md, err
	}
	return winMountAttributes(f, md)
}
