//go:build windows

package remotefs

import (
	"errors"
	"os"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The connector's Windows token is the authority identity. Only the exact
// current-user private DACL is projected as 0600/0700; Windows administrative
// privileges and parent-directory delete rights remain native OS semantics.
var privateAuthoritySID = sync.OnceValues(func() (*windows.SID, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	if user == nil || user.User.Sid == nil {
		return nil, errors.New("Windows authority SID unavailable")
	}
	return user.User.Sid.Copy()
})

func winPrivateSecurityDescriptor(directory bool) (*windows.SECURITY_DESCRIPTOR, error) {
	sid, err := privateAuthoritySID()
	if err != nil {
		return nil, err
	}
	name := sid.String()
	if name == "" {
		return nil, errors.New("Windows authority SID unavailable")
	}
	flags := ""
	if directory {
		flags = "OICI"
	}
	// Protected DACL at FILE_CREATE, not a post-create ACL repair.
	return windows.SecurityDescriptorFromString("O:" + name + "D:P(A;" + flags + ";FA;;;" + name + ")")
}

func winPrivateACLShape(sd *windows.SECURITY_DESCRIPTOR, ownerSID *windows.SID, directory bool) (bool, error) {
	if sd == nil || ownerSID == nil {
		return false, errors.New("missing Windows security descriptor")
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return false, err
	}
	if owner == nil || !owner.Equals(ownerSID) {
		return false, nil
	}
	control, _, err := sd.Control()
	if err != nil {
		return false, err
	}
	if control&windows.SE_DACL_PROTECTED == 0 || control&windows.SE_DACL_PRESENT == 0 {
		return false, nil
	}
	acl, _, err := sd.DACL()
	if err != nil {
		return false, err
	}
	if acl == nil || acl.AceCount != 1 {
		return false, nil
	}
	var ace *windows.ACCESS_ALLOWED_ACE
	if err = windows.GetAce(acl, 0, &ace); err != nil {
		return false, err
	}
	if ace == nil || ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
		return false, nil
	}
	flags := uint8(0)
	if directory {
		flags = windows.OBJECT_INHERIT_ACE | windows.CONTAINER_INHERIT_ACE
	}
	// FILE_ALL_ACCESS is the mapped native rights, not GENERIC_ALL.
	const allFileRights = 0x001f01ff
	if ace.Header.AceFlags != flags || ace.Mask != allFileRights {
		return false, nil
	}
	aceSID := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
	return aceSID.Equals(ownerSID), nil
}

func winHasPrivateACL(f *os.File, directory bool) (bool, error) {
	sid, err := privateAuthoritySID()
	if err != nil {
		return false, err
	}
	sd, err := windows.GetSecurityInfo(windows.Handle(f.Fd()), windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return false, err
	}
	return winPrivateACLShape(sd, sid, directory)
}
