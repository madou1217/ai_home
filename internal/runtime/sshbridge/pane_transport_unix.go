//go:build darwin || linux

package sshbridge

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"syscall"
)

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
func listenPaneEndpoint(id string) (net.Listener, error) {
	path, err := paneSocketPath(id)
	if err != nil {
		return nil, err
	}
	// Never remove a preexisting endpoint: it may belong to a live provider.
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
