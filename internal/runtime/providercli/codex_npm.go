package providercli

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/codexruntime"
)

// The CLI selected through a JS package must also work after the installation
// tool exits. Resolve its verified, exactly matching payload directly on every
// platform; CreateProcess on Windows cannot execute npm's command shims.
func resolveCodexNPMEntry(entry string) (string, error) {
	if codexruntime.NativeExecutable(entry) {
		return entry, nil
	}
	pkg := ""
	if filepath.Base(filepath.Dir(entry)) == "bin" && strings.EqualFold(filepath.Base(entry), "codex.js") {
		pkg = filepath.Dir(filepath.Dir(entry))
	} else if runtime.GOOS == "windows" {
		// The only supported non-native Windows entry is a global shim beside
		// its package directory, or the declared JS entry handled above.
		name := strings.ToLower(filepath.Base(entry))
		if name == "codex.cmd" || name == "codex.ps1" || name == "codex.bat" || name == "codex" {
			pkg = filepath.Join(filepath.Dir(entry), "node_modules", "@openai", "codex")
		}
	} else {
		return entry, nil
	}
	if pkg != "" {
		if _, err := os.Stat(filepath.Join(pkg, "package.json")); err == nil {
			native, err := codexruntime.NativeFromPackageDir(pkg)
			if err == nil {
				return native, nil
			}
			return "", codexHookError(CodeCodexOfficialCLIMissing, entry, "Codex npm 平台包缺失或与主包版本不一致", err)
		}
	}
	return "", codexHookError(CodeCodexHookUntrusted, entry, "Codex CLI is neither a native executable nor a recognized official npm entry", nil)
}
