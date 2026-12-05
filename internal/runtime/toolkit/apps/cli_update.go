package apps

import "context"

// CLIUpdateResult reports the executable actually selected after verification.
type CLIUpdateResult struct {
	CLIPath       string
	BeforeVersion string
	Version       string
}

// UpdateCLI runs the existing official lifecycle plans synchronously. Unlike a
// WebUI job, the invoking terminal owns cancellation and waits for its children.
// No account projection, gateway connection or server config is required.
func UpdateCLI(ctx context.Context, provider string, opts Options, proxyActive bool, progress func(string)) (CLIUpdateResult, error) {
	return runCLILifecycle(ctx, provider, "update", opts, proxyActive, progress)
}
