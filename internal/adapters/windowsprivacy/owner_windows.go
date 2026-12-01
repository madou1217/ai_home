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
// DACL. Accept that exact token default only for descendants, never as an
// allowed DACL principal. Callers must separately validate the entire ACL
// and the protected user-owned root.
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
