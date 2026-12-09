//go:build windows

package networkidentity

import (
	"bytes"
	"errors"
	"github.com/madou1217/ai_home/internal/adapters/windowsprivacy"
	"golang.org/x/sys/windows"
	"os"
	"path/filepath"
	"runtime"
	"unsafe"
)

// Create the directory with its restricted DACL from the first operation.
// Existing roots are never silently repaired or granted additional access.
func preparePrivateRoot(root string) error {
	if _, err := os.Lstat(root); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(root), 0700); err != nil {
		return err
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	sid := user.User.Sid.String()
	sd, err := windows.SecurityDescriptorFromString("O:" + sid + "D:P(A;OICI;FA;;;" + sid + ")(A;OICI;FA;;;SY)")
	if err != nil {
		return err
	}
	name, err := windows.UTF16PtrFromString(root)
	if err != nil {
		return err
	}
	sa := windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}
	err = windows.CreateDirectory(name, &sa)
	runtime.KeepAlive(sd)
	if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return nil
	}
	if err != nil {
		return err
	}
	// Windows CreateDirectory ignores O: in SECURITY_ATTRIBUTES and assigns
	// TokenOwner (BUILTIN\Administrators when elevated). Pin ownership of the
	// newly created root to the current user immediately via a no-reparse handle.
	h, openErr := windows.CreateFile(
		name,
		windows.WRITE_OWNER,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT,
		0,
	)
	if openErr != nil {
		return openErr
	}
	defer windows.CloseHandle(h)
	return windows.SetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION, user.User.Sid, nil, nil, nil)
}
func validatePrivate(path string, _ os.FileInfo, dir bool) error {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	h, err := windows.CreateFile(name, windows.READ_CONTROL|windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	return validateHandle(h, dir)
}
func validateHandle(h windows.Handle, dir bool) error {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return err
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 || (info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0) != dir || (!dir && info.NumberOfLinks != 1) {
		return errors.New("unsafe Windows identity object")
	}
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	owner, _, err := sd.Owner()
	if err != nil || owner == nil || !windowsprivacy.OwnerMatches(user.User.Sid, owner, !dir) {
		return errors.New("identity object must be owned by current Windows user")
	}
	if dir {
		control, _, err := sd.Control()
		if err != nil || control&windows.SE_DACL_PROTECTED == 0 {
			return errors.New("identity directory DACL must be protected")
		}
	}
	acl, _, err := sd.DACL()
	if err != nil || acl == nil || acl.AceCount == 0 {
		return errors.New("identity object requires private DACL")
	}
	mine := false
	for i := uint32(0); i < uint32(acl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(acl, i, &ace); err != nil {
			return err
		}
		if ace == nil || ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			return errors.New("unsupported identity ACL entry")
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		if !sid.Equals(user.User.Sid) && sid.String() != "S-1-5-18" {
			return errors.New("identity ACL grants another principal access")
		}
		if sid.Equals(user.User.Sid) && ace.Mask&0x001f01ff == 0x001f01ff && ace.Header.AceFlags&8 == 0 && (!dir || ace.Header.AceFlags&3 == 3) {
			mine = true
		}
	}
	if !mine {
		return errors.New("identity DACL lacks current-user full access")
	}
	return nil
}

// DPAPI uses the current Windows user, never machine-wide protection or UI.
var envelope = []byte("AIH-DPAPI-1\x00")

func protectKey(k []byte) ([]byte, error) {
	if len(k) != 64 {
		return nil, errors.New("invalid private key")
	}
	in := windows.DataBlob{Size: uint32(len(k)), Data: &k[0]}
	var out windows.DataBlob
	err := windows.CryptProtectData(&in, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	runtime.KeepAlive(k)
	if err != nil {
		return nil, err
	}
	defer windows.LocalFree(windows.Handle(uintptr(unsafe.Pointer(out.Data))))
	return append(append([]byte(nil), envelope...), unsafe.Slice(out.Data, int(out.Size))...), nil
}
func unprotectKey(k []byte) ([]byte, error) {
	if !bytes.HasPrefix(k, envelope) || len(k) <= len(envelope) || len(k) > 65536 {
		return nil, errors.New("invalid DPAPI identity envelope")
	}
	k = k[len(envelope):]
	in := windows.DataBlob{Size: uint32(len(k)), Data: &k[0]}
	var out windows.DataBlob
	err := windows.CryptUnprotectData(&in, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	runtime.KeepAlive(k)
	if err != nil {
		return nil, err
	}
	defer windows.LocalFree(windows.Handle(uintptr(unsafe.Pointer(out.Data))))
	raw := unsafe.Slice(out.Data, int(out.Size))
	defer clear(raw)
	if len(raw) != 64 {
		return nil, errors.New("invalid DPAPI identity key")
	}
	return append([]byte(nil), raw...), nil
}
