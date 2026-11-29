package main

import (
	"context"
	"os"

	"github.com/madou1217/ai_home/internal/runtime/collaboration"
)

func runCollabClaude(ctx context.Context, args []string, rt commandRuntime) error {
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
	return s.BridgeClaude(ctx, m, collaboration.ClaudeBridgeOptions{Executable: exe, Membership: args[0], Account: args[1], Model: args[2], Directory: args[3], Output: rt.stdout, Diagnostics: rt.stderr})
}
