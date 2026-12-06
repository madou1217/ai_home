//go:build darwin

package remotefs

import (
	"bytes"
	"errors"
	"fmt"

	"golang.org/x/sys/unix"
)

// Darwin must operate directly on a writable local APFS or HFS+ volume.
// Network, FUSE, exFAT, and removable/foreign mounts cannot inherit local
// atomic exchange, journal durability, or authority lease guarantees.
type writeMountGuard struct {
	root, state string
	fsid        unix.Fsid
	filesystem  string
	mountPoint  string
}

func darwinStatfsString(raw []byte) string {
	if i := bytes.IndexByte(raw, 0); i >= 0 {
		raw = raw[:i]
	}
	return string(raw)
}

func darwinLocalNativeFilesystem(kind string) bool {
	switch kind {
	case "apfs", "hfs":
		return true
	default:
		return false
	}
}

func newWriteMountGuard(root, state string) (writeMountGuard, error) {
	var g writeMountGuard
	var rfs, sfs unix.Statfs_t
	if err := unix.Statfs(root, &rfs); err != nil {
		return g, err
	}
	if err := unix.Statfs(state, &sfs); err != nil {
		return g, err
	}
	rKind := darwinStatfsString(rfs.Fstypename[:])
	sKind := darwinStatfsString(sfs.Fstypename[:])
	if rfs.Flags&unix.MNT_LOCAL == 0 || sfs.Flags&unix.MNT_LOCAL == 0 {
		return g, fmt.Errorf("%w: non-local macOS mount %q", ErrUnsupportedWritableStorage, rKind)
	}
	if rfs.Flags&unix.MNT_RDONLY != 0 || sfs.Flags&unix.MNT_RDONLY != 0 {
		return g, fmt.Errorf("%w: read-only macOS volume %q", ErrUnsupportedWritableStorage, rKind)
	}
	if !darwinLocalNativeFilesystem(rKind) || !darwinLocalNativeFilesystem(sKind) {
		return g, fmt.Errorf("%w: filesystem %q; macOS native writable authority requires local APFS or HFS+", ErrUnsupportedWritableStorage, rKind)
	}
	rMount := darwinStatfsString(rfs.Mntonname[:])
	sMount := darwinStatfsString(sfs.Mntonname[:])
	if rfs.Fsid == (unix.Fsid{}) || rfs.Fsid != sfs.Fsid || rKind != sKind || rMount == "" || rMount != sMount {
		return g, errors.New("native authority and journal must share one local macOS volume")
	}
	g = writeMountGuard{
		root:       root,
		state:      state,
		fsid:       rfs.Fsid,
		filesystem: rKind,
		mountPoint: rMount,
	}
	if !g.valid() {
		return writeMountGuard{}, errors.New("native macOS volume changed during admission")
	}
	return g, nil
}

func (g writeMountGuard) valid() bool {
	if g.root == "" || g.state == "" || g.filesystem == "" || g.mountPoint == "" || g.fsid == (unix.Fsid{}) {
		return false
	}
	var rfs, sfs unix.Statfs_t
	if err := unix.Statfs(g.root, &rfs); err != nil {
		return false
	}
	if err := unix.Statfs(g.state, &sfs); err != nil {
		return false
	}
	return rfs.Flags&unix.MNT_LOCAL != 0 && sfs.Flags&unix.MNT_LOCAL != 0 &&
		rfs.Flags&unix.MNT_RDONLY == 0 && sfs.Flags&unix.MNT_RDONLY == 0 &&
		rfs.Fsid == g.fsid && sfs.Fsid == g.fsid &&
		darwinStatfsString(rfs.Fstypename[:]) == g.filesystem &&
		darwinStatfsString(sfs.Fstypename[:]) == g.filesystem &&
		darwinStatfsString(rfs.Mntonname[:]) == g.mountPoint &&
		darwinStatfsString(sfs.Mntonname[:]) == g.mountPoint
}

func (writeMountGuard) features() []string { return nil }
