//go:build !linux

package main

import (
	"context"
	"errors"
)

func runWorkspacePTYAttachment(ctx context.Context, args []string, runtime commandRuntime) error {
	return errors.New("durable PTY attachment controller currently requires Linux; explicit cursor-oriented PTY commands remain available")
}
