//go:build windows

package networkidentity

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

// Windows cannot unlink an ordinary open file. Set DELETE_ON_CLOSE at
// exclusive creation, before writing any plaintext; deny all other opens
// while the handle is live. Validate the actual inherited ACL on this handle.
func createPrivateSpool(root string) (*os.File, error) {
	for i := 0; i < 8; i++ {
		var nonce [16]byte
		if _, err := rand.Read(nonce[:]); err != nil {
			return nil, err
		}
		path := filepath.Join(root, "bulk-spool-"+hex.EncodeToString(nonce[:])+".tmp")
		name, err := windows.UTF16PtrFromString(path)
		if err != nil {
			return nil, err
		}
		h, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE|windows.DELETE, 0, nil, windows.CREATE_NEW, windows.FILE_ATTRIBUTE_TEMPORARY|windows.FILE_FLAG_DELETE_ON_CLOSE|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
		if errors.Is(err, windows.ERROR_FILE_EXISTS) || errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if err := validateHandle(h, false); err != nil {
			windows.CloseHandle(h)
			return nil, err
		}
		f := os.NewFile(uintptr(h), path)
		if f == nil {
			windows.CloseHandle(h)
			return nil, errors.New("cannot wrap private spool handle")
		}
		return f, nil
	}
	return nil, errors.New("private spool name collision")
}
