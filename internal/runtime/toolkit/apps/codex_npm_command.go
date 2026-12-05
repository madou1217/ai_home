package apps

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
)

// npm.cmd's standard installed payload is relative to the shim. Invoke that
// payload with its sibling Node (or the configured/PATH Node) using argv only.
func windowsCodexNPMCommand(args []string, opts Options) (string, []string, error) {
	npm, err := windowsNPMExecutable("npm.cmd", opts)
	if err != nil {
		return "", nil, fmt.Errorf("找不到 npm.cmd: %w", err)
	}
	dir := filepath.Dir(npm)
	entry := filepath.Join(dir, "node_modules", "npm", "bin", "npm-cli.js")
	if !fileExists(entry) {
		return "", nil, fmt.Errorf("npm 安装缺少 npm-cli.js: %w", exec.ErrNotFound)
	}
	node := filepath.Join(dir, "node.exe")
	if !isExecutableFile(platformWindows, node) {
		if opts.NodeExecPath != "" {
			node = opts.NodeExecPath
			if !filepath.IsAbs(node) || !strings.EqualFold(filepath.Base(node), "node.exe") || !isExecutableFile(platformWindows, node) {
				return "", nil, fmt.Errorf("配置的 NodeExecPath 不可用: %w", exec.ErrNotFound)
			}
		} else {
			node, err = windowsNPMExecutable("node.exe", opts)
			if err != nil {
				return "", nil, fmt.Errorf("找不到 node.exe: %w", err)
			}
		}
	}
	return node, append([]string{entry}, args...), nil
}

// Resolve exact filenames from the active server's effective PATH, not the
// agent/process PATH or the current directory. A PATH file is not a directory.
func windowsNPMExecutable(name string, opts Options) (string, error) {
	if opts.LookPath != nil {
		found, err := opts.LookPath(name)
		if err != nil {
			return "", err
		}
		if !filepath.IsAbs(found) {
			return "", exec.ErrDot
		}
		if !strings.EqualFold(filepath.Base(found), name) || !isExecutableFile(platformWindows, found) {
			return "", exec.ErrNotFound
		}
		return found, nil
	}
	var path string
pathEnv:
	for _, values := range []map[string]string{opts.Env, resolveEnvMap(opts)} {
		if value, ok := values["PATH"]; ok {
			path = value
			break
		}
		for key, value := range values {
			if strings.EqualFold(key, "PATH") {
				path = value
				break pathEnv
			}
		}
	}
	for _, dir := range filepath.SplitList(path) {
		if !dirExists(dir) {
			continue
		}
		candidate := filepath.Join(dir, name)
		if !isExecutableFile(platformWindows, candidate) {
			continue
		}
		if !filepath.IsAbs(candidate) {
			return "", exec.ErrDot
		}
		return candidate, nil
	}
	return "", exec.ErrNotFound
}
