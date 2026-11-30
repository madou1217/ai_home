package desktopbuild

import (
	"context"
	"debug/macho"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// VerifyMacDistribution validates the entire signed application and its
// responsibility-inheriting wrapper. No SDK or source tree is needed.
func VerifyMacDistribution(ctx context.Context, root, arch string) (app, wrapper string, err error) {
	raw, e := os.ReadFile(filepath.Join(root, "BUILD_INFO.json"))
	if e != nil {
		return "", "", e
	}
	var m struct {
		Target string
		GoCore struct {
			MacDesktop struct {
				Directory string
				Files     map[string]string
			} `json:"mac_desktop"`
		} `json:"go_core"`
	}
	rel := filepath.ToSlash(filepath.Join("bin", "native", "darwin-"+arch, "mac-desktop"))
	if json.Unmarshal(raw, &m) != nil || m.Target != "darwin-"+arch || m.GoCore.MacDesktop.Directory != rel || len(m.GoCore.MacDesktop.Files) == 0 {
		return "", "", fmt.Errorf("distribution macOS desktop helper missing")
	}
	dir := filepath.Join(root, filepath.FromSlash(rel))
	hashes := m.GoCore.MacDesktop.Files
	seen := 0
	e = filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("distribution desktop symbolic link refused")
		}
		if entry.IsDir() {
			return nil
		}
		if !entry.Type().IsRegular() {
			return fmt.Errorf("distribution desktop file type invalid")
		}
		r, e := filepath.Rel(dir, path)
		if e != nil {
			return e
		}
		r = filepath.ToSlash(r)
		sum, e := hashFile(path)
		if e != nil || hashes[r] != sum {
			return fmt.Errorf("distribution desktop checksum mismatch: %s", r)
		}
		seen++
		return nil
	})
	if e != nil || seen != len(hashes) {
		return "", "", fmt.Errorf("distribution desktop files incomplete: %v", e)
	}
	app = filepath.Join(dir, "AIH Translation.app")
	wrapper = filepath.Join(dir, "aih-inherit")
	executable := filepath.Join(app, "Contents", "MacOS", "aih-translation")
	required := []string{"AIH Translation.app/Contents/Info.plist", "AIH Translation.app/Contents/_CodeSignature/CodeResources", "AIH Translation.app/Contents/Resources/launcher-porcelain/index.html", "AIH Translation.app/Contents/Resources/launcher-porcelain/fonts/Inter.ttf", "AIH Translation.app/Contents/Resources/launcher-porcelain/fonts/NotoSansSC.ttf", "AIH Translation.app/Contents/Resources/lingua-quick/quick.html"}
	for _, r := range required {
		if hashes[r] == "" {
			return "", "", fmt.Errorf("distribution desktop resource missing: %s", r)
		}
	}
	cpu := macho.CpuArm64
	if arch == "x64" {
		cpu = macho.CpuAmd64
	}
	for _, bin := range []string{wrapper, executable} {
		info, e := os.Stat(bin)
		if e != nil || info.Mode()&0111 == 0 {
			return "", "", fmt.Errorf("distribution desktop executable missing")
		}
		f, e := macho.Open(bin)
		if e != nil {
			return "", "", e
		}
		actual := f.Cpu
		f.Close()
		if actual != cpu {
			return "", "", fmt.Errorf("distribution desktop architecture mismatch")
		}
	}
	if runtime.GOOS == "darwin" {
		if _, e = runTool(ctx, 15*time.Second, "", nil, "/usr/bin/codesign", "--verify", "--strict", app); e != nil {
			return "", "", fmt.Errorf("distribution desktop signature invalid: %w", e)
		}
	}
	return app, wrapper, nil
}

func packagedMac(ctx context.Context, opts Options) (LaunchSpec, error) {
	app, wrapper, e := VerifyMacDistribution(ctx, opts.RepoRoot, opts.Arch)
	if e != nil {
		return LaunchSpec{}, e
	}
	binary := filepath.Join(app, "Contents", "MacOS", "aih-translation")
	if strings.EqualFold(opts.Mode, "helper") {
		return LaunchSpec{File: wrapper, Args: []string{binary}}, nil
	}
	return LaunchSpec{File: binary}, nil
}
