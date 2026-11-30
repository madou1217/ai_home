// Package workspaceexec defines provider-neutral terminal capabilities.
// Implementations live at the workspace authority boundary, not in a
// particular Agent, Harness or wire-protocol adapter.
package workspaceexec

import "context"

// TerminalSpec is the portable command request used by protocol adapters.
// It is not a shell script or permission grant; the authority host owns
// path mapping, environment policy and approval.
type TerminalSpec struct {
	Command         string
	Args            []string
	Cwd             string
	Env             []string
	OutputByteLimit *int64
}

type TerminalOutput struct {
	Output    string
	Truncated bool
	ExitCode  *int64
	Signal    string
}

type TerminalExit struct {
	ExitCode *int64
	Signal   string
}

type TerminalHost interface {
	Create(ctx context.Context, spec TerminalSpec) (string, error)
	Output(ctx context.Context, terminalID string) (TerminalOutput, error)
	Wait(ctx context.Context, terminalID string) (TerminalExit, error)
	Kill(ctx context.Context, terminalID string) error
	Release(ctx context.Context, terminalID string) error
}
