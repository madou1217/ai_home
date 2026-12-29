package autostart

import (
	"encoding/xml"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/desktopbuild"
)

// macTCCAppExecutable is the single canonical AI Home.app executable for every
// macOS launchd job. Using options.HostHome (never the per-home AIH_HOME_DIR)
// keeps isolated test homes from registering extra TCC wrapper paths.
func macTCCAppExecutable(options Options) string {
	return desktopbuild.MacTCCAppExecutable(desktopbuild.CanonicalMacTCCAppBundle(options.HostHome))
}

// unwrapManagedServiceArgs strips historical AIH service wrappers by argv shape
// (not by checking whether the wrapper file still exists on disk), so stop,
// uninstall and ownership checks keep working after an old wrapper is removed.
func unwrapManagedServiceArgs(args []string) []string {
	if len(args) >= 3 &&
		strings.HasSuffix(filepath.ToSlash(args[0]), "/AI Home.app/Contents/MacOS/ai-home") &&
		args[1] == "--service" && args[2] == "--" {
		return append([]string(nil), args[3:]...)
	}
	if len(args) >= 3 && filepath.Base(args[0]) == "aih-launch" && args[1] == "--" && filepath.IsAbs(args[2]) {
		return append([]string(nil), args[2:]...)
	}
	return args
}

func targetSupportsExitWithParent(server string) bool {
	// aih-server scans raw os.Args for --exit-with-parent. Proxy serve args already
	// carry --exit-with-parent themselves; workspace connect and clipboard do not
	// accept this flag, so never append it blindly for them.
	return strings.HasPrefix(filepath.Base(server), "aih-server")
}

// launchdProgramArgsDiffer reports whether an installed launchd plist still
// enters through a legacy wrapper (aih-launch) or bare binary instead of the
// canonical AI Home.app --service wrapper. Plists already using AI Home.app are
// left untouched so restart can keep using in-place kickstart.
func launchdProgramArgsDiffer(options Options) bool {
	if runtime.GOOS != "darwin" || strings.TrimSpace(options.ServerBinary) == "" {
		return false
	}
	raw, err := os.ReadFile(plistPath(options))
	if err != nil {
		return false
	}
	current, ok := readPlistProgramArguments(raw)
	if !ok || len(current) == 0 {
		return true
	}
	wantApp := macTCCAppExecutable(options)
	if current[0] == wantApp {
		return len(current) < 3 || current[1] != "--service" || current[2] != "--"
	}
	// For non-server labels we can only rewrite the job when the caller supplied
	// the full command arguments (InstallWithMode would otherwise invent defaults).
	if options.Label != DefaultLabel && options.Role != RoleServer && len(options.Args) == 0 {
		return false
	}
	return true
}

func readPlistProgramArguments(raw []byte) ([]string, bool) {
	decoder := xml.NewDecoder(strings.NewReader(string(raw)))
	for {
		tok, err := decoder.Token()
		if err != nil {
			return nil, false
		}
		se, ok := tok.(xml.StartElement)
		if !ok || se.Name.Local != "key" {
			continue
		}
		var key string
		if err := decoder.DecodeElement(&key, &se); err != nil || strings.TrimSpace(key) != "ProgramArguments" {
			continue
		}
		for {
			next, err := decoder.Token()
			if err != nil {
				return nil, false
			}
			if elem, isStart := next.(xml.StartElement); isStart {
				if elem.Name.Local != "array" {
					_ = decoder.Skip()
					return nil, false
				}
				var items []string
				for {
					inner, err := decoder.Token()
					if err != nil {
						return nil, false
					}
					if end, isEnd := inner.(xml.EndElement); isEnd && end.Name.Local == "array" {
						return items, len(items) > 0
					}
					if child, isStart := inner.(xml.StartElement); isStart {
						if child.Name.Local == "string" {
							var value string
							if err := decoder.DecodeElement(&value, &child); err != nil {
								return nil, false
							}
							items = append(items, value)
						} else if err := decoder.Skip(); err != nil {
							return nil, false
						}
					}
				}
			}
		}
	}
}
