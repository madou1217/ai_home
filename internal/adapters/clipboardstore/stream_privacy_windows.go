//go:build windows

package clipboardstore

import (
	"errors"
	"fmt"
	"github.com/madou1217/ai_home/internal/adapters/windowsprivacy"
	"os"
	"path/filepath"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Create a protected inheritable DACL atomically with the root. Never
// repair an existing root in place, or infer privacy from POSIX mode bits.
func makePrivateStreamRoot(path string) error {
	if _, err := os.Lstat(path); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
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
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	sa := windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}
	err = windows.CreateDirectory(name, &sa)
	runtime.KeepAlive(sd)
	if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return nil
	}
	return err
}

func streamPrivateObject(path string, info os.FileInfo, dir bool) bool {
	return validateWindowsStreamObject(path, info, dir, false) == nil
}
func streamPrivateRoot(path string, info os.FileInfo) bool {
	return validateWindowsStreamObject(path, info, true, true) == nil
}
func validateWindowsStreamObject(path string, expected os.FileInfo, dir, protected bool) error {
	if expected == nil || expected.IsDir() != dir || (!dir && !expected.Mode().IsRegular()) {
		return errStageRootUnsafe
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	h, err := windows.CreateFile(name, windows.READ_CONTROL|windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(h), path)
	if f == nil {
		windows.CloseHandle(h)
		return errStageRootUnsafe
	}
	defer f.Close()
	actual, err := f.Stat()
	if err != nil || !os.SameFile(expected, actual) {
		return errStageRootUnsafe
	}
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return err
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 || (info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0) != dir || (!dir && info.NumberOfLinks != 1) {
		return errStageRootUnsafe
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
	if err != nil || owner == nil || !windowsprivacy.OwnerMatches(user.User.Sid, owner, !protected) {
		return fmt.Errorf("%w: Windows stream owner must be current user", errStageRootUnsafe)
	}
	if protected {
		control, _, err := sd.Control()
		if err != nil || control&windows.SE_DACL_PROTECTED == 0 {
			return fmt.Errorf("%w: Windows stream root requires protected DACL", errStageRootUnsafe)
		}
	}
	acl, _, err := sd.DACL()
	if err != nil || acl == nil || acl.AceCount == 0 {
		return errStageRootUnsafe
	}
	mine := false
	for i := uint32(0); i < uint32(acl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(acl, i, &ace); err != nil {
			return err
		}
		if ace == nil || ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			return errStageRootUnsafe
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		if !sid.Equals(user.User.Sid) && sid.String() != "S-1-5-18" {
			return errStageRootUnsafe
		}
		if sid.Equals(user.User.Sid) && ace.Mask&0x001f01ff == 0x001f01ff && ace.Header.AceFlags&8 == 0 && (!dir || ace.Header.AceFlags&3 == 3 && ace.Header.AceFlags&4 == 0) {
			mine = true
		}
	}
	if !mine {
		return errStageRootUnsafe
	}
	return nil
}
