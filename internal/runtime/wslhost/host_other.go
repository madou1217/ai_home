//go:build !windows

package wslhost

import (
	"context"

	"github.com/madou1217/ai_home/internal/runtime/pty"
)

func List(context.Context) ([]Distribution, error)         { return nil, ErrUnsupported }
func Inspect(context.Context, string) (RuntimeInfo, error) { return RuntimeInfo{}, ErrUnsupported }
func InspectWorkspace(context.Context, string, string, string) (RuntimeInfo, error) {
	return RuntimeInfo{}, ErrUnsupported
}

func Prepare(context.Context, string) (string, error) { return "", ErrUnsupported }
func StartMountHelper(context.Context, string, string, string, string, string, string) (*MountProcess, error) {
	return nil, ErrUnsupported
}
func Start(context.Context, ExecutionSpec) (StartResult, error) { return StartResult{}, ErrUnsupported }
func Snapshot(context.Context, ExecutionSpec, int64, int64, int) (ExecutionSnapshot, error) {
	return ExecutionSnapshot{}, ErrUnsupported
}
func Cancel(context.Context, ExecutionSpec) (ExecutionSnapshot, error) {
	return ExecutionSnapshot{}, ErrUnsupported
}

func MapWindowsPath(context.Context, string, string) (string, error) { return "", ErrUnsupported }

func StartPTY(context.Context, PTYExecutionSpec) (pty.Session, error) { return nil, ErrUnsupported }
func SnapshotPTY(context.Context, PTYExecutionSpec) (PTYSnapshot, error) {
	return PTYSnapshot{}, ErrUnsupported
}
func CancelPTY(context.Context, PTYExecutionSpec) (PTYSnapshot, error) {
	return PTYSnapshot{}, ErrUnsupported
}
func CancelPTYByID(context.Context, string, string, string) (PTYSnapshot, error) {
	return PTYSnapshot{}, ErrUnsupported
}
