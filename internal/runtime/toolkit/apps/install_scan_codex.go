package apps

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/madou1217/ai_home/internal/adapters/providerstorage/providerroot"
	"github.com/madou1217/ai_home/internal/runtime/codexhooks"
	"github.com/madou1217/ai_home/internal/runtime/codexruntime"
	"github.com/madou1217/ai_home/internal/runtime/installpath"
)

func codexTarget(opts Options) (npmSuffix, triple, executable string) {
	arch := resolveArch(opts)
	cpu := map[string]string{"x64": "x86_64", "arm64": "aarch64"}[arch]
	if cpu == "" {
		return "", "", ""
	}
	switch resolvePlatform(opts) {
	case platformMacOS:
		return "darwin-" + arch, cpu + "-apple-darwin", "codex"
	case platformWindows:
		return "win32-" + arch, cpu + "-pc-windows-msvc", "codex.exe"
	case platformLinux:
		return "linux-" + arch, cpu + "-unknown-linux-musl", "codex"
	}
	return "", "", ""
}

func codexStandaloneRoots(opts Options) []string {
	host := ResolveHostHome(opts)
	homes := []string{envLookup(resolveEnvMap(opts), "CODEX_HOME"), filepath.Join(host, providerroot.ConfigDir("codex"))}
	var roots []string
	for _, home := range uniqueStrings(homes) {
		if filepath.IsAbs(home) {
			roots = append(roots, filepath.Join(home, "packages", "standalone"))
		}
	}
	return roots
}

func codexInternalEntry(path string) bool {
	if strings.Contains(strings.ToLower(filepath.Base(path)), ".aih-original") {
		return true
	}
	if real, err := installpath.Resolve(path); err == nil && strings.Contains(strings.ToLower(filepath.Base(real)), ".aih-original") {
		return true
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	header := make([]byte, 256)
	n, _ := io.ReadFull(f, header)
	return strings.Contains(string(header[:n]), codexhooks.WrapperMarkerCLI)
}

// Only the installer's selected release is inventory. Older directories are
// rollback history, and the .aih-original next to a hooked entry belongs to AIH.
func inspectCodexStandalone(root string, opts Options) (*AppInstallation, string) {
	_, triple, exe := codexTarget(opts)
	release := codexruntime.InspectStandalone(root, triple, exe)
	if release.Entry == "" {
		return nil, ""
	}
	if release.Payload != "" {
		return &AppInstallation{Method: "official", Path: release.Entry, Version: release.Version}, ""
	}
	if codexInternalEntry(release.Entry) {
		return nil, fmt.Sprintf("官方安装清单记录 %s，当前入口已由 AIH 包装。重新安装可恢复官方入口。", release.Version)
	}
	return nil, fmt.Sprintf("官方安装清单记录 %s，原生程序缺失或无效。", release.Version)
}

func codexStandaloneIssue(opts Options) string {
	var issue string
	for _, root := range codexStandaloneRoots(opts) {
		inst, reason := inspectCodexStandalone(root, opts)
		if inst != nil {
			return ""
		}
		if issue == "" {
			issue = reason
		}
	}
	return issue
}
