//go:build windows

package remotefs

import (
	"errors"
	"strings"
)

func InspectNativeStorage(root, state string) (NativeStorageProfile, error) {
	r, err := openWinRoot(root)
	if err != nil {
		return NativeStorageProfile{}, err
	}
	defer r.close()
	s, err := openWinRoot(state)
	if err != nil {
		return NativeStorageProfile{}, err
	}
	defer s.close()
	if strings.SplitN(r.identity, ":", 2)[0] != strings.SplitN(s.identity, ":", 2)[0] {
		return NativeStorageProfile{}, errors.New("NTFS authority and journal must share one volume")
	}
	return NativeStorageProfile{Runtime: "windows", Backend: "native-windows", Filesystem: "ntfs"}, nil
}
