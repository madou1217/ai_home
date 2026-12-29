//go:build darwin

package webuiopenappapi

import (
	"os/exec"
	"path/filepath"
	"syscall"

	"github.com/madou1217/ai_home/internal/runtime/tccspawn"
)

// buildDetachedCommand controls macOS TCC responsibility for detached children
// spawned by the server on behalf of WebUI "Open App" / client terminal actions:
//   - osascript intentionally inherits AI Home.app responsibility so Automation
//     (Apple Events) grants attach to the single canonical AI Home.app entry,
//     never to /usr/bin/osascript path rows. (Setsid would break inheritance.)
//   - open hands off via LaunchServices so the target .app owns its TCC identity.
//   - every other detached binary (inner .app executables, shells) launches via
//     tccspawn disclaim so external app prompts never attach to AIH.
func buildDetachedCommand(spec SpawnSpec) *exec.Cmd {
	base := filepath.Base(spec.File)
	switch base {
	case "osascript":
		exe := spec.File
		if exe == "osascript" {
			exe = "/usr/bin/osascript"
		}
		cmd := exec.Command(exe, spec.Args...)
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: false}
		return cmd
	case "open":
		exe := spec.File
		if exe == "open" {
			exe = "/usr/bin/open"
		}
		cmd := exec.Command(exe, spec.Args...)
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: false}
		return cmd
	default:
		cmd := tccspawn.Command(spec.File, spec.Args...)
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: false}
		return cmd
	}
}
