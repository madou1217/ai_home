//go:build darwin

package remotefs

import (
	"bytes"
	"errors"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

func InspectNativeStorage(root, state string) (NativeStorageProfile, error) {
	r, err := os.Stat(root)
	if err != nil {
		return NativeStorageProfile{}, err
	}
	s, err := os.Stat(state)
	if err != nil {
		return NativeStorageProfile{}, err
	}
	rs, rok := r.Sys().(*syscall.Stat_t)
	ss, sok := s.Sys().(*syscall.Stat_t)
	if !r.IsDir() || !s.IsDir() || !rok || !sok || rs.Dev != ss.Dev {
		return NativeStorageProfile{}, errors.New("authority and journal must share the same volume")
	}
	var st unix.Statfs_t
	if err = unix.Statfs(root, &st); err != nil {
		return NativeStorageProfile{}, err
	}
	return NativeStorageProfile{Runtime: "darwin", Backend: "native-unix", Filesystem: string(bytes.TrimRight(st.Fstypename[:], "\x00"))}, nil
}
