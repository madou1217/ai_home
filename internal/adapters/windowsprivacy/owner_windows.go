//go:build windows

package windowsprivacy

import (
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

// OwnerMatches keeps roots bound to the current user. On elevated Windows
// tokens, newly created descendants (including SQLite sidecars) can default
// to the built-in Administrators owner even under a user-only inherited
// DACL. When the same administrator user later runs under a UAC-limited
// split token (e.g. a Limited Scheduled Task), those descendants still carry
// the built-in Administrators owner under the user-only DACL. Accept that
// exact owner only for descendants belonging to an administrator account
// (either elevated with Administrators as TokenOwner, or UAC-limited split
// token carrying Administrators in TokenGroups), never for standard non-admin
// accounts and never as an allowed DACL principal. Callers must separately
// validate the entire ACL and the protected user-owned root.
func OwnerMatches(user, owner *windows.SID, descendant bool) bool {
	if user == nil || owner == nil {
		return false
	}
	if owner.Equals(user) {
		return true
	}
	if !descendant || owner.String() != "S-1-5-32-544" {
		return false
	}
	token := windows.GetCurrentProcessToken()
	if tokenOwnerEquals(token, owner) {
		return true
	}
	return tokenIsLimitedAdminSplit(token, owner)
}

func tokenOwnerEquals(token windows.Token, owner *windows.SID) bool {
	var n uint32
	err := windows.GetTokenInformation(token, windows.TokenOwner, nil, 0, &n)
	if err != windows.ERROR_INSUFFICIENT_BUFFER || n < uint32(unsafe.Sizeof(uintptr(0))) || n > 65536 {
		return false
	}
	b := make([]byte, n)
	if err := windows.GetTokenInformation(token, windows.TokenOwner, &b[0], uint32(len(b)), &n); err != nil {
		return false
	}
	defaultOwner := *(**windows.SID)(unsafe.Pointer(&b[0]))
	ok := defaultOwner != nil && defaultOwner.Equals(owner)
	runtime.KeepAlive(b)
	return ok
}

// tokenElevationTypeLimited matches Win32 TOKEN_ELEVATION_TYPE::TokenElevationTypeLimited.
const tokenElevationTypeLimited uint32 = 3

func tokenIsLimitedAdminSplit(token windows.Token, adminSID *windows.SID) bool {
	var elevType uint32
	var outLen uint32
	if err := windows.GetTokenInformation(
		token,
		windows.TokenElevationType,
		(*byte)(unsafe.Pointer(&elevType)),
		uint32(unsafe.Sizeof(elevType)),
		&outLen,
	); err != nil || elevType != tokenElevationTypeLimited {
		return false
	}
	groups, err := token.GetTokenGroups()
	if err != nil || groups == nil {
		return false
	}
	for _, g := range groups.AllGroups() {
		if g.Sid != nil && g.Sid.Equals(adminSID) {
			return true
		}
	}
	return false
}
