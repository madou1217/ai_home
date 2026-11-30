package remotefs

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"github.com/madou1217/ai_home/internal/adapters/remotefs/journal"
	"golang.org/x/sys/windows"
)

func acquireWinWriterMutex(scope string) (windows.Handle, error) {
	sum := sha256.Sum256([]byte(scope))
	name, err := windows.UTF16PtrFromString("Global\\AIH.RemoteFS." + hex.EncodeToString(sum[:]))
	if err != nil {
		return 0, err
	}
	h, err := windows.CreateMutex(nil, false, name)
	if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		if h != 0 {
			_ = windows.CloseHandle(h)
		}
		return 0, ErrAuthorityBusy
	}
	if err != nil {
		return 0, err
	}
	return h, nil
}

// ADS is internal metadata, never addressable through the exported
// path validator. The stream handle must have the exact root file ID;
// a substitution or unsupported filesystem fails closed.
func openWinRootBinding(root *winRoot, create bool) (*os.File, error) {
	if root == nil || !root.valid() {
		return nil, stale()
	}
	name := root.name
	if filepath.Dir(name) == name {
		return nil, errors.New("volume root cannot be a writable NTFS authority")
	}
	if !strings.HasPrefix(name, `\\?\`) {
		name = `\\?\` + name
	}
	name += ":AIH.RemoteFS.Authority:$DATA"
	n, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	access := uint32(windows.GENERIC_READ)
	disposition := uint32(windows.OPEN_EXISTING)
	share := uint32(winShareAll)
	if create {
		access |= windows.GENERIC_WRITE
		disposition = windows.CREATE_NEW
		share = windows.FILE_SHARE_READ
	}
	h, err := windows.CreateFile(n, access, share, nil, disposition, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_WRITE_THROUGH, 0)
	if err != nil {
		return nil, winError(err)
	}
	var id winFileID
	if err = windows.GetFileInformationByHandleEx(h, windows.FileIdInfo, (*byte)(unsafe.Pointer(&id)), uint32(unsafe.Sizeof(id))); err != nil ||
		fmt.Sprintf("%016x:%x", id.Volume, id.ID) != root.identity || !root.valid() {
		_ = windows.CloseHandle(h)
		return nil, ErrAuthorityBinding
	}
	f := os.NewFile(uintptr(h), name)
	if f == nil {
		_ = windows.CloseHandle(h)
		return nil, fs.ErrInvalid
	}
	return f, nil
}
func readWinRootBinding(root *winRoot) (string, error) {
	f, err := openWinRootBinding(root, false)
	if errors.Is(err, fs.ErrNotExist) && root.valid() {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 257))
	if err != nil {
		return "", err
	}
	s := string(raw)
	if !validBinding(s) || !root.valid() {
		return "", ErrAuthorityBinding
	}
	return s, nil
}
func installWinRootBinding(root *winRoot, s string) error {
	if !validBinding(s) {
		return ErrAuthorityBinding
	}
	// Probe the strict directory barrier before modifying authority metadata.
	if err := flushWinDir(root.file); err != nil {
		return err
	}
	f, err := openWinRootBinding(root, true)
	if err != nil {
		return err
	}
	n, e := io.WriteString(f, s)
	if e != nil || n != len(s) {
		_ = f.Close()
		return errors.Join(ErrAuthorityBinding, e)
	}
	if err = errors.Join(f.Sync(), f.Close(), flushWinDir(root.file)); err != nil {
		return err
	}
	actual, err := readWinRootBinding(root)
	if err != nil || actual != s {
		return ErrAuthorityBinding
	}
	return nil
}
func winJournalIdentity(name string) (string, error) {
	f, err := winOpenAbsolute(name, winAttrAccess, winShareAll)
	if err != nil {
		return "", err
	}
	defer f.Close()
	md, links, err := winMeta(f)
	if err != nil || md.Kind != "file" || links != 1 {
		return "", ErrAuthorityBinding
	}
	return md.Identity, nil
}
func syncWinBindingState(state *winRoot, db string) error {
	f, err := os.OpenFile(db, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	if err = errors.Join(f.Sync(), f.Close()); err != nil {
		return err
	}
	return flushWinDir(state.file)
}

func winBindingIdentity(name string, dir bool) (string, error) {
	if _, err := os.Lstat(name); err != nil {
		return "", err
	}
	if !dir {
		return winJournalIdentity(name)
	}
	if err := journal.ValidatePrivateDirectory(name); err != nil {
		return "", err
	}
	r, err := openWinRoot(name)
	if err != nil {
		return "", err
	}
	defer r.close()
	return r.identity, nil
}
