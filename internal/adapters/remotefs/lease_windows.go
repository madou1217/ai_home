package remotefs

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Named events are used only as kernel-reference-counted existence markers,
// never as signalled locks. A short named mutex serializes admission for each
// directory identity. All handles are non-inheritable, and kernel reference
// counts are released on process exit, including a crashed reader.
// Access denied or an unexpected object type always denies admission.
type winLeaseDirectory struct {
	path, identity string
	dir            *os.File
	marker         windows.Handle
}
type winAuthorityLease struct {
	canonical string
	dirs      []winLeaseDirectory
}

func (l *winAuthorityLease) Close() error {
	if l == nil {
		return nil
	}
	var err error
	for i := len(l.dirs) - 1; i >= 0; i-- {
		d := l.dirs[i]
		if d.marker != 0 {
			err = errors.Join(err, windows.CloseHandle(d.marker))
		}
		if d.dir != nil {
			err = errors.Join(err, d.dir.Close())
		}
	}
	l.dirs = nil
	return err
}
func winObjectName(prefix, identity string) (*uint16, error) {
	sum := sha256.Sum256([]byte(identity))
	return windows.UTF16PtrFromString(prefix + hex.EncodeToString(sum[:]))
}
func winPinnedID(f *os.File) (string, error) {
	var id winFileID
	if err := windows.GetFileInformationByHandleEx(windows.Handle(f.Fd()), windows.FileIdInfo, (*byte)(unsafe.Pointer(&id)), uint32(unsafe.Sizeof(id))); err != nil {
		return "", err
	}
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &info); err != nil {
		return "", err
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 || info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return "", ErrAuthorityBinding
	}
	return fmt.Sprintf("%016x:%x", id.Volume, id.ID), nil
}

// Volume GUID paths make the chain independent of DOS aliases, SUBST drives,
// and case spelling. The final path is obtained from the open root handle.
func winCanonicalPath(f *os.File) (string, error) {
	buf := make([]uint16, 32768)
	const volumeNameGUID = 1
	n, err := windows.GetFinalPathNameByHandle(windows.Handle(f.Fd()), &buf[0], uint32(len(buf)), volumeNameGUID)
	if err != nil || n == 0 || n >= uint32(len(buf)) {
		return "", errors.New("cannot resolve NTFS authority volume path")
	}
	s := windows.UTF16ToString(buf[:n])
	if !strings.HasPrefix(strings.ToLower(s), "\\\\?\\volume{") {
		return "", errors.New("authority requires canonical local volume GUID")
	}
	return s, nil
}
func winAncestorPaths(canonical string) ([]string, error) {
	i := strings.Index(canonical, "}\\")
	if i < 0 {
		return nil, ErrAuthorityBinding
	}
	volume := canonical[:i+2]
	paths := []string{volume}
	rest := strings.TrimSuffix(canonical[i+2:], "\\")
	if rest == "" {
		return nil, errors.New("volume root cannot be a writable authority")
	}
	for _, part := range strings.Split(rest, "\\") {
		if part == "" || part == "." || part == ".." || strings.ContainsAny(part, ":/") {
			return nil, ErrAuthorityBinding
		}
		next := strings.TrimSuffix(paths[len(paths)-1], "\\") + "\\" + part
		paths = append(paths, next)
		if len(paths) > 128 {
			return nil, errors.New("authority ancestry too deep")
		}
	}
	return paths, nil
}
func (l *winAuthorityLease) valid(root *winRoot) bool {
	if l == nil || root == nil || len(l.dirs) == 0 || legacyWinVolumeFree(root.identity) != nil {
		return false
	}
	canonical, err := winCanonicalPath(root.file)
	if err != nil || !strings.EqualFold(canonical, l.canonical) {
		return false
	}
	// Held no-delete-share directory handles prevent ordinary namespace
	// moves; check path identity again to detect aliases/substitutions.
	for _, d := range l.dirs {
		f, e := winOpenAbsolute(d.path, winAttrAccess, winSharePinned)
		if e != nil {
			return false
		}
		id, e := winPinnedID(f)
		_ = f.Close()
		if e != nil || id != d.identity || d.marker == 0 {
			return false
		}
	}
	return l.dirs[len(l.dirs)-1].identity == root.identity
}
func legacyWinVolumeFree(identity string) error {
	volume := strings.SplitN(identity, ":", 2)[0]
	name, e := winObjectName("Global\\AIH.RemoteFS.", "volume:"+volume)
	if e != nil {
		return e
	}
	h, e := windows.OpenMutex(windows.SYNCHRONIZE, false, name)
	if errors.Is(e, windows.ERROR_FILE_NOT_FOUND) {
		return nil
	}
	if e != nil {
		return e
	}
	_ = windows.CloseHandle(h)
	return errors.New("previous native writer lease active; stop all old-version writers before upgrade")
}
func acquireWinAuthorityLease(root *winRoot) (*winAuthorityLease, error) {
	if err := legacyWinVolumeFree(root.identity); err != nil {
		return nil, err
	}
	canonical, err := winCanonicalPath(root.file)
	if err != nil {
		return nil, err
	}
	paths, err := winAncestorPaths(canonical)
	if err != nil {
		return nil, err
	}
	l := &winAuthorityLease{canonical: canonical}
	success := false
	defer func() {
		if !success {
			_ = l.Close()
		}
	}()
	volume := strings.SplitN(root.identity, ":", 2)[0]
	for i, path := range paths {
		f, e := winOpenAbsolute(path, winAttrAccess, winSharePinned)
		if e != nil {
			return nil, e
		}
		id, e := winPinnedID(f)
		exclusive := i == len(paths)-1
		if e != nil || strings.SplitN(id, ":", 2)[0] != volume || (exclusive && id != root.identity) {
			_ = f.Close()
			return nil, ErrAuthorityBinding
		}
		marker, e := acquireWinDirectoryMarker(id, exclusive)
		if e != nil {
			_ = f.Close()
			return nil, e
		}
		l.dirs = append(l.dirs, winLeaseDirectory{path: path, identity: id, dir: f, marker: marker})
	}
	if !l.valid(root) {
		return nil, stale()
	}
	if err = legacyWinVolumeFree(root.identity); err != nil {
		return nil, err
	}
	success = true
	return l, nil
}
func winEventExists(name *uint16) (bool, error) {
	h, e := windows.OpenEvent(windows.SYNCHRONIZE, false, name)
	if errors.Is(e, windows.ERROR_FILE_NOT_FOUND) {
		return false, nil
	}
	if e != nil {
		return false, e
	}
	_ = windows.CloseHandle(h)
	return true, nil
}
func acquireWinDirectoryMarker(identity string, exclusive bool) (marker windows.Handle, retErr error) {
	gate, e := winObjectName("Global\\AIH.RemoteFS.v2.gate.", identity)
	if e != nil {
		return 0, e
	}
	readers, e := winObjectName("Global\\AIH.RemoteFS.v2.readers.", identity)
	if e != nil {
		return 0, e
	}
	writer, e := winObjectName("Global\\AIH.RemoteFS.v2.writer.", identity)
	if e != nil {
		return 0, e
	}
	h, e := windows.CreateMutex(nil, false, gate)
	if e != nil && !errors.Is(e, windows.ERROR_ALREADY_EXISTS) {
		return 0, e
	}
	if h == 0 {
		return 0, ErrAuthorityBinding
	}
	defer windows.CloseHandle(h)
	// Windows mutex ownership is thread-affine, not goroutine-affine.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	status, e := windows.WaitForSingleObject(h, 1000)
	if e != nil {
		return 0, e
	}
	if status != windows.WAIT_OBJECT_0 && status != windows.WAIT_ABANDONED {
		return 0, ErrAuthorityBusy
	}
	defer func() {
		if e := windows.ReleaseMutex(h); e != nil {
			if marker != 0 {
				_ = windows.CloseHandle(marker)
				marker = 0
			}
			retErr = errors.Join(retErr, e)
		}
	}()
	if exists, e := winEventExists(writer); e != nil {
		return 0, e
	} else if exists {
		return 0, ErrAuthorityBusy
	}
	name := readers
	if exclusive {
		if exists, e := winEventExists(readers); e != nil {
			return 0, e
		} else if exists {
			return 0, ErrAuthorityBusy
		}
		name = writer
	}
	marker, e = windows.CreateEvent(nil, 1, 0, name)
	if errors.Is(e, windows.ERROR_ALREADY_EXISTS) && !exclusive && marker != 0 {
		return marker, nil
	}
	if e != nil || marker == 0 {
		if marker != 0 {
			_ = windows.CloseHandle(marker)
		}
		if e == nil {
			e = ErrAuthorityBinding
		}
		return 0, e
	}
	return marker, nil
}
