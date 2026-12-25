package providercli

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/toolkit/installsource"
)

// IsNodeScriptEntry identifies a package's executable JavaScript entry.
// Node bundles (including ZCode Desktop's glm/zcode.cjs) are launched via the
// Node interpreter on every platform, not directly exec'd.
func IsNodeScriptEntry(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".js", ".cjs", ".mjs":
		return true
	case ".exe", ".cmd", ".bat", ".ps1":
		return false
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	first, _ := bufio.NewReader(io.LimitReader(f, 256)).ReadString('\n')
	if !strings.HasPrefix(first, "#!") {
		return false
	}
	fields := strings.Fields(strings.TrimSpace(first[2:]))
	if len(fields) == 0 {
		return false
	}
	name := filepath.Base(fields[0])
	if name == "node" {
		return true
	}
	return name == "env" && len(fields) > 1 && (fields[1] == "node" || (fields[1] == "-S" && len(fields) > 2 && fields[2] == "node"))
}

// WrapLaunchBinary 把已解析的 CLI 路径转换成最终启动命令（例如 node bundle
// 走 node 解释器并补 ZCode 内置 provider 配置路径）。
func WrapLaunchBinary(providerID, path, hostHomeDir, goos string) (LaunchBinary, error) {
	return launchScriptOrBinary(path, goos, providerID, hostHomeDir)
}

// WrapLaunchBinaryForHost 用当前宿主 GOOS 转换已解析路径的启动命令。
func WrapLaunchBinaryForHost(providerID, path, hostHomeDir string) (LaunchBinary, error) {
	return launchScriptOrBinary(path, runtime.GOOS, providerID, hostHomeDir)
}

func launchScriptOrBinary(path, platform, provider, host string) (LaunchBinary, error) {
	if !IsNodeScriptEntry(path) {
		return LaunchBinary{Path: path}, nil
	}
	interpreter, err := resolveNodeInterpreter(platform)
	if err != nil {
		choice, _ := installsource.Read(host, provider, "cli")
		if choice != nil && choice.Method == "bun" {
			if bun, bunErr := exec.LookPath(nodeInterpreterName(platform, true)); bunErr == nil {
				interpreter, err = bun, nil
			}
		}
	}
	if err != nil {
		return LaunchBinary{}, fmt.Errorf("找不到 node 可执行文件，无法启动 %s 的 JavaScript 入口: %w", provider, err)
	}
	return LaunchBinary{
		Path:       interpreter,
		PrefixArgs: []string{path},
		Env:        nodeScriptBundleEnv(provider, path),
	}, nil
}

func nodeInterpreterName(platform string, bun bool) string {
	if platform == "windows" {
		if bun {
			return "bun.exe"
		}
		return "node.exe"
	}
	if bun {
		return "bun"
	}
	return "node"
}

func resolveNodeInterpreter(platform string) (string, error) {
	name := nodeInterpreterName(platform, false)
	if path, err := exec.LookPath(name); err == nil && strings.TrimSpace(path) != "" {
		return path, nil
	}
	home, _ := os.UserHomeDir()
	var candidates []string
	if platform == "windows" {
		if local := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); local != "" {
			candidates = append(candidates, filepath.Join(local, "Programs", "nodejs", name))
		}
		if programFiles := strings.TrimSpace(os.Getenv("ProgramFiles")); programFiles != "" {
			candidates = append(candidates, filepath.Join(programFiles, "nodejs", name))
		}
	} else {
		candidates = append(candidates, "/opt/homebrew/bin/node", "/usr/local/bin/node")
		if home != "" {
			candidates = append(candidates, filepath.Join(home, ".volta", "bin", "node"))
			if matches, err := filepath.Glob(filepath.Join(home, ".nvm", "versions", "node", "*", "bin", "node")); err == nil {
				sort.Sort(sort.Reverse(sort.StringSlice(matches)))
				candidates = append(candidates, matches...)
			}
		}
	}
	for _, candidate := range candidates {
		info, err := os.Stat(candidate)
		if err != nil || info.IsDir() {
			continue
		}
		if platform == "windows" || info.Mode().Perm()&0o111 != 0 {
			return candidate, nil
		}
	}
	return "", exec.ErrNotFound
}

// nodeScriptBundleEnv 为官方 Desktop 的 zcode.cjs 补 Built-in provider 配置路径。
// 官方 Desktop 把配置放在 <bundle>/Resources/config/provider/zcode-builtin.json；
// 独立发行包放在 <package>/provider/zcode-builtin.json。
func nodeScriptBundleEnv(provider, path string) map[string]string {
	if strings.ToLower(strings.TrimSpace(provider)) != "zcode" {
		return nil
	}
	candidates := []string{
		filepath.Clean(filepath.Join(filepath.Dir(path), "..", "config", "provider", "zcode-builtin.json")),
		filepath.Join(filepath.Dir(path), "provider", "zcode-builtin.json"),
	}
	for _, candidate := range candidates {
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
			return map[string]string{"ZCODE_BUILTIN_PROVIDER_CONFIG_FILE": candidate}
		}
	}
	return nil
}
