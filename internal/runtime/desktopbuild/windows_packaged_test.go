package desktopbuild

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Test the distribution branch with no SDK, source tree or external commands.
// The synthetic PE header exercises format/architecture checks, not execution.
func TestPackagedWindowsHelper(t *testing.T) {
	for _, tc := range []struct {
		name, arch, wantErr string
		machine             uint16
		tamper, missing     bool
	}{
		{name: "x64", arch: "x64", machine: 0x8664},
		{name: "arm64", arch: "arm64", machine: 0xaa64},
		{name: "wrong-architecture", arch: "x64", machine: 0xaa64, wantErr: "windows_helper_arch_mismatch"},
		{name: "tampered", arch: "x64", machine: 0x8664, tamper: true, wantErr: "checksum mismatch"},
		{name: "missing", arch: "x64", machine: 0x8664, missing: true, wantErr: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, home := t.TempDir(), t.TempDir()
			rel := filepath.ToSlash(filepath.Join("bin", "native", "win32-"+tc.arch, "aih-translation.exe"))
			exe := filepath.Join(root, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(exe), 0700); err != nil {
				t.Fatal(err)
			}
			raw := make([]byte, 70)
			copy(raw, []byte("MZ"))
			binary.LittleEndian.PutUint32(raw[60:64], 64)
			copy(raw[64:], []byte("PE\x00\x00"))
			binary.LittleEndian.PutUint16(raw[68:70], tc.machine)
			sum := sha256.Sum256(raw)
			manifest, _ := json.Marshal(map[string]any{"go_core": map[string]any{"launcher": map[string]string{"binary": rel, "sha256": hex.EncodeToString(sum[:])}}})
			if err := os.WriteFile(filepath.Join(root, "BUILD_INFO.json"), manifest, 0600); err != nil {
				t.Fatal(err)
			}
			if tc.tamper {
				raw[12] = 1
			}
			if !tc.missing {
				if err := os.WriteFile(exe, raw, 0700); err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv("PATH", t.TempDir())
			spec, err := Build(context.Background(), Options{AIHomeDir: home, RepoRoot: root, Platform: "win32", Arch: tc.arch})
			if tc.missing || tc.wantErr != "" {
				if err == nil || (tc.wantErr != "" && !strings.Contains(err.Error(), tc.wantErr)) {
					t.Fatalf("expected failure %q: %v", tc.wantErr, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			expected, err := filepath.EvalSymlinks(exe)
			if err != nil {
				t.Fatal(err)
			}
			if spec.File != expected {
				t.Fatalf("expected prebuilt helper %q, got %q", exe, spec.File)
			}
		})
	}
}
