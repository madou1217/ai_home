//go:build linux

package managementops

import (
	"os"
	"strconv"
	"strings"
)

func detectPlatformFacts() (family, name, version string, memTotal uint64) {
	family = "linux"
	name = "Linux"
	if raw, err := os.ReadFile("/etc/os-release"); err == nil {
		fields := map[string]string{}
		for _, line := range strings.Split(string(raw), "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			k, v, ok := strings.Cut(line, "=")
			if !ok {
				continue
			}
			fields[strings.TrimSpace(k)] = strings.Trim(strings.TrimSpace(v), `"'`)
		}
		if pretty := fields["PRETTY_NAME"]; pretty != "" {
			name = pretty
		} else if n := fields["NAME"]; n != "" {
			name = n
		}
		version = fields["VERSION_ID"]
		id := strings.ToLower(fields["ID"])
		switch {
		case strings.Contains(id, "ubuntu"):
			family = "ubuntu"
		case strings.Contains(id, "debian"):
			family = "debian"
		case strings.Contains(id, "fedora"):
			family = "fedora"
		case strings.Contains(id, "arch"):
			family = "arch"
		case strings.Contains(id, "alpine"):
			family = "alpine"
		case strings.Contains(id, "centos") || strings.Contains(id, "rhel") || strings.Contains(id, "rocky") || strings.Contains(id, "alma"):
			family = "rhel"
		default:
			family = "linux"
		}
	}
	if raw, err := os.ReadFile("/proc/meminfo"); err == nil {
		for _, line := range strings.Split(string(raw), "\n") {
			if strings.HasPrefix(line, "MemTotal:") {
				parts := strings.Fields(line)
				if len(parts) >= 2 {
					if kb, err := strconv.ParseUint(parts[1], 10, 64); err == nil {
						memTotal = kb * 1024
					}
				}
				break
			}
		}
	}
	return family, name, version, memTotal
}
