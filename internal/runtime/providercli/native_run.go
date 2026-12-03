package providercli

import (
	"fmt"
	"time"

	"github.com/madou1217/ai_home/application/providerlaunch"
	"github.com/madou1217/ai_home/internal/runtime/nativeagentrun"
)

// Native association is optional analytics. Failed receipt creation must not
// block the user's native CLI, nor propagate an unregistered identifier.
func (runner *Runner) withNativeRun(spec providerlaunch.LaunchSpec) *Runner {
	clone := *runner
	clone.nativeRunID = ""
	clone.nativeRunAccount = ""
	if runner.aiHomeDir == "" || !spec.AccountRef().IsValid() ||
		(spec.ProviderID() != "codex" && spec.ProviderID() != "claude") {
		return &clone
	}
	id, err := newAgentRunID()
	if err == nil {
		err = nativeagentrun.Register(runner.aiHomeDir, id, spec.ProviderID(), spec.AccountRef().String(), time.Now())
	}
	if err != nil {
		_, _ = fmt.Fprintln(runner.stderr, "[aih] native run association unavailable")
		return &clone
	}
	clone.nativeRunID = id
	clone.nativeRunAccount = spec.AccountRef().String()
	_, _ = fmt.Fprintf(runner.stderr, "[aih] native run: %s (session association)\n", id)
	return &clone
}

// Applied after caller overrides: nested managed launches cannot inherit an
// outer run. The native app-server also needs the marker before its hooks run.
func (runner *Runner) nativeRunEnvironment(env []string) []string {
	env = unsetEnvironmentValue(env, nativeagentrun.Env)
	if runner.nativeRunID == "" {
		return env
	}
	env = setEnvironmentValue(env, "AIH_PROVIDER_ACCOUNT_REF", runner.nativeRunAccount)
	return setEnvironmentValue(env, nativeagentrun.Env, runner.nativeRunID)
}
