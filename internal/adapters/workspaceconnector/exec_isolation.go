package workspaceconnector

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/madou1217/ai_home/internal/adapters/remotefs"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

func sandboxLauncher() (string, error) {
	var path string
	switch runtime.GOOS {
	case "darwin":
		path = "/usr/bin/sandbox-exec"
	case "linux":
		path = "/usr/bin/bwrap"
	case "windows":
		return windowsSandboxLauncher()
	default:
		return "", errors.New("native command isolation unavailable on this platform")
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil || !trustedSandboxBinary(resolved) {
		return "", errors.New("trusted OS sandbox launcher unavailable; execution disabled")
	}
	return resolved, nil
}

// This policy intentionally excludes network access and host home credentials.
// It is not a sandbox for the connector or for unrelated local processes.
func isolatedRemoteCommand(ctx context.Context, meta jobMeta, dir string) (*exec.Cmd, error) {
	return isolatedCommand(ctx, meta, dir, false)
}

func isolatedCommand(ctx context.Context, meta jobMeta, dir string, interactive bool) (*exec.Cmd, error) {
	launcher, err := sandboxLauncher()
	if err != nil {
		return nil, err
	}
	root, err := filepath.EvalSymlinks(meta.IsolationRoot)
	if err != nil || root != meta.IsolationRoot || root == "/" || filepath.Dir(root) == root || !filepath.IsAbs(root) || meta.IsolationIdentity == "" {
		return nil, errors.New("invalid isolation root")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	home, err = filepath.EvalSymlinks(home)
	if err != nil {
		return nil, err
	}
	dir, err = filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, err
	}
	rootInfo, err := os.Stat(root)
	if err != nil || !rootInfo.IsDir() {
		return nil, errors.New("isolation root unavailable")
	}
	// SameFile checks also catch APFS firmlinks and other path aliases
	// that a string comparison alone misses.
	if !directoryDisjoint(root, rootInfo, home) || !directoryDisjoint(root, rootInfo, dir) {
		return nil, errors.New("isolation root contains host home or private job state")
	}
	cwd, err := filepath.EvalSymlinks(meta.Cwd)
	if err != nil || !within(root, cwd) || cwd != meta.Cwd {
		return nil, errors.New("working directory changed or escaped")
	}
	authority, err := remotefs.NewAuthority(root)
	if err != nil {
		return nil, err
	}
	defer authority.Close()
	raw, _ := json.Marshal(p.MountPathRequest{Path: "."})
	value, err := authority.Execute(ctx, p.OperationMountLookup, raw)
	md, ok := value.(p.MountMetadata)
	if err != nil || !ok || md.Identity != meta.IsolationIdentity {
		return nil, errors.New("authority root identity changed")
	}
	scratch := filepath.Join(dir, "sandbox-tmp")
	if err := os.Mkdir(scratch, 0700); err != nil {
		return nil, err
	}
	scratch, err = filepath.EvalSymlinks(scratch)
	if err != nil || !directoryDisjoint(root, rootInfo, scratch) {
		return nil, errors.New("invalid private scratch")
	}
	for _, path := range []string{root, cwd, scratch} {
		if strings.ContainsAny(path, "\x00\r\n") {
			return nil, errors.New("invalid sandbox path")
		}
	}
	if meta.Executable == "" || meta.Executable == "." || meta.Executable == ".." || strings.ContainsAny(meta.Executable, "/\\\x00") {
		return nil, errors.New("structured executable required")
	}
	var args []string
	var env []string
	switch runtime.GOOS {
	case "darwin":
		profile := "(version 1)(deny default)(allow process-fork)(allow process-exec)(allow sysctl-read)(allow file-read-metadata)(allow file-ioctl)(allow signal (target same-sandbox))(allow file-read* (literal \"/\"))"
		for _, path := range []string{root, scratch, "/System/Library", "/System/Cryptexes/OS/usr", "/usr/bin", "/usr/sbin", "/usr/lib", "/usr/local/bin", "/usr/local/lib", "/bin", "/sbin", "/Library/Developer/CommandLineTools", "/Applications/Xcode.app/Contents/Developer", "/opt/homebrew/bin", "/opt/homebrew/Cellar", "/opt/homebrew/opt", "/opt/homebrew/lib"} {
			profile += "(allow file-read* (subpath " + strconv.Quote(path) + "))"
		}
		for _, path := range []string{root, scratch} {
			profile += "(allow file-write* (subpath " + strconv.Quote(path) + "))"
		}
		profile += "(allow file-read* file-write* (literal \"/dev/null\"))(allow file-read* (literal \"/dev/urandom\")(literal \"/dev/random\"))"
		if interactive {
			// Permit only the process's own controlling terminal (/dev/tty);
			// never grant wildcard /dev/ttys* access to other user sessions.
			profile += `(allow file-read* file-write* (literal "/dev/tty"))`
		}
		executable := ""
		for _, base := range []string{"/usr/bin", "/bin", "/usr/sbin", "/sbin", "/opt/homebrew/bin", "/usr/local/bin"} {
			candidate := filepath.Join(base, meta.Executable)
			if i, e := os.Stat(candidate); e == nil && i.Mode().IsRegular() && i.Mode().Perm()&0111 != 0 {
				executable = candidate
				break
			}
		}
		if executable == "" {
			return nil, errors.New("executable outside configured system tool paths")
		}
		args = append([]string{"-p", profile, executable}, meta.Args...)
		env = []string{"HOME=" + scratch, "TMPDIR=" + scratch, "PATH=/usr/bin:/bin:/usr/sbin:/sbin:/opt/homebrew/bin:/usr/local/bin", "LANG=C"}
	case "windows":
		return buildWindowsIsolatedCommand(ctx, meta, root, cwd, scratch, interactive)
	case "linux":
		rel, err := filepath.Rel(root, cwd)
		if err != nil {
			return nil, err
		}
		args = []string{"--unshare-all", "--die-with-parent", "--new-session", "--cap-drop", "ALL", "--clearenv", "--ro-bind", "/usr", "/usr", "--proc", "/proc", "--dev", "/dev", "--tmpfs", "/tmp", "--dir", "/tmp/home", "--dir", "/etc", "--ro-bind-try", "/etc/ld.so.cache", "/etc/ld.so.cache"}
		for _, path := range []string{"/bin", "/sbin", "/lib", "/lib64"} {
			if link, err := os.Readlink(path); err == nil {
				if strings.HasPrefix(link, "usr/") || strings.HasPrefix(link, "/usr/") {
					args = append(args, "--symlink", link, path)
				} else {
					return nil, errors.New("unsupported system directory link")
				}
			} else if info, err := os.Stat(path); err == nil && info.IsDir() {
				args = append(args, "--ro-bind", path, path)
			}
		}
		args = append(args, "--bind", root, "/workspace", "--chdir", filepath.Join("/workspace", rel), "--setenv", "HOME", "/tmp/home", "--setenv", "TMPDIR", "/tmp", "--setenv", "PATH", "/usr/bin:/bin:/usr/sbin:/sbin", "--setenv", "LANG", "C.UTF-8")
		if interactive {
			args = append(args, "--setenv", "TERM", "xterm-256color")
		}
		args = append(args, "--", meta.Executable)
		args = append(args, meta.Args...)
		env = []string{"PATH=/usr/bin:/bin", "LANG=C"}
	default:
		return nil, errors.New("unsupported isolation platform")
	}
	if interactive && runtime.GOOS == "darwin" {
		env = append(env, "TERM=xterm-256color")
	}
	cmd := exec.CommandContext(ctx, launcher, args...)
	cmd.Env = env
	cmd.Dir = cwd
	return cmd, nil
}

// directoryDisjoint returns false on uncertainty or if target is the root
// itself or a descendant (including an alias of that root).
func directoryDisjoint(root string, rootInfo os.FileInfo, target string) bool {
	if !filepath.IsAbs(target) || within(root, target) {
		return false
	}
	for d := target; ; d = filepath.Dir(d) {
		i, err := os.Stat(d)
		if err != nil || !i.IsDir() || os.SameFile(i, rootInfo) {
			return false
		}
		if filepath.Dir(d) == d {
			return true
		}
	}
}
