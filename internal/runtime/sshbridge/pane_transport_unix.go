//go:build darwin || linux

package sshbridge

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const paneSocketGrace = 24 * time.Hour

func paneSocketPath(id string) (string, error) {
	if !endpointIDPattern.MatchString(id) {
		return "", ErrPaneUnavailable
	}
	// The short, per-UID namespace also works on macOS's 104-byte sun_path.
	root := filepath.Join("/tmp", fmt.Sprintf("aih-clip-%d", os.Getuid()))
	if err := os.Mkdir(root, 0700); err != nil && !os.IsExist(err) {
		return "", err
	}
	info, err := os.Lstat(root)
	if err != nil {
		return "", err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || int(stat.Uid) != os.Getuid() || !info.IsDir() || info.Mode().Perm() != 0700 {
		return "", ErrPaneUnavailable
	}
	return filepath.Join(root, id+".sock"), nil
}

// Serialize socket creation and maintenance in the private per-user directory.
// Never remove the requested endpoint to force a bind; endpoint IDs are unique.
func listenPaneEndpoint(id string) (net.Listener, error) {
	path, err := paneSocketPath(id)
	if err != nil {
		return nil, err
	}
	root := filepath.Dir(path)
	fd, err := unix.Open(filepath.Join(root, ".maintenance.lock"), unix.O_CREAT|unix.O_RDWR|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0600)
	if err != nil {
		return nil, err
	}
	lock := os.NewFile(uintptr(fd), "pane-maintenance")
	defer lock.Close()
	info, err := lock.Stat()
	if err != nil || !ownedPaneFile(info, 0) {
		return nil, ErrPaneUnavailable
	}
	if err := unix.Flock(fd, unix.LOCK_EX); err != nil {
		return nil, err
	}
	defer unix.Flock(fd, unix.LOCK_UN)
	prunePaneSockets(root, path, time.Now())
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0600); err != nil {
		_ = l.Close()
		return nil, err
	}
	return l, nil
}

func ownedPaneFile(info os.FileInfo, kind os.FileMode) bool {
	if info == nil {
		return false
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(stat.Uid) == os.Getuid() && info.Mode().Type() == kind && info.Mode().Perm() == 0600
}

// Only an old, owned socket with a definitive connection-refused response
// is eligible. A timeout, permission error, successful connection or changed
// inode is never interpreted as proof of abandonment.
func prunePaneSockets(root, requested string, now time.Time) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".sock") ||
			!endpointIDPattern.MatchString(strings.TrimSuffix(entry.Name(), ".sock")) {
			continue
		}
		path := filepath.Join(root, entry.Name())
		if path == requested {
			continue
		}
		before, err := os.Lstat(path)
		if err != nil || !ownedPaneFile(before, os.ModeSocket) || now.Sub(before.ModTime()) < paneSocketGrace {
			continue
		}
		conn, err := net.DialTimeout("unix", path, 100*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			continue
		}
		if !errors.Is(err, syscall.ECONNREFUSED) {
			continue
		}
		after, err := os.Lstat(path)
		if err != nil || !ownedPaneFile(after, os.ModeSocket) || !os.SameFile(before, after) || now.Sub(after.ModTime()) < paneSocketGrace {
			continue
		}
		_ = os.Remove(path)
	}
}

func dialPaneEndpoint(ctx context.Context, id string) (net.Conn, error) {
	path, err := paneSocketPath(id)
	if err != nil {
		return nil, err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || int(stat.Uid) != os.Getuid() || info.Mode()&os.ModeSocket == 0 || info.Mode().Perm() != 0600 {
		return nil, ErrPaneUnavailable
	}
	return (&net.Dialer{}).DialContext(ctx, "unix", path)
}
