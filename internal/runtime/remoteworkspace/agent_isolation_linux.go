//go:build linux

package remoteworkspace

import (
	"context"
	"debug/elf"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"unsafe"

	"github.com/google/uuid"
	"github.com/madou1217/ai_home/internal/adapters/agy/acpclient"
	"golang.org/x/sys/unix"
)

const strictHelper = "/run/aih/helper"
const strictAgent = "/run/aih/agent"
const strictBridge = "/run/aih/bridge"
const strictSocket = strictBridge + "/run.sock"
const strictEgressSocket = strictBridge + "/egress.sock"

const strictHarnessEnv = "AIH_STRICT_HARNESS"

type StrictAgentConfig struct {
	AllowedHosts   []string
	Harness        string
	HookDir        string
	HookFile       string
	ExtraReadBinds []string
	ExtraEnv       []string
}

type StrictHarnessSpec struct {
	Harness string
	Binary  string
	Args    []string
	Root    string
	Home    string
	Bridge  *NativeCommandBridge
	Config  StrictAgentConfig
}

// AuthorizedStrictHarness validates and normalizes harness names allowed to
// launch inside the strict bwrap + Landlock + SNI HTTPS egress isolation cell.
func AuthorizedStrictHarness(harness string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(harness)) {
	case "", "agy":
		return "agy", true
	case "claude", "codex", "pi", "dsh", "opencode":
		return strings.ToLower(strings.TrimSpace(harness)), true
	default:
		return "", false
	}
}

func trustedStrictExecutable(name string, rootOwned bool) (string, error) {
	p, err := filepath.EvalSymlinks(name)
	if err != nil || !filepath.IsAbs(p) {
		return "", errors.New("trusted executable path required")
	}
	info, err := os.Stat(p)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 || info.Mode().Perm()&0022 != 0 || info.Mode()&(os.ModeSetuid|os.ModeSetgid) != 0 {
		return "", errors.New("unsafe strict-agent executable")
	}
	var stat unix.Stat_t
	if err = unix.Stat(p, &stat); err != nil {
		return "", err
	}
	if stat.Uid != 0 && (rootOwned || stat.Uid != uint32(os.Getuid())) {
		return "", errors.New("untrusted strict-agent executable owner")
	}
	return p, nil
}
func elfInterpreter(name string) (string, error) {
	f, err := elf.Open(name)
	if err != nil {
		return "", errors.New("strict agent requires an ELF executable")
	}
	defer f.Close()
	for _, p := range f.Progs {
		if p.Type != elf.PT_INTERP {
			continue
		}
		b, e := io.ReadAll(io.LimitReader(p.Open(), 4097))
		if e != nil || len(b) == 0 || len(b) > 4096 || b[len(b)-1] != 0 {
			return "", errors.New("invalid ELF interpreter")
		}
		path := string(b[:len(b)-1])
		if !systemLoaderPath(path) {
			return "", errors.New("ELF interpreter outside system library paths")
		}
		resolved, e := trustedStrictExecutable(path, true)
		if e != nil || !systemLoaderPath(resolved) {
			return "", errors.New("untrusted ELF interpreter")
		}
		return path, nil
	}
	return "-", nil
}
func systemLoaderPath(path string) bool {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || strings.ContainsAny(path, "\x00\r\n") {
		return false
	}
	for _, base := range []string{"/lib", "/lib64", "/usr/lib", "/usr/lib64"} {
		if strings.HasPrefix(path, base+"/") {
			return true
		}
	}
	return false
}
func pathsOverlap(a, b string) bool {
	_, e := relative(a, b)
	if e == nil {
		return true
	}
	_, e = relative(b, a)
	return e == nil
}
func strictPathSafe(name string) bool {
	if !filepath.IsAbs(name) || filepath.Clean(name) != name || name == "/" || strings.ContainsAny(name, "\x00\r\n") {
		return false
	}
	for _, p := range []string{"/usr", "/lib", "/lib64", "/bin", "/sbin", "/proc", "/dev", "/sys", "/etc", "/run"} {
		if pathsOverlap(p, name) {
			return false
		}
	}
	return true
}
func privateProjection(home, workspace, bridge string) error {
	if !strictPathSafe(home) || !strictPathSafe(workspace) || pathsOverlap(home, workspace) || pathsOverlap(home, bridge) || pathsOverlap(workspace, bridge) {
		return errors.New("strict agent mount/account/bridge paths overlap or are reserved")
	}
	ambient, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	ambient, err = filepath.EvalSymlinks(ambient)
	if err != nil {
		return err
	}
	if _, err = relative(home, ambient); err == nil {
		return errors.New("strict agent requires a dedicated account projection, not the host home")
	}
	info, err := os.Lstat(home)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return errors.New("strict account projection must be private")
	}
	var st unix.Stat_t
	if err = unix.Stat(home, &st); err != nil || st.Uid != uint32(os.Getuid()) {
		return errors.New("strict account projection ownership mismatch")
	}
	// Refuse nested host mounts beneath the projected home: recursive binds
	// otherwise grant a preexisting host service mount unexpectedly.
	raw, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return err
	}
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 6 {
			continue
		}
		name := strings.NewReplacer("\\040", " ", "\\011", "\t", "\\012", "\n", "\\134", "\\").Replace(fields[4])
		if name != home && strings.HasPrefix(name, home+"/") {
			return errors.New("nested account projection mount is not permitted")
		}
	}
	entries := 0
	err = filepath.WalkDir(home, func(name string, d os.DirEntry, e error) error {
		if e != nil {
			return e
		}
		entries++
		if entries > 100000 {
			return errors.New("account projection inspection limit")
		}
		if d.Type()&os.ModeSocket != 0 || d.Type()&os.ModeDevice != 0 || d.Type()&os.ModeNamedPipe != 0 {
			return errors.New("account projection contains a host IPC/device object")
		}
		return nil
	})
	return err
}

func reservedStrictEnvKey(key string) bool {
	upper := strings.ToUpper(strings.TrimSpace(key))
	if strings.HasPrefix(upper, "LD_") {
		return true
	}
	switch upper {
	case "", "HOME", "PATH", "SHELL", "TMPDIR", "LANG",
		"SSL_CERT_FILE", "SSL_CERT_DIR", "CURL_CA_BUNDLE", "NODE_EXTRA_CA_CERTS",
		"GCONV_PATH", "BASH_ENV", "ENV",
		"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "ALL_PROXY",
		strictHarnessEnv:
		return true
	default:
		return false
	}
}

func buildStrictAgentBwrap(ctx context.Context, spec StrictHarnessSpec) (string, []string, *agentEgress, error) {
	harnessName := spec.Harness
	if harnessName == "" {
		harnessName = spec.Config.Harness
	}
	harness, ok := AuthorizedStrictHarness(harnessName)
	if !ok {
		return "", nil, nil, fmt.Errorf("unauthorized strict isolation harness: %q", harnessName)
	}
	b := spec.Bridge
	if b == nil {
		return "", nil, nil, errors.New("strict agent bridge required")
	}
	root, home := spec.Root, spec.Home
	if err := privateProjection(home, root, b.dir); err != nil {
		return "", nil, nil, err
	}
	bwrap, err := trustedStrictExecutable("/usr/bin/bwrap", true)
	if err != nil {
		return "", nil, nil, err
	}
	binary, err := trustedStrictExecutable(spec.Binary, false)
	if err != nil {
		return "", nil, nil, err
	}
	helper, err := trustedStrictExecutable(b.binary, false)
	if err != nil {
		return "", nil, nil, err
	}
	if pathsOverlap(home, binary) || pathsOverlap(root, binary) || pathsOverlap(home, helper) || pathsOverlap(root, helper) {
		return "", nil, nil, errors.New("strict executable cannot be inside mutable workspace or account projection")
	}
	interpreter, err := elfInterpreter(binary)
	if err != nil {
		return "", nil, nil, err
	}
	if helperInterp, e := elfInterpreter(helper); e != nil || helperInterp != "-" {
		return "", nil, nil, errors.New("strict bridge helper must be a statically linked ELF")
	}
	hookDir := strings.TrimSpace(spec.Config.HookDir)
	hookFile := strings.TrimSpace(spec.Config.HookFile)
	if harness == "agy" && hookDir == "" {
		hookDir = ".agents"
		if hookFile == "" {
			hookFile = "hooks.json"
		}
	}
	var hookBindPath string
	if hookDir != "" {
		if filepath.IsAbs(hookDir) || strings.Contains(hookDir, "..") || strings.ContainsAny(hookDir, "\\\x00") {
			return "", nil, nil, errors.New("invalid managed hook directory")
		}
		candidate := filepath.Join(root, filepath.FromSlash(hookDir))
		if _, relErr := relative(root, candidate); relErr != nil {
			return "", nil, nil, errors.New("managed hook directory escapes workspace")
		}
		info, statErr := os.Lstat(candidate)
		if statErr != nil || !info.IsDir() {
			return "", nil, nil, errors.New("managed hook directory unavailable")
		}
		if hookFile != "" {
			if filepath.Base(hookFile) != hookFile || hookFile == "." || hookFile == ".." {
				return "", nil, nil, errors.New("invalid managed hook filename")
			}
			if i, e := os.Lstat(filepath.Join(candidate, hookFile)); e != nil || !i.Mode().IsRegular() {
				return "", nil, nil, errors.New("managed hook file unavailable")
			}
		}
		hookBindPath = candidate
	}
	// Bind only system libraries and certificates, never /, /home, /run,
	// /usr/bin or host network. All shell names map to the strict gateway.
	args := []string{"--unshare-user", "--unshare-pid", "--unshare-net", "--unshare-ipc", "--unshare-uts", "--disable-userns", "--new-session", "--die-with-parent", "--cap-drop", "ALL", "--clearenv", "--proc", "/proc", "--dev", "/dev", "--tmpfs", "/tmp", "--dir", "/run", "--dir", "/run/aih", "--dir", "/etc", "--dir", "/usr", "--dir", "/usr/bin", "--ro-bind", "/usr/lib", "/usr/lib"}
	for _, name := range []string{"/lib", "/lib64", "/usr/lib64"} {
		if link, e := os.Readlink(name); e == nil {
			if !(link == "usr/lib" || link == "usr/lib64" || link == "/usr/lib" || link == "/usr/lib64" || link == "lib") {
				return "", nil, nil, errors.New("unsupported library directory alias")
			}
			args = append(args, "--symlink", link, name)
		} else if i, e := os.Stat(name); e == nil && i.IsDir() {
			args = append(args, "--ro-bind", name, name)
		}
	}
	args = append(args, "--symlink", "usr/bin", "/bin")
	for _, name := range []string{"/etc/ld.so.cache", "/etc/ssl/certs", "/usr/share/ca-certificates", "/usr/share/zoneinfo"} {
		if _, e := os.Stat(name); e == nil {
			args = append(args, "--ro-bind", name, name)
		} else if name == "/etc/ssl/certs" {
			return "", nil, nil, errors.New("system certificate store unavailable")
		}
	}
	for _, extra := range spec.Config.ExtraReadBinds {
		resolved, evalErr := filepath.EvalSymlinks(extra)
		if evalErr != nil || !strictPathSafe(resolved) || pathsOverlap(home, resolved) || pathsOverlap(root, resolved) {
			return "", nil, nil, errors.New("unsafe extra read-only bind for strict harness")
		}
		args = append(args, "--ro-bind", resolved, resolved)
	}
	// The bridge directory is read-only inside the namespace; its two
	// narrowly scoped Unix sockets are the only host services exposed.
	args = append(args, "--ro-bind", binary, strictAgent, "--ro-bind", helper, strictHelper,
		"--ro-bind", helper, "/usr/bin/sh", "--ro-bind", helper, "/usr/bin/bash", "--ro-bind", helper, "/usr/bin/env",
		"--ro-bind", b.dir, strictBridge, "--bind", home, home, "--bind", root, root)
	if hookBindPath != "" {
		args = append(args, "--ro-bind", hookBindPath, hookBindPath)
	}
	args = append(args, "--chdir", root, "--setenv", "HOME", home,
		"--setenv", "PATH", "/usr/bin:/bin", "--setenv", "SHELL", "/bin/bash",
		"--setenv", "TMPDIR", "/tmp", "--setenv", "LANG", "C.UTF-8",
		"--setenv", "SSL_CERT_FILE", "/etc/ssl/certs/ca-certificates.crt",
		"--setenv", strictHarnessEnv, harness)
	for _, entry := range spec.Config.ExtraEnv {
		if strings.ContainsRune(entry, 0) {
			return "", nil, nil, errors.New("invalid strict harness environment entry")
		}
		idx := strings.IndexByte(entry, '=')
		if idx <= 0 || reservedStrictEnvKey(entry[:idx]) {
			return "", nil, nil, errors.New("strict harness environment overrides reserved key")
		}
		args = append(args, "--setenv", entry[:idx], entry[idx+1:])
	}
	args = append(args, "--", strictHelper, "agent-bootstrap", interpreter)
	args = append(args, spec.Args...)
	egress, err := startAgentEgress(ctx, b.dir, spec.Config.AllowedHosts)
	if err != nil {
		return "", nil, nil, err
	}
	return bwrap, args, egress, nil
}

func prepareStrictAgent(ctx context.Context, agent *acpclient.Config, root, home, binary string, b *NativeCommandBridge, cfg StrictAgentConfig) (*agentEgress, error) {
	bwrap, args, egress, err := buildStrictAgentBwrap(ctx, StrictHarnessSpec{
		Harness: cfg.Harness,
		Binary:  binary,
		Args:    agent.Args,
		Root:    root,
		Home:    home,
		Bridge:  b,
		Config:  cfg,
	})
	if err != nil {
		return nil, err
	}
	agent.Command = bwrap
	agent.Args = args
	agent.ProcessDir = "/"
	agent.ExactEnvironment = true
	agent.Env = []string{"PATH=/usr/bin:/bin", "LANG=C"}
	return egress, nil
}

// PrepareStrictHarnessCommand wraps any authorized provider harness (AGY,
// Claude, Codex, Pi, DSH, OpenCode) in the unified bwrap + Landlock + SNI
// HTTPS egress proxy boundary.
func PrepareStrictHarnessCommand(ctx context.Context, spec StrictHarnessSpec) (*exec.Cmd, *agentEgress, error) {
	bwrap, args, egress, err := buildStrictAgentBwrap(ctx, spec)
	if err != nil {
		return nil, nil, err
	}
	cmd := exec.CommandContext(ctx, bwrap, args...)
	cmd.Dir = "/"
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=C"}
	return cmd, egress, nil
}

// The strict shell is not a shell parser: only the exact generated hook or
// one-use helper command is recognized. No evaluation, expansion, pipes,
// compound commands, or local executable fallbacks.
func RunStrictShellGate(argv []string, stderr io.Writer) int {
	deny := func() int {
		fmt.Fprintln(stderr, "local shell execution denied; use the managed Mac command bridge")
		return 126
	}
	if len(argv) < 2 {
		return deny()
	}
	args := argv[1:]
	if filepath.Base(argv[0]) == "env" {
		if len(args) < 3 {
			return deny()
		}
		switch args[0] {
		case "sh", "bash", "/bin/sh", "/bin/bash", "/usr/bin/sh", "/usr/bin/bash":
		default:
			return deny()
		}
		args = args[1:]
	}
	if len(args) != 2 || (args[0] != "-c" && args[0] != "-lc") {
		return deny()
	}
	command := args[1]
	base := shellLiteral(strictHelper) + " "
	if command == base+"hook "+shellLiteral(strictSocket) {
		if err := unix.Exec(strictHelper, []string{strictHelper, "hook", strictSocket}, os.Environ()); err != nil {
			return deny()
		}
	}
	for _, mode := range []string{"run-stream", "run-pty", "run"} {
		prefix := base + mode + " " + shellLiteral(strictSocket) + " '"
		if !strings.HasPrefix(command, prefix) || !strings.HasSuffix(command, "'") {
			continue
		}
		ticket := strings.TrimSuffix(strings.TrimPrefix(command, prefix), "'")
		u, e := uuid.Parse(ticket)
		if e != nil || u == uuid.Nil || u.String() != ticket {
			return deny()
		}
		if err := unix.Exec(strictHelper, []string{strictHelper, mode, strictSocket, ticket}, os.Environ()); err != nil {
			return deny()
		}
	}
	return deny()
}

func restrictAgentExec(interpreter string) error {
	paths := []string{strictHelper, strictAgent, "/usr/bin/sh", "/usr/bin/bash", "/usr/bin/env"}
	if interpreter != "-" {
		if !systemLoaderPath(interpreter) {
			return errors.New("invalid strict ELF interpreter")
		}
		paths = append(paths, interpreter)
	}
	// ABI v1's single 64-bit handled_fs_access field suffices for EXECUTE.
	// Failure is terminal; there is no optional/best-effort Landlock mode.
	attr := uint64(unix.LANDLOCK_ACCESS_FS_EXECUTE)
	fd, _, errno := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, uintptr(unsafe.Pointer(&attr)), 8, 0)
	runtime.KeepAlive(&attr)
	if errno != 0 {
		return fmt.Errorf("Landlock ruleset unavailable: %w", errno)
	}
	defer unix.Close(int(fd))
	for _, name := range paths {
		f, e := unix.Open(name, unix.O_PATH|unix.O_CLOEXEC, 0)
		if e != nil {
			return e
		}
		rule := unix.LandlockPathBeneathAttr{Allowed_access: unix.LANDLOCK_ACCESS_FS_EXECUTE, Parent_fd: int32(f)}
		_, _, errno = unix.Syscall6(unix.SYS_LANDLOCK_ADD_RULE, fd, unix.LANDLOCK_RULE_PATH_BENEATH, uintptr(unsafe.Pointer(&rule)), 0, 0, 0)
		runtime.KeepAlive(&rule)
		unix.Close(f)
		if errno != 0 {
			return fmt.Errorf("Landlock executable allowlist: %w", errno)
		}
	}
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return err
	}
	_, _, errno = unix.Syscall(unix.SYS_LANDLOCK_RESTRICT_SELF, fd, 0, 0)
	if errno != 0 {
		return fmt.Errorf("Landlock restriction failed: %w", errno)
	}
	return nil
}
