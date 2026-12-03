// Package pty is the platform-neutral PTY boundary for interactive provider
// processes. Platform files own the actual terminal implementation.
package pty

import (
	"context"
	"errors"
	"io"
	"os"
)

// ErrTerminationUnconfirmed means Wait could not prove the owned process family exited.
var ErrTerminationUnconfirmed = errors.New("terminal process termination unconfirmed")

// ErrOutputIncomplete means the process may be reaped but its transcript is incomplete.
var ErrOutputIncomplete = errors.New("terminal output incomplete")

type Size struct {
	Rows uint16
	Cols uint16
}

type Spec struct {
	// ExtraFiles are optional Unix-only inherited lifetime handles.
	ExtraFiles []*os.File
	Identity   string
	TimeoutMS  int
	Path       string
	Args       []string
	Env        []string
	Dir        string
	Size       Size
}

type Session interface {
	io.ReadWriteCloser
	Resize(Size) error
	Wait() error
}

type Starter interface {
	Start(context.Context, Spec) (Session, error)
}
