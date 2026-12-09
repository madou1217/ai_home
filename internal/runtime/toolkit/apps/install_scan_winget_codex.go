package apps

import (
	"debug/pe"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// WinGet's portable Codex archives use an architecture-qualified binary, while
// its public codex.exe belongs to a shared Links directory. The registered
// package directory and version identify which executable that link can name.
func (s *appInstallScan) scanWinGetCodex(id string) {
	for _, receipt := range s.registryFacts() {
		if !strings.EqualFold(id, receipt.owner) || !strings.EqualFold(receipt.source, "Microsoft.Winget.Source_8wekyb3d8bbwe") ||
			!filepath.IsAbs(receipt.directory) || receipt.version == "" {
			continue
		}
		entry := winGetCodexEntry(receipt)
		if entry == "" {
			continue
		}
		s.addScoped(AppInstallation{Method: "winget", Version: receipt.version, Path: entry, Scope: receipt.scope})
	}
}

func winGetCodexEntry(receipt windowsRegistryFact) string {
	var manifest struct {
		LayoutVersion                        int
		Version, Target, Variant, Entrypoint string
	}
	file := filepath.Join(receipt.directory, "codex-package.json")
	if info, err := os.Lstat(file); !errors.Is(err, os.ErrNotExist) {
		if err != nil || !info.Mode().IsRegular() || !readInstallJSON(file, &manifest) || manifest.LayoutVersion != 1 ||
			manifest.Version != receipt.version || manifest.Variant != "codex" ||
			(manifest.Target != "x86_64-pc-windows-msvc" && manifest.Target != "aarch64-pc-windows-msvc") ||
			(manifest.Entrypoint != "codex-"+manifest.Target+".exe" && manifest.Entrypoint != "bin/codex.exe") {
			return ""
		}
	}
	names := []string{"codex.exe", "codex-x86_64-pc-windows-msvc.exe", "codex-aarch64-pc-windows-msvc.exe", "bin/codex.exe"}
	if manifest.Entrypoint != "" {
		names = []string{manifest.Entrypoint}
	}
	for _, name := range names {
		entry := filepath.Join(receipt.directory, name)
		if !insideAppRoot(receipt.directory, entry) {
			continue
		}
		exe, err := pe.Open(entry)
		if err != nil {
			continue
		}
		machine := exe.Machine
		native := exe.OptionalHeader != nil && exe.Characteristics&pe.IMAGE_FILE_EXECUTABLE_IMAGE != 0 && exe.Characteristics&pe.IMAGE_FILE_DLL == 0
		exe.Close()
		if !native {
			continue
		}
		target := manifest.Target + name
		if (machine == pe.IMAGE_FILE_MACHINE_AMD64 && !strings.Contains(target, "aarch64")) ||
			(machine == pe.IMAGE_FILE_MACHINE_ARM64 && !strings.Contains(target, "x86_64")) {
			return entry
		}
	}
	return ""
}
