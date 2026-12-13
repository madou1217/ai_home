package sessioninventory

import "golang.org/x/sys/unix"

// Darwin reports flock conflicts through F_GETLK, with a pid of -1. This
// read-only negative filter avoids a system-wide lsof for each stale file.
// Never use it to authorize taking over a session or to identify an owner.
func sessionLockUnused(path string) bool {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return false
	}
	defer unix.Close(fd)
	lock := unix.Flock_t{Type: unix.F_WRLCK}
	return unix.FcntlFlock(uintptr(fd), unix.F_GETLK, &lock) == nil && lock.Type == unix.F_UNLCK
}
