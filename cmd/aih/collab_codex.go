package main

import (
	"context"
	"os"

	"github.com/madou1217/ai_home/internal/adapters/collaborationcodex"
	"github.com/madou1217/ai_home/internal/runtime/collaboration"
)

func runCollabCodex(ctx context.Context, args []string, rt commandRuntime) error {
	if len(args) != 4 {
		return errInvalidCommand
	}
	s, m, err := collaboration.Authenticate(ctx, args[0])
	if err != nil {
		return err
	}
	defer s.Close()
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	endpoint, err := collaborationcodex.New(exe, args[1], args[2], args[3])
	if err != nil {
		return err
	}
	return s.BridgeManaged(ctx, m, endpoint, rt.stdout)
}
