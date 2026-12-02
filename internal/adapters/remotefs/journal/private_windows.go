//go:build windows

package journal

import (
	"errors"
	"golang.org/x/sys/windows"
	"unsafe"
)

// On NTFS mode 0600/0700 is not a privacy boundary. Require an ACL limited
// to the current user, SYSTEM and Administrators, with no unsupported allow ACEs.
func validatePrivate(path string, dir bool) error {
	n, e := windows.UTF16PtrFromString(path)
	if e != nil {
		return e
	}
	h, e := windows.CreateFile(n, windows.READ_CONTROL|windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if e != nil {
		return e
	}
	defer windows.CloseHandle(h)
	var fi windows.ByHandleFileInformation
	if e = windows.GetFileInformationByHandle(h, &fi); e != nil {
		return e
	}
	if fi.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 || (fi.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0) != dir || (!dir && fi.NumberOfLinks != 1) {
		return errors.New("unsafe NTFS journal object")
	}
	sd, e := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if e != nil {
		return e
	}
	token, e := windows.GetCurrentProcessToken().GetTokenUser()
	if e != nil {
		return e
	}
	me := token.User.Sid
	sys, e := windows.CreateWellKnownSid(windows.WinLocalSystemSid)
	if e != nil {
		return e
	}
	admins, e := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if e != nil {
		return e
	}
	owner, _, e := sd.Owner()
	// Elevated Windows tokens commonly select BUILTIN\Administrators as
	// the default owner. This is safe only because the DACL below is still
	// restricted to this user, SYSTEM and Administrators.
	if e != nil || owner == nil || (!owner.Equals(me) && !owner.Equals(admins)) {
		return errors.New("NTFS journal must be owned by current user or Administrators")
	}
	acl, _, e := sd.DACL()
	if e != nil || acl == nil || acl.AceCount == 0 {
		return errors.New("NTFS journal requires a restrictive DACL")
	}
	mine := false
	for i := uint32(0); i < uint32(acl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if e = windows.GetAce(acl, i, &ace); e != nil {
			return e
		}
		// Refuse unknown/object/callback ACE types rather than guessing.
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			return errors.New("unsupported NTFS journal ACL entry")
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		if !sid.Equals(me) && !sid.Equals(sys) && !sid.Equals(admins) {
			return errors.New("NTFS journal ACL grants access to another principal")
		}
		if sid.Equals(me) && ace.Mask&windows.GENERIC_ALL != 0 {
			mine = true
		}
		if sid.Equals(me) && ace.Mask&0x001f01ff == 0x001f01ff {
			mine = true
		}
	}
	if !mine {
		return errors.New("NTFS journal requires current-user full access")
	}
	return nil
}
func ValidatePrivateDirectory(path string) error { return validatePrivate(path, true) }

func ValidatePrivateFile(path string) error { return validatePrivate(path, false) }
