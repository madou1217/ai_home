//go:build linux

package doctor

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

func checkPlatformWorkspaceReadiness(_ context.Context, _ string) CheckResult {
	res := CheckResult{
		ID:       "workspace.fuse_sandbox",
		Category: "workspace",
		Name:     "Workspace Connector / FUSE & Bubblewrap",
		Status:   StatusPass,
	}
	devFuse := false
	devFuseRW := false
	if _, err := os.Stat("/dev/fuse"); err == nil {
		devFuse = true
		if f, oErr := os.OpenFile("/dev/fuse", os.O_RDWR, 0); oErr == nil {
			devFuseRW = true
			_ = f.Close()
		}
	}
	fusermountPath, fmErr := exec.LookPath("fusermount3")
	if fmErr != nil {
		fusermountPath, fmErr = exec.LookPath("fusermount")
	}
	bwrapPath, bwErr := exec.LookPath("bwrap")

	res.Details = map[string]any{
		"devFuse":    devFuse,
		"devFuseRW":  devFuseRW,
		"fusermount": fusermountPath,
		"bwrap":      bwrapPath,
	}

	var missing []string
	var hints []string
	if !devFuse {
		missing = append(missing, "/dev/fuse missing")
		hints = append(hints, "load fuse kernel module (sudo modprobe fuse)")
	} else if !devFuseRW {
		missing = append(missing, "/dev/fuse not R/W")
		hints = append(hints, "grant /dev/fuse access (sudo usermod -aG fuse $USER)")
	}
	if fmErr != nil {
		missing = append(missing, "fusermount3 missing")
		hints = append(hints, "install fuse3 (sudo apt-get install -y fuse3)")
	}
	if bwErr != nil {
		missing = append(missing, "bwrap missing")
		hints = append(hints, "install bubblewrap (sudo apt-get install -y bubblewrap)")
	}
	if len(missing) > 0 {
		res.Status = StatusWarn
		res.Summary = "degraded: " + strings.Join(missing, ", ")
		res.Remediation = strings.Join(hints, "; ")
		return res
	}
	res.Summary = fmt.Sprintf("/dev/fuse R/W, %s, %s ready", fusermountPath, bwrapPath)
	return res
}
