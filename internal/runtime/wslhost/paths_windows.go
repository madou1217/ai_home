//go:build windows

package wslhost

import (
	"context"
	"errors"
	"path"
	"strings"
)

const verifyDrvFSScript = `set -eu
for p in "$1" "$2"; do
  [ -d "$p" ] || exit 41
  resolved=$(/usr/bin/realpath -e -- "$p")
  [ "$resolved" = "$p" ] || exit 42
  filesystem=$(/usr/bin/stat -f -c %T -- "$p")
  device=$(/usr/bin/stat -c %d -- "$p")
  printf '%s|%s|%s\n' "$resolved" "$filesystem" "$device"
done
`

func linuxAbsolute(name string) bool {
	return strings.HasPrefix(name, "/") && !strings.ContainsAny(name, "\x00\r\n") && path.Clean(name) == name
}
func linuxWithin(root, name string) bool {
	return root == name || strings.HasPrefix(name, strings.TrimSuffix(root, "/")+"/")
}
func linuxDisjoint(a, b string) bool { return !linuxWithin(a, b) && !linuxWithin(b, a) }

func VerifyDrvFSPaths(ctx context.Context, distribution, windowsRoot, windowsState string) (WorkspacePaths, error) {
	var out WorkspacePaths
	distributions, err := List(ctx)
	if err != nil {
		return out, err
	}
	found := false
	for _, item := range distributions {
		if item.Name == distribution && item.Version == 2 {
			found = true
			break
		}
	}
	if !found {
		return out, errors.New("DrvFS execution requires an installed WSL2 distribution")
	}
	rootRaw, err := run(ctx, "--distribution", distribution, "--exec", "/usr/bin/wslpath", "-a", "-u", windowsRoot)
	if err != nil {
		return out, err
	}
	stateRaw, err := run(ctx, "--distribution", distribution, "--exec", "/usr/bin/wslpath", "-a", "-u", windowsState)
	if err != nil {
		return out, err
	}
	root := strings.TrimRight(decodeOutput(rootRaw), "\r\n")
	state := strings.TrimRight(decodeOutput(stateRaw), "\r\n")
	if !linuxAbsolute(root) || !linuxAbsolute(state) || root == "/" || state == "/" {
		return out, errors.New("WSL path conversion returned an unsafe path")
	}
	if !linuxDisjoint(root, state) {
		return out, errors.New("WSL state directory must be outside the exported root")
	}
	raw, err := run(ctx, "--distribution", distribution, "--exec", "/bin/sh", "-c", verifyDrvFSScript, "aih-wsl-paths", root, state)
	if err != nil {
		return out, err
	}
	lines := strings.Split(strings.TrimRight(decodeOutput(raw), "\r\n"), "\n")
	if len(lines) != 2 {
		return out, ErrInvalidOutput
	}
	type entry struct{ root, fs, dev string }
	parse := func(line string) (entry, error) {
		parts := strings.Split(line, "|")
		if len(parts) != 3 || !linuxAbsolute(parts[0]) || parts[1] == "" || parts[2] == "" {
			return entry{}, ErrInvalidOutput
		}
		return entry{parts[0], parts[1], parts[2]}, nil
	}
	r, err := parse(lines[0])
	if err != nil {
		return out, err
	}
	s, err := parse(lines[1])
	if err != nil {
		return out, err
	}
	if r.root != root || s.root != state || r.fs != "9p" || s.fs != "9p" || r.dev != s.dev {
		return out, errors.New("Windows workspace and private state are not on the same WSL DrvFS mount")
	}
	out = WorkspacePaths{Root: root, State: state, Filesystem: r.fs, Device: r.dev}
	return out, nil
}

const workspaceBindProbeScript = `set -eu
root=$1
/usr/bin/bwrap --unshare-all --unshare-user --unshare-pid --unshare-net --disable-userns --die-with-parent --clearenv --cap-drop ALL --ro-bind /usr /usr --symlink usr/bin /bin --symlink usr/lib /lib --symlink usr/lib64 /lib64 --proc /proc --dev /dev --tmpfs /tmp --dir /workspace --bind "$root" /workspace --chdir /workspace -- /bin/sh -c 'test -d /workspace && test -r /workspace && test -w /workspace'
printf 'ok\n'
`

func MapWindowsPath(ctx context.Context, distribution, windowsPath string) (string, error) {
	if strings.TrimSpace(windowsPath) == "" || strings.ContainsAny(windowsPath, "\x00\r\n") {
		return "", errors.New("invalid Windows path")
	}
	raw, err := run(ctx, "--distribution", distribution, "--exec", "/usr/bin/wslpath", "-a", "-u", windowsPath)
	if err != nil {
		return "", err
	}
	mapped := strings.TrimRight(decodeOutput(raw), "\r\n")
	if !linuxAbsolute(mapped) {
		return "", ErrInvalidOutput
	}
	verify := `set -eu
p=$1
[ -d "$p" ] || exit 121
resolved=$(/usr/bin/realpath -e -- "$p")
[ "$resolved" = "$p" ] || exit 122
printf '%s\n' "$resolved"
`
	check, err := run(ctx, "--distribution", distribution, "--exec", "/bin/sh", "-c", verify, "aih-wsl-map", mapped)
	if err != nil {
		return "", err
	}
	if strings.TrimRight(decodeOutput(check), "\r\n") != mapped {
		return "", ErrInvalidOutput
	}
	return mapped, nil
}
