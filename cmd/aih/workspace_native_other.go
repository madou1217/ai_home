//go:build !linux

package main

import (
	"context"
	"errors"
)

func runWorkspaceNative(context.Context, []string, commandRuntime) error {
	return errors.New("native AGY workspace runner requires Linux FUSE; use workspace connect --native on the authority")
}
