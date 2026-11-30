//go:build darwin || linux

package remotefs

import (
	"errors"
	"os"
	"runtime"

	"golang.org/x/sys/unix"
)

func rootBindingName() string {
	if runtime.GOOS == "darwin" {
		return "com.aih.remotefs.authority"
	}
	return "user.aih.remotefs.authority"
}
func readRootBinding(root *os.File) (string, error) {
	if root == nil {
		return "", ErrAuthorityBinding
	}
	buf := make([]byte, 256)
	n, err := unix.Fgetxattr(int(root.Fd()), rootBindingName(), buf)
	if bindingAbsent(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	s := string(buf[:n])
	if !validBinding(s) {
		return "", ErrAuthorityBinding
	}
	return s, nil
}
func installRootBinding(root *os.File, s string) error {
	if root == nil || !validBinding(s) {
		return ErrAuthorityBinding
	}
	if err := unix.Fsetxattr(int(root.Fd()), rootBindingName(), []byte(s), unix.XATTR_CREATE); err != nil {
		return err
	}
	if err := root.Sync(); err != nil {
		return err
	}
	actual, err := readRootBinding(root)
	if err != nil || actual != s {
		return ErrAuthorityBinding
	}
	return nil
}
func syncBindingState(state, db string) error {
	for _, name := range []string{db, state} {
		f, err := os.Open(name)
		if err != nil {
			return err
		}
		if err = errors.Join(f.Sync(), f.Close()); err != nil {
			return err
		}
	}
	return nil
}

func unixBindingIdentity(name string, dir bool) (string, error) {
	i, err := os.Lstat(name)
	if err != nil {
		return "", err
	}
	if i.Mode().Perm()&0077 != 0 || (dir && !i.IsDir()) || (!dir && !i.Mode().IsRegular()) {
		return "", ErrAuthorityBinding
	}
	id := fileIdentity(i)
	if id == "" {
		return "", ErrAuthorityBinding
	}
	return id, nil
}
