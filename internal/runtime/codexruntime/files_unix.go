//go:build !windows

package codexruntime

import (
	"errors"
	"os"
	"syscall"
)

func lockExclusive(file *os.File) error {
	return syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
}
func unlock(file *os.File)                    { _ = syscall.Flock(int(file.Fd()), syscall.LOCK_UN) }
func replaceFile(source, target string) error { return os.Rename(source, target) }

// Only the owner of a private staged generation may change the permissions
// of its single-link native executable. Never chmod an existing selection,
// a symlink target outside the staging root, or a hardlinked original.
func prepareNativeMode(prefix, rel string) error {
	info, err := os.Lstat(prefix)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return errors.New("Codex staging generation is not private")
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st.Uid != uint32(os.Getuid()) {
		return errors.New("Codex staging generation ownership mismatch")
	}
	root, err := os.OpenRoot(prefix)
	if err != nil {
		return err
	}
	defer root.Close()
	file, err := root.OpenFile(rel, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err = file.Stat()
	if err != nil {
		return err
	}
	if err = checkNativeMode(info, false); err != nil {
		return err
	}
	mode := info.Mode().Perm() &^ 0022
	if mode != info.Mode().Perm() {
		if err = file.Chmod(mode); err != nil {
			return err
		}
		if err = file.Sync(); err != nil {
			return err
		}
	}
	info, err = file.Stat()
	if err != nil {
		return err
	}
	return checkNativeMode(info, true)
}

func checkNativeMode(info os.FileInfo, hardened bool) error {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st.Uid != uint32(os.Getuid()) || st.Nlink != 1 || !info.Mode().IsRegular() ||
		info.Mode().Perm()&0111 == 0 || info.Mode()&(os.ModeSetuid|os.ModeSetgid) != 0 ||
		(hardened && info.Mode().Perm()&0022 != 0) {
		return errors.New("unsafe managed Codex candidate ownership or mode")
	}
	return nil
}
func validateNativeMode(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	return checkNativeMode(info, true)
}
