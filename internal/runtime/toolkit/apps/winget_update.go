package apps

import (
	"context"

	"github.com/madou1217/ai_home/internal/runtime/toolkit/environment"
)

// WinGet returns APPINSTALLER_CLI_ERROR_UPDATE_NOT_APPLICABLE for an
// already-current package. Accept it only for the pinned Codex registration
// when the executable still launches at the version recorded by WinGet.
func verifiedWinGetCodexNoUpdate(ctx context.Context, target *InstallTarget, plan LifecyclePlan, opts Options, result environment.RunResult) bool {
	if target.Provider != "codex" || target.Kind != "cli" || target.Action != "update" || opts.InstallMethod != "winget" ||
		plan.ID != "winget_update" || opts.InstallSourcePath == "" || result.ExitCode == nil || result.SpawnFailed || result.TimedOut || ctx.Err() != nil {
		return false
	}
	code := int64(*result.ExitCode)
	if code != wingetNoUpdatePos && code != wingetNoUpdateNeg {
		return false
	}
	opts.winInstallFacts = nil
	for _, item := range ScanAppInstallations(ctx, target.Provider, target.Kind, opts) {
		if item.Method == "winget" && (item.Scope == "user" || item.Scope == "machine") && equalSourceEntry(item.Path, opts.InstallSourcePath, opts) &&
			item.Version != "" && (opts.InstallVersion == "" || opts.InstallVersion == item.Version) {
			return probeCLILifecycleVersion(ctx, item.Path, opts) == item.Version
		}
	}
	return false
}
