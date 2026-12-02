//go:build windows

package wslhost

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"golang.org/x/sys/windows"
)

const (
	maxWSLOutput      = 1 << 20
	wslCommandTimeout = 15 * time.Second
)

type boundedOutput struct {
	// Do not embed bytes.Buffer: its promoted ReadFrom can bypass Write's
	// bound when os/exec drains a pipe with io.Copy.
	buf   bytes.Buffer
	limit int
}

func (b *boundedOutput) Bytes() []byte { return b.buf.Bytes() }
func (b *boundedOutput) Write(p []byte) (int, error) {
	if len(p) > b.limit-b.buf.Len() {
		return 0, errors.New("WSL command output exceeded limit")
	}
	return b.buf.Write(p)
}

func wslExecutable() (string, error) {
	dir, err := windows.GetSystemDirectory()
	if err != nil {
		return "", err
	}
	name := filepath.Join(dir, "wsl.exe")
	info, err := os.Stat(name)
	if err != nil || !info.Mode().IsRegular() {
		return "", errors.New("system WSL executable unavailable")
	}
	return name, nil
}

func validateWSLCommandLine(exe string, args []string) error {
	line := windows.ComposeCommandLine(append([]string{exe}, args...))
	if len(utf16.Encode([]rune(line)))+1 > 32767 {
		return errors.New("WSL bridge command line exceeds Windows limit")
	}
	return nil
}

func run(ctx context.Context, args ...string) ([]byte, error) { return runInput(ctx, nil, args...) }

func runInput(ctx context.Context, input []byte, args ...string) ([]byte, error) {
	return runInputTimeout(ctx, input, wslCommandTimeout, args...)
}
func runInputTimeout(ctx context.Context, input []byte, timeout time.Duration, args ...string) ([]byte, error) {
	if ctx == nil {
		return nil, errors.New("WSL operation requires context")
	}
	var cancel context.CancelFunc
	ctx, cancel = context.WithTimeout(ctx, timeout)
	defer cancel()
	exe, err := wslExecutable()
	if err != nil {
		return nil, err
	}
	if err = validateWSLCommandLine(exe, args); err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.WaitDelay = 2 * time.Second
	if input != nil {
		cmd.Stdin = bytes.NewReader(input)
	}
	cmd.SysProcAttr = &windows.SysProcAttr{HideWindow: true}
	var out, stderr boundedOutput
	out.limit, stderr.limit = maxWSLOutput, maxWSLOutput
	cmd.Stdout = &out
	cmd.Stderr = &stderr
	err = cmd.Run()
	if err != nil {
		// Command lines and stderr may contain workspace data or argv secrets.
		return nil, fmt.Errorf("WSL bridge operation failed: %w", err)
	}
	return out.Bytes(), nil
}

func decodeOutput(raw []byte) string {
	if len(raw) >= 2 && raw[0] == 0xff && raw[1] == 0xfe {
		raw = raw[2:]
		u := make([]uint16, len(raw)/2)
		for i := range u {
			u[i] = binary.LittleEndian.Uint16(raw[i*2:])
		}
		return string(utf16.Decode(u))
	}
	if len(raw) >= 2 && raw[0] == 0xfe && raw[1] == 0xff {
		raw = raw[2:]
		u := make([]uint16, len(raw)/2)
		for i := range u {
			u[i] = binary.BigEndian.Uint16(raw[i*2:])
		}
		return string(utf16.Decode(u))
	}
	// wsl.exe --list emits UTF-16LE without a BOM on some Windows builds.
	if len(raw) >= 4 && raw[1] == 0 && raw[3] == 0 {
		u := make([]uint16, len(raw)/2)
		for i := range u {
			u[i] = binary.LittleEndian.Uint16(raw[i*2:])
		}
		return string(utf16.Decode(u))
	}
	return strings.TrimPrefix(string(raw), "\xef\xbb\xbf")
}

func parseVerboseList(raw []byte) ([]Distribution, error) {
	output := strings.TrimSpace(strings.ReplaceAll(decodeOutput(raw), "\r", ""))
	if output == "" {
		return nil, nil
	}
	var result []Distribution
	seen := map[string]bool{}
	for _, line := range strings.Split(output, "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) < 3 {
			continue
		}
		version, err := strconv.Atoi(fields[len(fields)-1])
		if err != nil || (version != 1 && version != 2) {
			continue
		}
		name := strings.Join(fields[:len(fields)-2], " ")
		current := strings.HasPrefix(name, "*")
		name = strings.TrimSpace(strings.TrimPrefix(name, "*"))
		state := fields[len(fields)-2]
		if name == "" || state == "" || strings.ContainsAny(name, "\x00\r\n") || seen[strings.ToLower(name)] {
			return nil, ErrInvalidOutput
		}
		seen[strings.ToLower(name)] = true
		result = append(result, Distribution{Name: name, State: state, Version: version, Default: current})
	}
	return result, nil
}

func List(ctx context.Context) ([]Distribution, error) {
	raw, err := run(ctx, "--list", "--verbose")
	if err != nil {
		return nil, err
	}
	return parseVerboseList(raw)
}

const inspectScript = `set -eu
printf 'kernel=%s\n' "$(/bin/cat /proc/sys/kernel/osrelease 2>/dev/null || /usr/bin/uname -r)"
printf 'architecture=%s\n' "$(/usr/bin/uname -m)"
/usr/bin/python3 -I -S -c 'import configparser,os,stat,socket,struct
try:
 c=configparser.ConfigParser(); c.read("/etc/wsl.conf")
 disabled=c.has_section("interop") and not c.getboolean("interop","enabled",fallback=True)
 print("interop_disabled="+("1" if disabled else "0"))
except (OSError,ValueError): print("interop_disabled=0")
try:
 s=os.stat("/dev/fuse"); print("fuse_device="+("1" if stat.S_ISCHR(s.st_mode) and os.access("/dev/fuse",os.R_OK|os.W_OK) else "0"))
except OSError: print("fuse_device=0")
try:
 for line in open("/proc/net/route","rt"):
  f=line.split()
  if len(f)>3 and f[1]=="00000000" and int(f[3],16)&2:
   print("wsl_gateway="+socket.inet_ntoa(struct.pack("<I",int(f[2],16)))); break
except (OSError,ValueError,IndexError): pass'
for p in /usr/bin/python3 /usr/bin/setsid /usr/bin/nohup /usr/bin/awk /usr/bin/realpath /usr/bin/stat /usr/bin/unshare /usr/bin/readlink /usr/bin/id /usr/bin/mkdir /usr/bin/chmod /usr/bin/sync /usr/bin/mv /usr/bin/cat /usr/bin/dd /usr/bin/base64 /usr/bin/sleep /usr/bin/date /usr/bin/wslpath; do
  printf 'process_tool=%s|%s|%s|%s\n' "$p" "$(/usr/bin/stat -L -c %u "$p" 2>/dev/null || echo x)" "$(/usr/bin/stat -L -c %a "$p" 2>/dev/null || echo x)" "$(/usr/bin/stat -L -c %F "$p" 2>/dev/null || echo x)"
done
for p in /bin /sbin /lib /lib64; do
  if [ -L "$p" ]; then printf 'system_path=%s|link|%s\n' "$p" "$(/usr/bin/readlink "$p")"
  elif [ -d "$p" ]; then printf 'system_path=%s|dir|\n' "$p"
  else printf 'system_path=%s|missing|\n' "$p"; fi
done
if [ -x /usr/bin/unshare ] && /usr/bin/unshare -Ur /bin/true >/dev/null 2>&1; then userns=1; else userns=0; fi
printf 'userns=%s\n' "$userns"
bwrap=/usr/bin/bwrap
if [ -x "$bwrap" ]; then
  printf 'bwrap_path=%s\n' "$bwrap"
  for p in / /usr /usr/bin /usr/sbin /usr/lib "$bwrap"; do
    printf 'bwrap_acl=%s|%s|%s|%s\n' "$p" "$("/usr/bin/stat" -L -c %u "$p" 2>/dev/null || echo x)" "$("/usr/bin/stat" -L -c %a "$p" 2>/dev/null || echo x)" "$("/usr/bin/stat" -L -c %F "$p" 2>/dev/null || echo x)"
  done
  if "$bwrap" --unshare-all --unshare-user --unshare-pid --unshare-net --disable-userns --die-with-parent --clearenv --ro-bind /usr /usr --symlink usr/bin /bin --symlink usr/lib /lib --symlink usr/lib64 /lib64 --proc /proc --dev /dev --tmpfs /tmp -- /bin/true >/dev/null 2>&1; then sandbox=1; else sandbox=0; fi
else
  printf 'bwrap_path=\n'
  sandbox=0
fi
printf 'sandbox=%s\n' "$sandbox"
if /usr/bin/python3 -I -S -c 'import ctypes,os,signal; f=os.pidfd_open(os.getpid()); os.close(f); assert hasattr(signal,"pidfd_send_signal"); l=ctypes.CDLL(None,use_errno=True); assert l.prctl(38,1,0,0,0)==0; assert l.prctl(1,signal.SIGKILL,0,0,0)==0' >/dev/null 2>&1 &&
  /usr/bin/bwrap --help | /usr/bin/grep -q -- --json-status-fd &&
  /usr/bin/bwrap --help | /usr/bin/grep -q -- --disable-userns &&
  /usr/bin/bwrap --help | /usr/bin/grep -q -- --die-with-parent &&
  /usr/bin/bwrap --help | /usr/bin/grep -q -- --clearenv; then
  printf 'supervisor_v4=1\n'
else
  printf 'supervisor_v4=0\n'
fi
if /usr/bin/python3 -I -S -c 'import fcntl,os,pty,selectors,signal,termios; m,s=pty.openpty(); fcntl.ioctl(m,termios.TIOCGWINSZ,b"\0"*8); assert os.isatty(m) and os.isatty(s) and hasattr(os,"pidfd_open") and hasattr(signal,"pidfd_send_signal"); os.close(m); os.close(s)' >/dev/null 2>&1; then
  printf 'pty_ready=1\n'
else
  printf 'pty_ready=0\n'
fi
`

func parseInspectOutput(raw []byte, dist Distribution) (RuntimeInfo, error) {
	info := RuntimeInfo{Distribution: dist, Runtime: "wsl1-or-unknown"}
	fields := map[string]string{}
	for _, line := range strings.Split(strings.ReplaceAll(decodeOutput(raw), "\r", ""), "\n") {
		key, value, ok := strings.Cut(line, "=")
		if ok {
			fields[key] = value
		}
	}
	info.KernelRelease = fields["kernel"]
	info.Architecture = fields["architecture"]
	info.UserNamespaces = fields["userns"] == "1"
	info.BubblewrapSandbox = fields["sandbox"] == "1"
	info.BubblewrapPath = fields["bwrap_path"]
	if strings.Contains(strings.ToLower(info.KernelRelease), "microsoft-standard-wsl2") || strings.Contains(strings.ToLower(info.KernelRelease), "microsoft-standard") {
		info.Runtime = "wsl2"
	} else if strings.Contains(strings.ToLower(info.KernelRelease), "microsoft") {
		info.Runtime = "wsl1"
	}
	trusted := info.BubblewrapPath == "/usr/bin/bwrap"
	required := map[string]string{"/": "directory", "/usr": "directory", "/usr/bin": "directory", "/usr/sbin": "directory", "/usr/lib": "directory", "/usr/bin/bwrap": "regular file"}
	seen := make(map[string]bool, len(required))
	for _, line := range strings.Split(strings.ReplaceAll(decodeOutput(raw), "\r", ""), "\n") {
		if !strings.HasPrefix(line, "bwrap_acl=") {
			continue
		}
		parts := strings.Split(line[len("bwrap_acl="):], "|")
		if len(parts) != 4 || required[parts[0]] == "" || seen[parts[0]] {
			trusted = false
			continue
		}
		seen[parts[0]] = true
		mode, modeErr := strconv.ParseUint(parts[2], 8, 32)
		if parts[1] != "0" || parts[3] != required[parts[0]] || modeErr != nil || mode&0022 != 0 {
			trusted = false
		}
	}
	for name := range required {
		if !seen[name] {
			trusted = false
		}
	}
	info.BubblewrapTrusted = trusted
	info.FUSEDeviceReady = fields["fuse_device"] == "1"
	info.InteropDisabled = fields["interop_disabled"] == "1"
	if gateway := net.ParseIP(fields["wsl_gateway"]); gateway != nil && gateway.To4() != nil && gateway.IsPrivate() && !gateway.IsLoopback() && !gateway.IsUnspecified() {
		info.WSLGateway = gateway.String()
	}
	requiredTools := map[string]bool{"/usr/bin/python3": false, "/usr/bin/setsid": false, "/usr/bin/nohup": false, "/usr/bin/awk": false, "/usr/bin/realpath": false, "/usr/bin/stat": false, "/usr/bin/unshare": false, "/usr/bin/readlink": false, "/usr/bin/id": false, "/usr/bin/mkdir": false, "/usr/bin/chmod": false, "/usr/bin/sync": false, "/usr/bin/mv": false, "/usr/bin/cat": false, "/usr/bin/dd": false, "/usr/bin/base64": false, "/usr/bin/sleep": false, "/usr/bin/date": false, "/usr/bin/wslpath": false}
	for _, line := range strings.Split(strings.ReplaceAll(decodeOutput(raw), "\r", ""), "\n") {
		if !strings.HasPrefix(line, "process_tool=") {
			continue
		}
		parts := strings.Split(line[len("process_tool="):], "|")
		if len(parts) != 4 {
			continue
		}
		if _, ok := requiredTools[parts[0]]; !ok {
			continue
		}
		mode, modeErr := strconv.ParseUint(parts[2], 8, 32)
		if parts[1] == "0" && modeErr == nil && mode&0111 != 0 && mode&0022 == 0 && parts[3] == "regular file" {
			requiredTools[parts[0]] = true
		}
	}
	info.ProcessGroupControl = fields["supervisor_v4"] == "1"
	info.PTYReady = fields["pty_ready"] == "1"
	if !info.PTYReady {
		info.PTYBlocker = "WSL PTY, termios or pidfd runtime is unavailable"
	}
	for _, ok := range requiredTools {
		if !ok {
			info.ProcessGroupControl = false
		}
	}
	layoutTrusted := true
	allowedLinks := map[string]string{"/bin": "usr/bin", "/sbin": "usr/sbin", "/lib": "usr/lib", "/lib64": "usr/lib64"}
	seenLayout := make(map[string]bool, len(allowedLinks))
	for _, line := range strings.Split(strings.ReplaceAll(decodeOutput(raw), "\r", ""), "\n") {
		if !strings.HasPrefix(line, "system_path=") {
			continue
		}
		parts := strings.SplitN(line[len("system_path="):], "|", 3)
		if len(parts) != 3 {
			layoutTrusted = false
			continue
		}
		if _, ok := allowedLinks[parts[0]]; !ok || seenLayout[parts[0]] {
			layoutTrusted = false
			continue
		}
		seenLayout[parts[0]] = true
		item := SystemPath{Path: parts[0], Kind: parts[1], Target: parts[2]}
		switch item.Kind {
		case "link":
			target := strings.TrimPrefix(item.Target, "/")
			if target != allowedLinks[item.Path] {
				layoutTrusted = false
			}
		default:
			layoutTrusted = false
		}
		info.SystemPaths = append(info.SystemPaths, item)
	}
	if len(info.SystemPaths) != len(allowedLinks) {
		layoutTrusted = false
	}
	info.SystemLayoutTrusted = layoutTrusted
	info.ExecutionReady = dist.Version == 2 && info.Runtime == "wsl2" && info.UserNamespaces && info.ProcessGroupControl && info.BubblewrapTrusted && info.BubblewrapSandbox && info.SystemLayoutTrusted
	info.ExecutionBoundaryReady = info.ExecutionReady && info.FUSEDeviceReady && info.InteropDisabled && info.WSLGateway != ""
	switch {
	case !info.ExecutionReady:
		info.ExecutionBoundaryBlocker = "WSL2 isolated supervisor prerequisites are not ready"
	case !info.FUSEDeviceReady:
		info.ExecutionBoundaryBlocker = "WSL kernel /dev/fuse is unavailable or not writable"
	case !info.InteropDisabled:
		info.ExecutionBoundaryBlocker = "Windows interoperability is enabled in this WSL distribution; disable it for the dedicated execution distro and restart WSL"
	case info.WSLGateway == "":
		info.ExecutionBoundaryBlocker = "WSL virtual gateway address could not be identified"
	}
	if info.KernelRelease == "" || info.Architecture == "" {
		return RuntimeInfo{}, ErrInvalidOutput
	}
	return info, nil
}

func Inspect(ctx context.Context, name string) (RuntimeInfo, error) {
	name = strings.TrimSpace(name)
	if name == "" || strings.ContainsAny(name, "\x00\r\n") {
		return RuntimeInfo{}, ErrNotFound
	}
	distributions, err := List(ctx)
	if err != nil {
		return RuntimeInfo{}, err
	}
	var selected *Distribution
	for i := range distributions {
		if distributions[i].Name == name {
			selected = &distributions[i]
			break
		}
	}
	if selected == nil {
		return RuntimeInfo{}, ErrNotFound
	}
	wasStopped := strings.EqualFold(selected.State, "stopped")
	raw, err := run(ctx, "--distribution", selected.Name, "--exec", "/bin/sh", "-c", inspectScript)
	if err != nil {
		return RuntimeInfo{}, err
	}
	info, err := parseInspectOutput(raw, *selected)
	if err != nil {
		return RuntimeInfo{}, err
	}
	info.StartedForInspection = wasStopped
	return info, nil
}

func InspectWorkspace(ctx context.Context, name, root, state string) (RuntimeInfo, error) {
	info, err := Inspect(ctx, name)
	if err != nil {
		return RuntimeInfo{}, err
	}
	paths, err := VerifyDrvFSPaths(ctx, name, root, state)
	if err != nil {
		return RuntimeInfo{}, err
	}
	info.DrvFSVerified = true
	info.WorkspaceRootLinux = paths.Root
	info.StateDirLinux = paths.State
	info.WorkspaceFilesystem = paths.Filesystem
	probe, probeErr := run(ctx, "--distribution", name, "--exec", "/bin/sh", "-c", workspaceBindProbeScript, "aih-wsl-bind-probe", paths.Root)
	if probeErr == nil && strings.TrimSpace(decodeOutput(probe)) == "ok" {
		info.WorkspaceBindProbe = true
	}
	info.ExecutionReady = info.ExecutionReady && info.DrvFSVerified && info.WorkspaceBindProbe
	return info, nil
}

func wslMountHelperBinary(architecture string) ([]byte, string, error) {
	arch := ""
	switch strings.ToLower(architecture) {
	case "x86_64", "amd64":
		arch = "amd64"
	case "aarch64", "arm64":
		arch = "arm64"
	default:
		return nil, "", errors.New("unsupported WSL helper architecture")
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, "", err
	}
	file := filepath.Join(filepath.Dir(exe), "aih-wsl-mount-linux-"+arch)
	info, err := os.Lstat(file)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > 64*1024*1024 {
		return nil, "", errors.New("packaged WSL FUSE helper is missing or invalid")
	}
	raw, err := os.ReadFile(file)
	if err != nil || int64(len(raw)) != info.Size() {
		return nil, "", errors.New("cannot read packaged WSL FUSE helper")
	}
	sum := sha256.Sum256(raw)
	return raw, hex.EncodeToString(sum[:]), nil
}

const installMountHelperScript = `import hashlib, os, stat, sys
target, mountpoint, expected = sys.argv[1:4]
data = sys.stdin.buffer.read(64*1024*1024+1)
if len(data) > 64*1024*1024 or hashlib.sha256(data).hexdigest() != expected:
    raise SystemExit("helper integrity mismatch")
parent = os.path.dirname(target)
os.makedirs(parent, mode=0o700, exist_ok=True)
st = os.lstat(parent)
if not stat.S_ISDIR(st.st_mode) or st.st_uid != os.getuid() or st.st_mode & 0o077 or os.path.realpath(parent) != parent:
    raise SystemExit("invalid private helper directory")
if os.path.lexists(target):
    st = os.lstat(target)
    if not stat.S_ISREG(st.st_mode) or st.st_uid != os.getuid() or st.st_nlink != 1 or (st.st_mode & 0o777) != 0o700:
        raise SystemExit("invalid helper file")
    with open(target, "rb") as f:
        if hashlib.sha256(f.read(64*1024*1024+1)).hexdigest() != expected:
            raise SystemExit("helper identity changed")
else:
    temporary = target + ".tmp-" + str(os.getpid())
    fd = os.open(temporary, os.O_WRONLY|os.O_CREAT|os.O_EXCL|os.O_NOFOLLOW, 0o700)
    try:
        view = memoryview(data)
        while view:
            n = os.write(fd, view)
            if n <= 0: raise SystemExit("short helper write")
            view = view[n:]
        os.fsync(fd)
    finally:
        os.close(fd)
    os.replace(temporary,target)
    dfd=os.open(parent,os.O_RDONLY|os.O_DIRECTORY|os.O_NOFOLLOW)
    try: os.fsync(dfd)
    finally: os.close(dfd)
if os.path.lexists(mountpoint):
    st = os.lstat(mountpoint)
    if not stat.S_ISDIR(st.st_mode) or st.st_uid != os.getuid() or st.st_mode & 0o077 or os.path.ismount(mountpoint) or os.path.realpath(mountpoint) != mountpoint or os.listdir(mountpoint):
        raise SystemExit("invalid FUSE mountpoint")
else:
    os.mkdir(mountpoint, 0o700)
print(target)
print(mountpoint)
`

// Retire only the exact private mount generation. A missing directory is
// success on retry; never recursively remove data or follow a symlink.
const retireMountpointScript = `import os, stat, sys
root, mountpoint = sys.argv[1:3]
name = os.path.basename(mountpoint)
if os.path.dirname(mountpoint) != root or not name.startswith("mount-") or len(name) != 38 or any(c not in "0123456789abcdef" for c in name[6:]):
    raise SystemExit("invalid mount generation")
st = os.lstat(root)
if not stat.S_ISDIR(st.st_mode) or st.st_uid != os.getuid() or st.st_mode & 0o077 or os.path.realpath(root) != root:
    raise SystemExit("invalid supervisor root")
fd = os.open(root, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW)
try:
    try:
        st = os.stat(name, dir_fd=fd, follow_symlinks=False)
    except FileNotFoundError:
        st = None
    if st is not None:
        if not stat.S_ISDIR(st.st_mode) or st.st_uid != os.getuid() or st.st_mode & 0o077 or os.path.ismount(mountpoint):
            raise SystemExit("mount generation still active or invalid")
        # rmdir also rejects a mounted or nonempty directory. No fallback.
        os.rmdir(name, dir_fd=fd)
    health = name + ".health"
    try:
        st = os.stat(health, dir_fd=fd, follow_symlinks=False)
    except FileNotFoundError:
        st = None
    if st is not None:
        if not stat.S_ISREG(st.st_mode) or st.st_uid != os.getuid() or st.st_nlink != 1 or st.st_mode & 0o077:
            raise SystemExit("invalid mount health receipt")
        os.unlink(health, dir_fd=fd)
    os.fsync(fd)
finally:
    os.close(fd)
print("RETIRED")
`

func retireMountpoint(distribution, stateRoot, mountpoint string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	raw, err := runInputTimeout(ctx, nil, 10*time.Second, "--distribution", distribution, "--exec", "/usr/bin/python3", "-I", "-S", "-c", retireMountpointScript, stateRoot, mountpoint)
	if err != nil || strings.TrimSpace(decodeOutput(raw)) != "RETIRED" {
		return errors.Join(errors.New("WSL FUSE mountpoint retirement could not be confirmed"), err)
	}
	return nil
}

func StartMountHelper(ctx context.Context, distribution, endpoint, workspace, stateRoot, token, certificatePin string) (*MountProcess, error) {
	if ctx == nil || workspace == "" || stateRoot == "" || token == "" {
		return nil, errors.New("WSL mount helper requires an authenticated authority")
	}
	prepared, err := Prepare(ctx, distribution)
	if err != nil || prepared != stateRoot {
		return nil, errors.New("WSL private ext4 mount state identity changed")
	}
	info, err := Inspect(ctx, distribution)
	if err != nil || !info.ExecutionBoundaryReady {
		return nil, errors.New("WSL FUSE execution boundary preflight is not ready")
	}
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.Hostname() != info.WSLGateway || u.Port() == "" || certificatePin == "" {
		return nil, errors.New("WSL broker endpoint does not match the private WSL gateway")
	}
	raw, digest, err := wslMountHelperBinary(info.Architecture)
	if err != nil {
		return nil, err
	}
	var nonce [16]byte
	if _, err = rand.Read(nonce[:]); err != nil {
		return nil, errors.New("cannot create WSL mount identity")
	}
	mountpoint := filepath.ToSlash(filepath.Join(stateRoot, "mount-"+hex.EncodeToString(nonce[:])))
	helperPath := filepath.ToSlash(filepath.Join(stateRoot, "aih-wsl-mount-"+digest[:16]))
	installed, err := runInputTimeout(ctx, raw, 90*time.Second, "--distribution", distribution, "--exec", "/usr/bin/python3", "-I", "-S", "-c", installMountHelperScript, helperPath, mountpoint, digest)
	if err != nil {
		return nil, errors.New("cannot install verified WSL FUSE helper")
	}
	lines := strings.Split(strings.TrimRight(decodeOutput(installed), "\r\n"), "\n")
	if len(lines) != 2 || lines[0] != helperPath || lines[1] != mountpoint {
		return nil, ErrInvalidOutput
	}
	// Installation has completed, but the helper has not started. Retain a
	// cleanup handle even if native pipe setup or process creation fails.
	unstarted := &MountProcess{Root: mountpoint, closeFn: func() error {
		return retireMountpoint(distribution, stateRoot, mountpoint)
	}}
	wsl, err := wslExecutable()
	if err != nil {
		return unstarted, err
	}
	cmd := exec.Command(wsl, "--distribution", distribution, "--exec", helperPath, "--broker", endpoint, "--broker-pin", certificatePin, "--workspace", workspace, "--mount", mountpoint, "--execution")
	cmd.SysProcAttr = &windows.SysProcAttr{HideWindow: true}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return unstarted, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return unstarted, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		_ = stdin.Close()
		return unstarted, err
	}
	if err = cmd.Start(); err != nil {
		_ = stdin.Close()
		return unstarted, errors.New("cannot start WSL FUSE helper")
	}
	reader := bufio.NewReader(stdout)
	ready := make(chan error, 1)
	go func() {
		line, readErr := reader.ReadString('\n')
		if readErr == nil && strings.TrimSpace(line) != "REMOTEFS_READY" {
			readErr = ErrInvalidOutput
		}
		ready <- readErr
		_, _ = io.Copy(io.Discard, reader)
	}()
	stderrDone := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, stderr)
		close(stderrDone)
	}()
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		<-stderrDone
		close(done)
	}()
	// Keep an owned handle even if readiness fails after dispatch. Closing
	// the host pipe is only a request; guest unmount must be confirmed.
	var closeMu sync.Mutex
	var retired bool
	process := &MountProcess{Root: mountpoint, closeFn: func() error {
		closeMu.Lock()
		defer closeMu.Unlock()
		if retired {
			return nil
		}
		_ = stdin.Close()
		select {
		case <-done:
		case <-time.After(15 * time.Second):
			return errors.New("WSL FUSE helper did not confirm unmount")
		}
		if err := retireMountpoint(distribution, stateRoot, mountpoint); err != nil {
			return err
		}
		retired = true
		return nil
	}}
	if _, err = io.WriteString(stdin, token+"\n"); err != nil {
		return process, errors.New("cannot transfer WSL broker credential")
	}
	timer := time.NewTimer(30 * time.Second)
	defer timer.Stop()
	select {
	case readyErr := <-ready:
		if readyErr != nil {
			return process, errors.New("WSL FUSE authority mount did not become ready")
		}
	case <-done:
		return process, errors.New("WSL FUSE authority helper exited before mount readiness")
	case <-timer.C:
		return process, errors.New("WSL FUSE authority mount readiness timed out")
	case <-ctx.Done():
		return process, ctx.Err()
	}
	// Readiness and exit can become observable simultaneously.
	select {
	case <-done:
		return process, errors.New("WSL FUSE authority helper exited at mount readiness")
	default:
	}
	return process, nil
}
