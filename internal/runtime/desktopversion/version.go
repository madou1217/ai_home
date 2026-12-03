package desktopversion

import (
	"encoding/hex"
	"encoding/json"
	"fmt"

	"github.com/madou1217/ai_home/internal/semver"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Stable release versions are encoded as three six-digit components. Unknown
// and prerelease metadata cannot evict an existing release.
func Rank(version string) uint64 {
	parts := strings.Split(strings.TrimSpace(version), ".")
	if len(parts) != 3 {
		return 0
	}
	var rank uint64
	for _, part := range parts {
		if part == "" || len(part) > 6 || (len(part) > 1 && part[0] == '0') {
			return 0
		}
		for _, r := range part {
			if r < '0' || r > '9' {
				return 0
			}
		}
		n, e := strconv.ParseUint(part, 10, 64)
		if e != nil {
			return 0
		}
		rank = rank*1000000 + n
	}
	return rank
}

// FromRoots uses existing package metadata; it never treats launch time as a version.
func FromRoots(roots ...string) uint64 {
	for _, root := range roots {
		if strings.TrimSpace(root) == "" {
			continue
		}
		for _, name := range []string{"BUILD_INFO.json", "package.json"} {
			file, e := os.Open(filepath.Join(root, name))
			if e != nil {
				continue
			}
			var m struct {
				Name    string
				Version string
			}
			e = json.NewDecoder(io.LimitReader(file, 1<<20)).Decode(&m)
			file.Close()
			if e == nil && (m.Name == "ai-home" || m.Name == "proxy.meadeo.com") {
				return Rank(m.Version)
			}
		}
	}
	return 0
}

// EmbeddedRevision is fixed by the paired Go build scripts at build time.
// It never changes when an old executable is launched again.
var EmbeddedRevision = "0"
var EmbeddedVersion = ""

// Identity is a portable, ordinal-comparable release key. SemVer precedence
// comes first, followed by the immutable build revision for equal versions.
type Identity struct {
	Version string
	Key     string
	Legacy  uint64
}

func NewIdentity(version string, revision uint64) Identity {
	version = strings.TrimSpace(version)
	if !semver.Valid(version) || len(version) > 100 {
		return Identity{}
	}
	plain := strings.SplitN(version, "+", 2)[0]
	parts := strings.SplitN(plain, "-", 2)
	core := Rank(parts[0])
	if core == 0 && parts[0] != "0.0.0" {
		return Identity{}
	}
	key := fmt.Sprintf("%018d", core)
	legacy := uint64(0)
	if len(parts) == 1 {
		key += "1"
		legacy = core
	} else {
		key += "0"
		for _, item := range strings.Split(parts[1], ".") {
			numeric := true
			for _, c := range item {
				if c < '0' || c > '9' {
					numeric = false
					break
				}
			}
			if numeric {
				key += fmt.Sprintf("1%03d%s", len(item), item)
			} else {
				key += "2" + hex.EncodeToString([]byte(item)) + "!"
			}
		}
		key += "0"
	}
	key += fmt.Sprintf("%020d", revision)
	if len(key) > 230 {
		return Identity{}
	}
	return Identity{Version: plain, Key: key, Legacy: legacy}
}

// LegacyKey maps the previous stable-only protocol to revision zero.
func LegacyKey(rank uint64) string {
	if rank == 0 || rank >= 1000000000000000000 {
		return ""
	}
	return fmt.Sprintf("%018d1%020d", rank, uint64(0))
}

func IdentityFromRoots(roots ...string) Identity {
	revision, _ := strconv.ParseUint(EmbeddedRevision, 10, 64)
	for _, root := range roots {
		if strings.TrimSpace(root) == "" {
			continue
		}
		for _, name := range []string{"BUILD_INFO.json", "package.json"} {
			file, e := os.Open(filepath.Join(root, name))
			if e != nil {
				continue
			}
			var m struct {
				Name            string
				Version         string
				DesktopRevision string `json:"desktop_revision"`
			}
			e = json.NewDecoder(io.LimitReader(file, 1<<20)).Decode(&m)
			file.Close()
			if e != nil || (m.Name != "ai-home" && m.Name != "proxy.meadeo.com") {
				continue
			}
			if name == "BUILD_INFO.json" && m.DesktopRevision != "" {
				n, e := strconv.ParseUint(m.DesktopRevision, 10, 64)
				if e != nil {
					return Identity{}
				}
				revision = n
			}
			version := m.Version
			if name == "package.json" && EmbeddedVersion != "" {
				version = EmbeddedVersion
			}
			return NewIdentity(version, revision)
		}
	}
	return NewIdentity(EmbeddedVersion, revision)
}
