package autostart

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// Work against one open private directory, including before the identity
// store opens. Never follow the directory or marker as a symbolic link.
func setClipboardLaunchdDemand(path string, active bool) error {
	dir, err := unix.Open(filepath.Dir(path), unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if !active && errors.Is(err, unix.ENOENT) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("open clipboard launchd demand directory: %w", err)
	}
	defer unix.Close(dir)
	var stat unix.Stat_t
	if err := unix.Fstat(dir, &stat); err != nil {
		return err
	}
	if stat.Uid != uint32(os.Geteuid()) || stat.Mode&0077 != 0 {
		return errors.New("clipboard launchd demand requires a private owned directory")
	}
	name := filepath.Base(path)
	if active {
		fd, err := unix.Openat(dir, name, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
		if err != nil {
			return fmt.Errorf("create clipboard launchd demand: %w", err)
		}
		if err := unix.Close(fd); err != nil {
			return errors.Join(err, unix.Unlinkat(dir, name, 0))
		}
		return nil
	}
	err = unix.Fstatat(dir, name, &stat, unix.AT_SYMLINK_NOFOLLOW)
	if errors.Is(err, unix.ENOENT) {
		return nil
	}
	if err != nil {
		return err
	}
	if stat.Mode&unix.S_IFMT != unix.S_IFREG || stat.Mode&0177 != 0 ||
		stat.Uid != uint32(os.Geteuid()) || stat.Nlink != 1 || stat.Size != 0 {
		return errors.New("unexpected clipboard launchd demand file")
	}
	return unix.Unlinkat(dir, name, 0)
}
