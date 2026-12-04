//go:build windows

package remotefs

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"runtime"
	"sync"
	"unsafe"

	p "github.com/madou1217/ai_home/internal/remoteconnector"
	"golang.org/x/sys/windows"
)

// The connector's Windows token is the authority identity. Only the exact
// current-user private DACL is projected as 0600/0700; Windows administrative
// privileges and parent-directory delete rights remain native OS semantics.
var (
	privateAuthoritySID = sync.OnceValues(func() (*windows.SID, error) {
		user, err := windows.GetCurrentProcessToken().GetTokenUser()
		if err != nil {
			return nil, err
		}
		if user == nil || user.User.Sid == nil {
			return nil, errors.New("Windows authority SID unavailable")
		}
		return user.User.Sid.Copy()
	})
	winRestorePrivilegeMu sync.Mutex
)

type winTokenOwnerInfo struct {
	Owner *windows.SID
}

func winCurrentTokenOwnerSID() (*windows.SID, error) {
	buf := make([]byte, 1024)
	var returned uint32
	token := windows.GetCurrentProcessToken()
	if err := windows.GetTokenInformation(token, windows.TokenOwner, &buf[0], uint32(len(buf)), &returned); err != nil {
		return nil, err
	}
	info := (*winTokenOwnerInfo)(unsafe.Pointer(&buf[0]))
	if info.Owner == nil {
		return nil, errors.New("Windows default token owner unavailable")
	}
	return info.Owner.Copy()
}

// winEnableRestorePrivilege enables SeRestorePrivilege for the short interval
// in which an elevated authority creates an object owned by TokenUser rather
// than the elevated token's default owner (often BUILTIN\\Administrators).
func winTokenPrivilegeEnabled(token windows.Token, luid windows.LUID) (bool, error) {
	buf := make([]byte, 16*1024)
	var returned uint32
	if err := windows.GetTokenInformation(token, windows.TokenPrivileges, &buf[0], uint32(len(buf)), &returned); err != nil {
		return false, err
	}
	info := (*windows.Tokenprivileges)(unsafe.Pointer(&buf[0]))
	if info.PrivilegeCount == 0 {
		return false, nil
	}
	entries := unsafe.Slice(&info.Privileges[0], int(info.PrivilegeCount))
	for _, entry := range entries {
		if entry.Luid == luid {
			return entry.Attributes&windows.SE_PRIVILEGE_ENABLED != 0, nil
		}
	}
	return false, nil
}

// winEnableRestorePrivilege enables SeRestorePrivilege for the short interval
// in which an elevated authority creates an object owned by TokenUser rather
// than the elevated token's default owner (often BUILTIN\\Administrators).
func winEnableRestorePrivilege() (func(), error) {
	winRestorePrivilegeMu.Lock()
	unlock := true
	defer func() {
		if unlock {
			winRestorePrivilegeMu.Unlock()
		}
	}()
	name, err := windows.UTF16PtrFromString("SeRestorePrivilege")
	if err != nil {
		return nil, err
	}
	var luid windows.LUID
	if err = windows.LookupPrivilegeValue(nil, name, &luid); err != nil {
		return nil, err
	}
	var token windows.Token
	if err = windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY|windows.TOKEN_ADJUST_PRIVILEGES, &token); err != nil {
		return nil, err
	}
	next := windows.Tokenprivileges{PrivilegeCount: 1}
	next.Privileges[0] = windows.LUIDAndAttributes{Luid: luid, Attributes: windows.SE_PRIVILEGE_ENABLED}
	var previous windows.Tokenprivileges
	var returned uint32
	runtime.LockOSThread()
	err = windows.AdjustTokenPrivileges(token, false, &next, uint32(unsafe.Sizeof(previous)), &previous, &returned)
	runtime.UnlockOSThread()
	if err != nil {
		_ = token.Close()
		return nil, err
	}
	enabled, err := winTokenPrivilegeEnabled(token, luid)
	if err != nil || !enabled {
		runtime.LockOSThread()
		_ = windows.AdjustTokenPrivileges(token, false, &previous, 0, nil, nil)
		runtime.UnlockOSThread()
		_ = token.Close()
		if err != nil {
			return nil, err
		}
		return nil, errors.New("SeRestorePrivilege is not assigned to the current token")
	}
	unlock = false
	var once sync.Once
	return func() {
		once.Do(func() {
			runtime.LockOSThread()
			_ = windows.AdjustTokenPrivileges(token, false, &previous, 0, nil, nil)
			runtime.UnlockOSThread()
			_ = token.Close()
			winRestorePrivilegeMu.Unlock()
		})
	}, nil
}

func winPrepareOwnerForCreate(sd *windows.SECURITY_DESCRIPTOR) (*windows.SID, func(), error) {
	if sd == nil {
		return nil, nil, nil
	}
	owner, _, err := sd.Owner()
	if err != nil || owner == nil {
		return nil, nil, err
	}
	expected, err := owner.Copy()
	if err != nil {
		return nil, nil, err
	}
	defaultOwner, err := winCurrentTokenOwnerSID()
	if err != nil {
		return nil, nil, err
	}
	if expected.Equals(defaultOwner) {
		return expected, nil, nil
	}
	restore, err := winEnableRestorePrivilege()
	if err != nil {
		return nil, nil, fmt.Errorf("setting NTFS object owner to the authority user requires SeRestorePrivilege: %w", err)
	}
	return expected, restore, nil
}

func winVerifyOwner(f *os.File, expected *windows.SID) error {
	if f == nil || expected == nil {
		return errors.New("missing NTFS owner verification input")
	}
	sd, err := windows.GetSecurityInfo(windows.Handle(f.Fd()), windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return err
	}
	if owner == nil || !owner.Equals(expected) {
		return errors.New("NTFS object owner does not match the current authority user")
	}
	return nil
}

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

// Hash the ordered ACEs and owner/group/control semantics, excluding allocation
// padding and SACLs (which require a different security privilege). No raw SID
// or ACL is sent to the remote agent. NULL and empty DACLs remain distinct.
func winACLVersion(sd *windows.SECURITY_DESCRIPTOR) (string, error) {
	if sd == nil || !sd.IsValid() {
		return "", errors.New("invalid NTFS security descriptor")
	}
	control, revision, err := sd.Control()
	if err != nil {
		return "", err
	}
	owner, _, err := sd.Owner()
	if err != nil || owner == nil {
		return "", errors.New("NTFS owner unavailable")
	}
	group, _, err := sd.Group()
	if err != nil {
		return "", err
	}
	h := sha256.New()
	const mask = windows.SE_OWNER_DEFAULTED | windows.SE_GROUP_DEFAULTED | windows.SE_DACL_PRESENT | windows.SE_DACL_DEFAULTED | windows.SE_DACL_AUTO_INHERIT_REQ | windows.SE_DACL_AUTO_INHERITED | windows.SE_DACL_PROTECTED
	ownerName := owner.String()
	if ownerName == "" {
		return "", errors.New("invalid NTFS owner SID")
	}
	groupName := "-"
	if group != nil {
		groupName = group.String()
		if groupName == "" {
			return "", errors.New("invalid NTFS group SID")
		}
	}
	fmt.Fprintf(h, "aih-ntfs-acl-v1:%d:%d:%s:%s:", revision, control&mask, ownerName, groupName)
	if control&windows.SE_DACL_PRESENT == 0 {
		h.Write([]byte("absent"))
	} else {
		acl, _, err := sd.DACL()
		if err != nil {
			return "", err
		}
		if acl == nil {
			h.Write([]byte("null"))
		} else {
			fmt.Fprintf(h, "acl:%d:%d:", *(*byte)(unsafe.Pointer(acl)), acl.AceCount)
			total := 8
			for i := uint32(0); i < uint32(acl.AceCount); i++ {
				var ace *windows.ACCESS_ALLOWED_ACE
				if err = windows.GetAce(acl, i, &ace); err != nil {
					return "", err
				}
				if ace == nil || ace.Header.AceSize < 4 || total+int(ace.Header.AceSize) > 65535 {
					return "", errors.New("invalid NTFS ACE size")
				}
				total += int(ace.Header.AceSize)
				fmt.Fprintf(h, "%d:", ace.Header.AceSize)
				h.Write(unsafe.Slice((*byte)(unsafe.Pointer(ace)), int(ace.Header.AceSize)))
			}
		}
	}
	runtime.KeepAlive(sd)
	return "sha256:" + hex.EncodeToString(h.Sum(nil)), nil
}

func winACLMetadata(f *os.File, directory bool) (string, string, bool, error) {
	sid, err := privateAuthoritySID()
	if err != nil {
		return "", "", false, err
	}
	sd, err := windows.GetSecurityInfo(windows.Handle(f.Fd()), windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.GROUP_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return "", "", false, err
	}
	version, err := winACLVersion(sd)
	if err != nil {
		return "", "", false, err
	}
	private, err := winPrivateACLShape(sd, sid, directory)
	if err != nil {
		return "", "", false, err
	}
	model := "native-opaque"
	if private {
		model = "private-protected"
	}
	return version, model, private, nil
}

// applyWinPrivateACL replaces only the DACL with the exact protected
// current-user private contract. It never changes owner, group, SACL or file
// contents. Durability and final-path verification belong to the caller.
func applyWinPrivateACL(f *os.File, directory bool, mode uint32, before p.MountMetadata) (p.MountMetadata, bool, error) {
	var empty p.MountMetadata
	expectedKind := "file"
	if directory {
		expectedKind = "directory"
	}
	if f == nil || (directory && mode != 0700) || (!directory && mode != 0600) ||
		before.Kind != expectedKind || before.NativeACLVersion == "" {
		return empty, false, errors.New("unsupported NTFS private ACL request")
	}
	current, links, err := winMeta(f)
	if err != nil {
		return empty, false, err
	}
	if current != before.Version() || (!directory && links != 1) {
		return empty, false, stale()
	}
	sid, err := privateAuthoritySID()
	if err != nil {
		return empty, false, err
	}
	ownerSD, err := windows.GetSecurityInfo(windows.Handle(f.Fd()), windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil || ownerSD == nil {
		return empty, false, errors.Join(err, errors.New("NTFS owner descriptor unavailable"))
	}
	owner, _, err := ownerSD.Owner()
	if err != nil || owner == nil || !owner.Equals(sid) {
		return empty, false, p.NewProtocolError(p.CodePermissionDenied, "NTFS private ACL change requires current-user ownership")
	}
	basic, err := winBasicInfo(f)
	if err != nil {
		return empty, false, err
	}
	nextAttributes := basic.Attributes
	if !directory && basic.Attributes&windows.FILE_ATTRIBUTE_READONLY != 0 {
		nextAttributes, err = readonlyAttributes(basic.Attributes, false)
		if err != nil {
			return empty, false, err
		}
	}
	if current.NativeACLModel == "private-protected" && current.Mode&0777 == mode && nextAttributes == basic.Attributes {
		attr, err := winMountAttributes(f, current)
		return attr, false, err
	}
	descriptor, err := winPrivateSecurityDescriptor(directory)
	if err != nil {
		return empty, false, err
	}
	acl, _, err := descriptor.DACL()
	if err != nil || acl == nil {
		return empty, false, errors.New("private NTFS DACL construction failed")
	}
	// SetSecurityInfo is the only mutating call in this helper. From this
	// point on any error is ambiguous and must not be retried automatically.
	err = windows.SetSecurityInfo(windows.Handle(f.Fd()), windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil)
	runtime.KeepAlive(descriptor)
	if err != nil {
		return empty, true, err
	}
	if nextAttributes != basic.Attributes {
		update := winBasic{Attributes: nextAttributes}
		if err = windows.SetFileInformationByHandle(windows.Handle(f.Fd()), windows.FileBasicInfo, (*byte)(unsafe.Pointer(&update)), uint32(unsafe.Sizeof(update))); err != nil {
			return empty, true, err
		}
	}
	fresh, freshLinks, err := winMeta(f)
	if err != nil || (!directory && freshLinks != 1) || fresh.Identity != current.Identity || fresh.Kind != current.Kind || fresh.Size != current.Size || fresh.ModifiedNS != current.ModifiedNS || fresh.NativeACLModel != "private-protected" || fresh.NativeACLVersion == "" || fresh.Mode&0777 != mode {
		return empty, true, errors.New("NTFS private ACL verification failed")
	}
	attr, err := winMountAttributes(f, fresh)
	return attr, true, err
}
