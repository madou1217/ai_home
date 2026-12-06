//go:build !darwin && !linux && !windows

package doctor

import "context"

func checkPlatformWorkspaceReadiness(_ context.Context, _ string) CheckResult {
	return CheckResult{
		ID:          "workspace.fuse_sandbox",
		Category:    "workspace",
		Name:        "Workspace Connector / FUSE & Sandbox",
		Status:      StatusWarn,
		Summary:     "platform FUSE/sandbox probe not implemented for this OS",
		Remediation: "Verify local FUSE and process sandbox prerequisites manually.",
	}
}
