//go:build linux

package launcherd

import (
	"bufio"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/desktopversion"
)

func launcherReleaseIdentity() desktopversion.Identity {
	roots := []string{}
	if root := strings.TrimSpace(os.Getenv("AIH_PACKAGE_ROOT")); root != "" {
		roots = append(roots, root)
	}
	if exe, e := os.Executable(); e == nil {
		dir := filepath.Dir(exe)
		for i := 0; i < 6; i++ {
			roots = append(roots, dir)
			next := filepath.Dir(dir)
			if next == dir {
				break
			}
			dir = next
		}
	}
	return desktopversion.IdentityFromRoots(roots...)
}

func exchangeUpgrade(ctx context.Context, path, cmd string) (string, error) {
	c, e := (&net.Dialer{Timeout: socketDialTimeout}).DialContext(ctx, "unix", path)
	if e != nil {
		return "", e
	}
	defer c.Close()
	deadline := time.Now().Add(socketDialTimeout)
	if t, ok := ctx.Deadline(); ok && t.Before(deadline) {
		deadline = t
	}
	_ = c.SetDeadline(deadline)
	if _, e = io.WriteString(c, cmd+"\n"); e != nil {
		return "", e
	}
	r := bufio.NewReaderSize(c, 4096)
	line, e := r.ReadSlice('\n')
	if e != nil {
		return "", e
	}
	return strings.TrimSuffix(string(line), "\n"), nil
}
func activeRelease(ctx context.Context, path string) (uint64, bool) {
	reply, e := exchangeUpgrade(ctx, path, "version")
	if e != nil || !strings.HasPrefix(reply, "version\t") {
		return 0, false
	}
	n, e := strconv.ParseUint(strings.TrimPrefix(reply, "version\t"), 10, 64)
	return n, e == nil
}
func activeKey(ctx context.Context, path string) (string, bool) {
	reply, e := exchangeUpgrade(ctx, path, "version-key")
	if e != nil || !strings.HasPrefix(reply, "version-key\t") {
		return "", false
	}
	return strings.TrimPrefix(reply, "version-key\t"), true
}

func matchesActive(ctx context.Context, path string, id desktopversion.Identity) bool {
	reply, err := exchangeUpgrade(ctx, path, "ready-key")
	return err == nil && reply == "ready-key\t"+id.Key
}

func handoffCommand(ctx context.Context, path string, id desktopversion.Identity) string {
	if id.Key == "" {
		return ""
	}
	if key, ok := activeKey(ctx, path); ok {
		if key != "" && id.Key > key {
			return "handoff-key\t" + id.Key
		}
		return ""
	}
	if n, ok := activeRelease(ctx, path); ok && n > 0 && id.Legacy > n {
		return "handoff\t" + strconv.FormatUint(id.Legacy, 10)
	}
	return ""
}

func newerThanActive(ctx context.Context, path string, id desktopversion.Identity) bool {
	return handoffCommand(ctx, path, id) != ""
}

// Serialize contenders until the successor owns the native socket. The GTK
// process retains its independent lifetime lock; never kill a PID from disk.
func upgradeGate(ctx context.Context, path string) (func(), error) {
	if e := os.MkdirAll(filepath.Dir(path), 0700); e != nil {
		return nil, e
	}
	fd, e := syscall.Open(path+".upgrade.lock", syscall.O_CREAT|syscall.O_RDWR|syscall.O_CLOEXEC|syscall.O_NOFOLLOW, 0600)
	if e != nil {
		return nil, e
	}
	var st syscall.Stat_t
	if e = syscall.Fstat(fd, &st); e != nil || st.Uid != uint32(os.Getuid()) || st.Mode&syscall.S_IFMT != syscall.S_IFREG || st.Mode&0077 != 0 {
		syscall.Close(fd)
		return nil, errors.New("launcher upgrade gate is not private")
	}
	for {
		e = syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB)
		if e == nil {
			return func() { _ = syscall.Flock(fd, syscall.LOCK_UN); _ = syscall.Close(fd) }, nil
		}
		if e != syscall.EWOULDBLOCK && e != syscall.EAGAIN {
			syscall.Close(fd)
			return nil, e
		}
		select {
		case <-ctx.Done():
			syscall.Close(fd)
			return nil, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}
func waitNativeUnlock(ctx context.Context, path string) error {
	fd, e := syscall.Open(path+".lock", syscall.O_RDWR|syscall.O_CLOEXEC|syscall.O_NOFOLLOW, 0)
	if e != nil {
		return e
	}
	defer syscall.Close(fd)
	for {
		e = syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB)
		if e == nil {
			_ = syscall.Flock(fd, syscall.LOCK_UN)
			return nil
		}
		if e != syscall.EWOULDBLOCK && e != syscall.EAGAIN {
			return e
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(35 * time.Millisecond):
		}
	}
}

// restore is an in-memory base64 query, present even for a visible empty query.
// The candidate must already have validated its native executable and assets.
func prepareUpgrade(ctx context.Context, path string, id desktopversion.Identity) (restore *string, release func(), upgraded bool, err error) {
	bounded, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	release, err = upgradeGate(bounded, path)
	if err != nil {
		return nil, nil, false, err
	}
	ok := false
	unlock := release
	defer func() {
		if !ok {
			unlock()
		}
	}()
	if ProbeSocket(bounded, path) {
		upgraded = true
		command := handoffCommand(bounded, path, id)
		if command == "" {
			return nil, nil, false, ErrAlreadyRunning
		}
		reply, e := exchangeUpgrade(bounded, path, command)
		if e != nil {
			return nil, nil, false, fmt.Errorf("launcher handoff: %w", e)
		}
		parts := strings.SplitN(reply, "\t", 3)
		if len(parts) != 3 || parts[0] != "handoff" || (parts[1] != "0" && parts[1] != "1") {
			return nil, nil, false, fmt.Errorf("launcher handoff refused")
		}
		if parts[1] == "1" {
			raw, e := base64.StdEncoding.DecodeString(parts[2])
			if e != nil || len(raw) > 2048 {
				return nil, nil, false, errors.New("invalid handoff query")
			}
			v := parts[2]
			restore = &v
		}
		if e := waitNativeUnlock(bounded, path); e != nil {
			return nil, nil, false, e
		}
	}
	ok = true
	return restore, release, upgraded, nil
}
