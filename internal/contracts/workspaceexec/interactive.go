package workspaceexec

import (
	"context"
	"time"
)

// InteractiveTerminal represents exactly one live authority terminal.
// Adapters must not substitute provider task IDs for this handle or
// claim that a new process reattaches to an old shell.
type PTYSize struct{ Rows, Cols uint16 }
type PTYFrame struct {
	Data                        []byte
	Dropped, Incomplete, Exited bool
	ExitCode                    int
}
type InteractiveTerminal interface {
	Read(context.Context, time.Duration) (PTYFrame, error)
	Write(context.Context, []byte) error
	Resize(context.Context, PTYSize) error
	Close(context.Context) error
}
