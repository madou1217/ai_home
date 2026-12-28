//go:build darwin || linux

package leasedtemp

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// The namespace is reserved for this version's leased, ephemeral stores.
// Never sweep older arbitrary directories or persistent chat attachments.
const liveLeaseName = ".lease"
const abandonedSessionAge = 24 * time.Hour

var attachmentSweep, geminiSweep, zcodeSweep sync.Once

func ownPrivateDirectory(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(stat.Uid) == os.Getuid() && info.IsDir() && info.Mode().Perm() == 0o700
}

func ownPrivateLease(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(stat.Uid) == os.Getuid() && info.Mode().IsRegular() && info.Mode().Perm() == 0o600
}

func create(scope Scope, prefix string) (string, *os.File, error) {
	namespace := scope.namespace()
	once := &attachmentSweep
	if scope == GeminiGateway {
		once = &geminiSweep
	} else if scope == ZCodeGateway {
		once = &zcodeSweep
	}
	once.Do(func() { pruneAbandonedSessions(os.TempDir(), namespace, time.Now()) })
	dir, err := os.MkdirTemp("", namespace+prefix)
	if err != nil {
		return "", nil, err
	}
	lease, err := os.OpenFile(filepath.Join(dir, liveLeaseName), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err == nil {
		err = unix.Flock(int(lease.Fd()), unix.LOCK_EX|unix.LOCK_NB)
	}
	if err != nil {
		if lease != nil {
			_ = lease.Close()
		}
		_ = os.RemoveAll(dir)
		return "", nil, err
	}
	return dir, lease, nil
}

func release(dir string, lease *os.File) error {
	// Hold the lease until the directory has been removed. A concurrent
	// sweeper can never claim a live session, even during normal shutdown.
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	if lease != nil {
		_ = lease.Close()
	}
	return nil
}

// Only the first explicit capture in each process attempts recovery. The
// conservative grace period avoids racing creation of a brand-new lease.
// A failed open, unknown owner, symlink, or busy lock is always preserved.
func pruneAbandonedSessions(root, namespace string, now time.Time) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), namespace) || !entry.IsDir() {
			continue
		}
		dir := filepath.Join(root, entry.Name())
		info, err := os.Lstat(dir)
		if err != nil || !ownPrivateDirectory(info) || now.Sub(info.ModTime()) < abandonedSessionAge {
			continue
		}
		pruneAbandonedSession(dir, info, now)
	}
}

func pruneAbandonedSession(dir string, original os.FileInfo, now time.Time) {
	path := filepath.Join(dir, liveLeaseName)
	fd, err := unix.Open(path, unix.O_RDWR|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return
	}
	lease := os.NewFile(uintptr(fd), path)
	defer lease.Close()
	info, err := lease.Stat()
	if err != nil || !ownPrivateLease(info) || now.Sub(info.ModTime()) < abandonedSessionAge {
		return
	}
	if err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return
	}
	// Recheck directory and lease identity after locking. Another collector
	// may already have finished, or the directory may have been replaced.
	current, err := os.Lstat(dir)
	if err != nil || !ownPrivateDirectory(current) || !os.SameFile(original, current) ||
		now.Sub(current.ModTime()) < abandonedSessionAge {
		return
	}
	currentLease, err := os.Lstat(path)
	if err != nil || !ownPrivateLease(currentLease) || !os.SameFile(info, currentLease) {
		return
	}
	// Removal is best-effort; never let a stale directory prevent a new paste.
	_ = os.RemoveAll(dir)
}
