//go:build linux

package remotefs

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	p "github.com/madou1217/ai_home/internal/remoteconnector"
	"golang.org/x/sys/unix"
)

// Linux and WSL2 must operate directly on a local, native filesystem.
// DrvFS/9P and other cross-OS/remote mounts cannot inherit POSIX writer
// ownership, journal durability or namespace exchange guarantees.
type writeMountGuard struct {
	root, state string
	mountID     uint64
	filesystem  string
	wsl2        bool
}

type linuxMountEntry struct {
	id                                    uint64
	point, filesystem, device, sourceRoot string
	mountMode                             string
	superblockWritable                    bool
}

// mountinfo reports per-mount flags separately from superblock flags. An
// absent or conflicting access mode is insufficient evidence for either.
func mountAccessMode(options string) string {
	mode := ""
	for opt := range strings.SplitSeq(options, ",") {
		if opt == "rw" || opt == "ro" {
			if mode != "" {
				return ""
			}
			mode = opt
		}
	}
	return mode
}

func decodeMountPoint(s string) (string, error) {
	// /proc/self/mountinfo uses octal escapes, not URL or shell escaping.
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' {
			b.WriteByte(s[i])
			continue
		}
		if i+3 >= len(s) {
			return "", errors.New("invalid mount point escape")
		}
		escape := s[i+1 : i+4]
		switch escape {
		case "040":
			b.WriteByte(' ')
		case "011":
			b.WriteByte('\t')
		case "012":
			b.WriteByte('\n')
		case "134":
			b.WriteByte('\\')
		default:
			return "", errors.New("unsupported mount point escape")
		}
		i += 3
	}
	return b.String(), nil
}

func readLinuxMountEntries(r io.Reader) ([]linuxMountEntry, error) {
	const maxEntries = 65536
	s := bufio.NewScanner(r)
	s.Buffer(make([]byte, 4096), 1<<20)
	var out []linuxMountEntry
	for s.Scan() {
		if len(out) >= maxEntries {
			return nil, errors.New("mount table exceeds authority limit")
		}
		fields := strings.Fields(s.Text())
		if len(fields) < 10 {
			return nil, errors.New("invalid mountinfo entry")
		}
		sep := -1
		for i := 6; i < len(fields); i++ {
			if fields[i] == "-" {
				sep = i
				break
			}
		}
		if sep < 0 || sep+3 >= len(fields) {
			return nil, errors.New("invalid mountinfo filesystem")
		}
		id, err := strconv.ParseUint(fields[0], 10, 64)
		if err != nil || id == 0 {
			return nil, errors.New("invalid mount ID")
		}
		point, err := decodeMountPoint(fields[4])
		if err != nil || !filepath.IsAbs(point) {
			return nil, errors.New("invalid mount point")
		}
		sourceRoot, err := decodeMountPoint(fields[3])
		// Most filesystems expose an absolute path as the mount root, but
		// pseudo filesystems such as nsfs legitimately expose opaque roots
		// (for example, net:[4026532614]). Keep those entries so unrelated
		// namespaces do not poison the whole mount table; verifyEntries
		// rejects opaque roots whenever they could alias the selected device.
		if err != nil || sourceRoot == "" || !strings.Contains(fields[2], ":") {
			return nil, errors.New("invalid mount source root/device")
		}
		out = append(out, linuxMountEntry{
			id: id, point: filepath.Clean(point), filesystem: fields[sep+1],
			device: fields[2], sourceRoot: filepath.Clean(sourceRoot),
			mountMode: mountAccessMode(fields[5]), superblockWritable: mountAccessMode(fields[sep+3]) == "rw",
		})
	}
	if err := s.Err(); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, errors.New("empty mount table")
	}
	return out, nil
}

func linuxMountID(name string) (uint64, error) {
	var st unix.Statx_t
	if err := unix.Statx(unix.AT_FDCWD, name, unix.AT_SYMLINK_NOFOLLOW, unix.STATX_MNT_ID, &st); err != nil {
		return 0, err
	}
	if st.Mask&unix.STATX_MNT_ID == 0 || st.Mnt_id == 0 {
		return 0, errors.New("kernel mount identity unavailable")
	}
	return st.Mnt_id, nil
}

func localNativeFilesystem(kind string, magic int64) bool {
	switch kind {
	case "ext4":
		return magic == int64(unix.EXT4_SUPER_MAGIC)
	case "xfs":
		return magic == int64(unix.XFS_SUPER_MAGIC)
	case "btrfs":
		return uint32(magic) == uint32(unix.BTRFS_SUPER_MAGIC)
	default:
		return false
	}
}

func isAtOrBelow(root, name string) bool {
	return root == name || strings.HasPrefix(name, strings.TrimSuffix(root, string(os.PathSeparator))+string(os.PathSeparator))
}

const wslgDistroMount = "/mnt/wslg/distro"

// WSLg projects the entire Debian/WSL2 root volume read-only. This view
// cannot host a second native writer. Only admit it outside both trees and
// when mountinfo identifies the original writable ext4 root unambiguously.
func (g writeMountGuard) readOnlyWSLgProjection(root, projection linuxMountEntry) bool {
	return g.wsl2 && root.point == "/" && root.sourceRoot == "/" && root.filesystem == "ext4" &&
		projection.point == wslgDistroMount && projection.sourceRoot == root.sourceRoot &&
		projection.device == root.device && projection.filesystem == root.filesystem &&
		projection.mountMode == "ro" && projection.superblockWritable &&
		!isAtOrBelow(projection.point, g.root) && !isAtOrBelow(projection.point, g.state)
}

func (g writeMountGuard) verifyEntries(entries []linuxMountEntry) error {
	var selected *linuxMountEntry
	var wslgMounts int
	for i := range entries {
		e := &entries[i]
		if e.point == wslgDistroMount {
			wslgMounts++
		}
		if e.id == g.mountID {
			if selected != nil || e.filesystem != g.filesystem || !isAtOrBelow(e.point, g.root) || !isAtOrBelow(e.point, g.state) {
				return errors.New("native authority mount changed")
			}
			selected = e
		}
	}
	if selected == nil {
		return errors.New("native authority mount disappeared")
	}
	if selected.mountMode != "rw" || !selected.superblockWritable {
		return errors.New("native authority and journal require a writable filesystem mount")
	}
	if !filepath.IsAbs(selected.sourceRoot) {
		return errors.New("native authority mount has a non-absolute source root")
	}
	rrel, err := filepath.Rel(selected.point, g.root)
	if err != nil {
		return err
	}
	srel, err := filepath.Rel(selected.point, g.state)
	if err != nil {
		return err
	}
	backingRoot := filepath.Join(selected.sourceRoot, rrel)
	backingState := filepath.Join(selected.sourceRoot, srel)
	overlap := func(a, b string) bool { return isAtOrBelow(a, b) || isAtOrBelow(b, a) }
	for _, e := range entries {
		if e.id == g.mountID {
			continue
		}
		if isAtOrBelow(g.root, e.point) || isAtOrBelow(g.state, e.point) {
			return errors.New("nested, bind or stacked mount in native authority/state tree")
		}
		// An alias outside the exported tree can otherwise bypass a
		// hierarchical lock chain. Check overlapping roots on the same
		// underlying device in the current mount namespace.
		if e.device == selected.device {
			if !filepath.IsAbs(e.sourceRoot) {
				return errors.New("same-device mount alias has a non-absolute source root")
			}
			if overlap(e.sourceRoot, backingRoot) || overlap(e.sourceRoot, backingState) {
				if wslgMounts == 1 && g.readOnlyWSLgProjection(*selected, e) {
					continue
				}
				return errors.New("overlapping native filesystem mount alias in authority/state scope")
			}
		}
	}
	return nil
}

func linuxMountEntries() ([]linuxMountEntry, error) {
	f, err := os.Open("/proc/self/mountinfo")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return readLinuxMountEntries(f)
}

func newWriteMountGuard(root, state string) (writeMountGuard, error) {
	var g writeMountGuard
	rootID, err := linuxMountID(root)
	if err != nil {
		return g, fmt.Errorf("native authority mount identity: %w", err)
	}
	stateID, err := linuxMountID(state)
	if err != nil {
		return g, err
	}
	if rootID != stateID {
		return g, errors.New("native authority and journal must share one filesystem mount")
	}
	entries, err := linuxMountEntries()
	if err != nil {
		return g, err
	}
	var kind string
	for _, e := range entries {
		if e.id == rootID {
			kind = e.filesystem
			break
		}
	}
	var rfs, sfs unix.Statfs_t
	if err = unix.Statfs(root, &rfs); err != nil {
		return g, err
	}
	if err = unix.Statfs(state, &sfs); err != nil {
		return g, err
	}
	if !localNativeFilesystem(kind, int64(rfs.Type)) || !localNativeFilesystem(kind, int64(sfs.Type)) {
		return g, fmt.Errorf("%w: filesystem %q; use the native Windows connector for DrvFS/9P/NTFS or an ext4/xfs/btrfs Linux workspace", ErrUnsupportedWritableStorage, kind)
	}
	kernel, err := os.ReadFile("/proc/sys/kernel/osrelease")
	if err != nil {
		return g, err
	}
	release := strings.ToLower(string(kernel))
	isMicrosoft := strings.Contains(release, "microsoft")
	wsl2 := strings.Contains(release, "wsl2") || strings.Contains(release, "microsoft-standard")
	if isMicrosoft && !wsl2 {
		return g, fmt.Errorf("%w: WSL1/unknown Microsoft kernel; use WSL2 native storage or Windows connector", ErrUnsupportedWritableStorage)
	}
	g = writeMountGuard{root: root, state: state, mountID: rootID, filesystem: kind, wsl2: wsl2}
	if err = g.verifyEntries(entries); err != nil {
		return writeMountGuard{}, err
	}
	if !g.valid() {
		return writeMountGuard{}, errors.New("native authority mount changed during admission")
	}
	return g, nil
}

func (g writeMountGuard) valid() bool {
	if g.mountID == 0 {
		return false
	}
	root, err := linuxMountID(g.root)
	if err != nil || root != g.mountID {
		return false
	}
	state, err := linuxMountID(g.state)
	if err != nil || state != g.mountID {
		return false
	}
	entries, err := linuxMountEntries()
	return err == nil && g.verifyEntries(entries) == nil
}

func (g writeMountGuard) features() []string {
	features := []string{p.WriteFeatureNativeLinuxFS}
	if g.wsl2 {
		features = append(features, p.WriteFeatureWSL2Native)
	}
	return features
}
