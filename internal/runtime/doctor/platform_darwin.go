//go:build darwin

package doctor

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"golang.org/x/sys/unix"
)

func checkPlatformWorkspaceReadiness(_ context.Context, aiHome string) CheckResult {
	res := CheckResult{
		ID:       "workspace.fuse_sandbox",
		Category: "workspace",
		Name:     "Workspace Connector / APFS & Sandbox",
		Status:   StatusPass,
	}
	var st unix.Statfs_t
	fsType := "unknown"
	probePath := aiHome
	if _, err := os.Stat(probePath); err != nil {
		probePath = "/"
	}
	if err := unix.Statfs(probePath, &st); err == nil {
		buf := make([]byte, 0, len(st.Fstypename))
		for _, c := range st.Fstypename {
			if c == 0 {
				break
			}
			buf = append(buf, byte(c))
		}
		if len(buf) > 0 {
			fsType = string(buf)
		}
	}
	sandboxOK := false
	if _, err := exec.LookPath("sandbox-exec"); err == nil {
		sandboxOK = true
	}
	fuseBackend := "none"
	for _, candidate := range []struct {
		name string
		path string
	}{
		{"fuse-t", "/usr/local/lib/libfuse-t.dylib"},
		{"fuse-t-arm64", "/opt/homebrew/lib/libfuse-t.dylib"},
		{"macfuse", "/Library/Filesystems/macfuse.fs"},
	} {
		if _, err := os.Stat(candidate.path); err == nil {
			fuseBackend = candidate.name
			break
		}
	}
	res.Details = map[string]any{
		"filesystem":  fsType,
		"apfs":        strings.EqualFold(fsType, "apfs"),
		"sandboxExec": sandboxOK,
		"fuseBackend": fuseBackend,
	}
	if !strings.EqualFold(fsType, "apfs") {
		res.Status = StatusWarn
		res.Summary = fmt.Sprintf("filesystem=%s (non-APFS), sandbox-exec=%t, fuse=%s", fsType, sandboxOK, fuseBackend)
		res.Remediation = "Use an APFS volume for native workspace clone/snapshot operations on macOS."
		return res
	}
	if !sandboxOK {
		res.Status = StatusWarn
		res.Summary = fmt.Sprintf("APFS ready, sandbox-exec missing, fuse=%s", fuseBackend)
		res.Remediation = "Verify /usr/bin/sandbox-exec is available for isolated remote command execution."
		return res
	}
	res.Summary = fmt.Sprintf("APFS ready, sandbox-exec available, fuse=%s", fuseBackend)
	return res
}
