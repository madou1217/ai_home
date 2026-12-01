//go:build windows

package wslhost

import (
	"context"
	"errors"
	"path"
	"strconv"
	"strings"
)

const resolveExecutableScript = `set -eu
name=$1
for base in /usr/bin /bin /usr/sbin /sbin; do
  candidate="$base/$name"
  [ -f "$candidate" ] && [ -x "$candidate" ] || continue
  resolved=$(/usr/bin/realpath -e -- "$candidate") || continue
  case "$resolved" in /usr/bin/*|/usr/sbin/*) ;; *) continue;; esac
  uid=$(/usr/bin/stat -c %u -- "$resolved")
  mode=$(/usr/bin/stat -c %a -- "$resolved")
  kind=$(/usr/bin/stat -c %F -- "$resolved")
  printf '%s|%s|%s|%s\n' "$resolved" "$uid" "$mode" "$kind"
  exit 0
done
exit 52
`

func ExecutablePath() (string, error) { return wslExecutable() }

func ResolveExecutable(ctx context.Context, distribution, name string) (string, error) {
	if name == "" || strings.ContainsAny(name, "/\\\x00\r\n|") {
		return "", errors.New("invalid WSL executable name")
	}
	raw, err := run(ctx, "--distribution", distribution, "--exec", "/bin/sh", "-c", resolveExecutableScript, "aih-resolve", name)
	if err != nil {
		return "", err
	}
	line := strings.TrimRight(decodeOutput(raw), "\r\n")
	parts := strings.Split(line, "|")
	if len(parts) != 4 || !strings.HasPrefix(parts[0], "/usr/bin/") && !strings.HasPrefix(parts[0], "/usr/sbin/") || parts[1] != "0" || parts[3] != "regular file" {
		return "", errors.New("WSL executable is outside trusted system paths")
	}
	mode, err := strconv.ParseUint(parts[2], 8, 32)
	if err != nil || mode&0111 == 0 || mode&0022 != 0 {
		return "", errors.New("WSL executable permissions are not trusted")
	}
	resolved := path.Clean(parts[0])
	if resolved != parts[0] {
		return "", errors.New("WSL executable path is not canonical")
	}
	return resolved, nil
}
