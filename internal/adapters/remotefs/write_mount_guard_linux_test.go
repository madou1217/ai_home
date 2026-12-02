//go:build linux

package remotefs

import (
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func TestNativeLinuxFilesystemAllowlist(t *testing.T) {
	for _, c := range []struct {
		kind    string
		magic   int64
		allowed bool
	}{
		{"ext4", int64(unix.EXT4_SUPER_MAGIC), true},
		{"xfs", int64(unix.XFS_SUPER_MAGIC), true},
		{"btrfs", int64(unix.BTRFS_SUPER_MAGIC), true},
		{"9p", int64(unix.V9FS_MAGIC), false},
		{"drvfs", int64(unix.V9FS_MAGIC), false},
		{"ext4", int64(unix.V9FS_MAGIC), false},
		{"fuse", int64(unix.FUSE_SUPER_MAGIC), false},
		{"overlay", int64(unix.OVERLAYFS_SUPER_MAGIC), false},
	} {
		if got := localNativeFilesystem(c.kind, c.magic); got != c.allowed {
			t.Fatalf("%s magic=%x: %v", c.kind, c.magic, got)
		}
	}
}

func TestNativeMountTableScope(t *testing.T) {
	base := "25 1 8:1 / / rw - ext4 /dev/sda rw\n"
	g := writeMountGuard{root: "/home/user/project", state: "/home/user/state", mountID: 25, filesystem: "ext4"}
	for _, c := range []struct {
		name, extra string
		allowed     bool
	}{
		{"native", "", true},
		{"unrelated-drvfs", "26 25 0:43 / /mnt/c rw - 9p C: rw\n", true},
		{"unrelated-nsfs-opaque-root", "26 25 0:5 net:[4026532614] /run/docker/netns/feddec498f9e rw shared:470 - nsfs nsfs rw\n", true},
		{"same-device-opaque-root", "26 25 8:1 net:[4026532614] /other rw - ext4 /dev/sda rw\n", false},
		{"nested-drvfs", "26 25 0:43 / /home/user/project/vendor rw - 9p C: rw\n", false},
		{"state-mount", "26 25 0:44 / /home/user/state/db rw - tmpfs tmpfs rw\n", false},
		{"external-bind-alias", "26 25 8:1 /home/user/project /other rw - ext4 /dev/sda rw\n", false},
		{"external-bind-parent", "26 25 8:1 /home/user /other rw - ext4 /dev/sda rw\n", false},
		{"unrelated-bind", "26 25 8:1 /usr/share /other rw - ext4 /dev/sda rw\n", true},
		{"similar-prefix", "26 25 0:44 / /home/user/project-old rw - tmpfs tmpfs rw\n", true},
		{"escaped-nested-mount", "26 25 0:44 / /home/user/project/a\\040b rw - tmpfs tmpfs rw\n", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			entries, err := readLinuxMountEntries(strings.NewReader(base + c.extra))
			if err != nil {
				t.Fatal(err)
			}
			if got := g.verifyEntries(entries) == nil; got != c.allowed {
				t.Fatalf("allowed=%v want=%v", got, c.allowed)
			}
		})
	}
}

func TestOpaqueSelectedMountRootRejected(t *testing.T) {
	raw := "25 1 8:1 net:[4026532614] / rw - ext4 /dev/sda rw\n"
	entries, err := readLinuxMountEntries(strings.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	g := writeMountGuard{root: "/home/user/project", state: "/home/user/state", mountID: 25, filesystem: "ext4"}
	if err := g.verifyEntries(entries); err == nil {
		t.Fatal("opaque selected mount root accepted")
	}
}

func TestMalformedMountInfoRejected(t *testing.T) {
	for _, raw := range []string{"", "malformed\n", "25 1 8:1 / /bad\\999 rw - ext4 /dev/sda rw\n", "25 1 invalid / / rw - ext4 /dev/sda rw\n"} {
		if _, err := readLinuxMountEntries(strings.NewReader(raw)); err == nil {
			t.Fatalf("malformed input accepted: %q", raw)
		}
	}
}
