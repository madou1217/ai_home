//go:build linux

package remotefsmount

import (
	"context"
	"syscall"
	"testing"

	"github.com/hanwen/go-fuse/v2/fuse"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

func TestNativeACLCreatePolicy(t *testing.T) {
	for _, c := range []struct {
		dir   bool
		mode  uint32
		optIn bool
		want  bool
	}{
		{false, 0666, false, true},
		{false, 0644, false, false},
		{false, 0644, true, true},
		{false, 0664, true, true},
		{false, 0600, true, false},
		{false, 0640, true, false},
		{false, 0700, true, false},
		{true, 0777, false, true},
		{true, 0755, false, false},
		{true, 0755, true, true},
		{true, 0700, true, false},
		{true, 0750, true, false},
	} {
		v := volume{writeFeatures: map[string]bool{p.WriteFeatureNativeACL: true}, allowNativeACLInherit: c.optIn}
		mode, ok := v.createPermissionMode(c.dir, c.mode)
		if ok != c.want || (ok && mode != p.CreateInheritNativeACL) {
			t.Fatalf("dir=%v mode=%o optIn=%v => (%q,%v)", c.dir, c.mode, c.optIn, mode, ok)
		}
	}
	v := volume{writeFeatures: map[string]bool{p.WriteFeatureChmod: true}}
	if mode, ok := v.createPermissionMode(false, 0600); !ok || mode != "" {
		t.Fatal("POSIX private create unexpectedly denied")
	}
	v = volume{}
	if _, ok := v.createPermissionMode(false, 0666); ok {
		t.Fatal("unknown permission model accepted")
	}
}

func TestNativeACLInheritanceContext(t *testing.T) {
	parent := context.Background()
	child, cancel := context.WithCancel(WithNativeACLInheritance(parent))
	defer cancel()
	if nativeACLInheritanceAllowed(parent) || !nativeACLInheritanceAllowed(child) {
		t.Fatal("inheritance policy scope lost")
	}
}

func TestPrivateACLCreateIsDistinctFromInheritance(t *testing.T) {
	for _, optIn := range []bool{false, true} {
		v := volume{writeFeatures: map[string]bool{p.WriteFeaturePrivateACL: true, p.WriteFeatureNativeACL: true}, allowNativeACLInherit: optIn}
		for _, c := range []struct {
			directory bool
			mode      uint32
		}{{false, 0600}, {true, 0700}} {
			mode, ok := v.createPermissionMode(c.directory, c.mode)
			if !ok || mode != p.CreatePrivateNativeACL {
				t.Fatalf("private mode %o => %q %v", c.mode, mode, ok)
			}
		}
		for _, c := range []struct {
			directory bool
			mode      uint32
		}{{false, 0640}, {true, 0750}} {
			if _, ok := v.createPermissionMode(c.directory, c.mode); ok {
				t.Fatalf("unsupported ACL mode %o admitted", c.mode)
			}
		}
	}
}

func TestPrivateACLChangeSetattrNegotiation(t *testing.T) {
	features := map[string]bool{
		p.WriteFeaturePrivateACLChange: true,
		p.WriteFeaturePrivateACL:       true,
		p.WriteFeatureNativeACLVersion: true,
	}
	v := volume{writeFeatures: features}
	for _, mode := range []uint32{0600, 0700} {
		in := &fuse.SetAttrIn{SetAttrInCommon: fuse.SetAttrInCommon{Valid: fuse.FATTR_MODE, Mode: mode}}
		op, gotMode, size, times, err := v.setattrOperation(in, map[uint32]string{0600: "file", 0700: "directory"}[mode])
		if err != 0 || op != p.MutationPrivateACL || gotMode != mode || size != 0 || times != nil {
			t.Fatalf("mode=%o => op=%q mode=%o size=%d times=%v err=%v", mode, op, gotMode, size, times, err)
		}
	}
	delete(features, p.WriteFeatureNativeACLVersion)
	in := &fuse.SetAttrIn{SetAttrInCommon: fuse.SetAttrInCommon{Valid: fuse.FATTR_MODE, Mode: 0600}}
	if _, _, _, _, err := v.setattrOperation(in, "file"); err != syscall.ENOTSUP {
		t.Fatalf("private ACL change without version contract: %v", err)
	}
	v.writeFeatures = map[string]bool{p.WriteFeatureChmod: true}
	if op, _, _, _, err := v.setattrOperation(in, "file"); err != 0 || op != p.MutationChmod {
		t.Fatalf("native POSIX chmod was displaced: op=%q err=%v", op, err)
	}
	features[p.WriteFeatureNativeACLVersion] = true
	v.writeFeatures = features
	if _, _, _, _, err := v.setattrOperation(in, "directory"); err != syscall.ENOTSUP {
		t.Fatalf("file mode was accepted for a directory: %v", err)
	}
}
