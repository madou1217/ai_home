package main

import (
	"context"
	"fmt"
	"os"

	"github.com/madou1217/ai_home/internal/runtime/collaboration"
)

func runCollab(ctx context.Context, args []string, rt commandRuntime) error {
	if len(args) == 0 || args[0] == "--help" || args[0] == "help" || args[0] == "-h" {
		_, err := fmt.Fprintln(rt.stdout, "aih collab catalog | init <room-directory> | enroll <room-directory> <name> <harness> <session-label> | config <membership-file> <pi|codex|dsh> | mcp <membership-file>\nLocal durable pull mailbox; no automatic execution, native attach or remote authorization.")
		return err
	}
	switch args[0] {
	case "catalog":
		if len(args) != 1 {
			return errInvalidCommand
		}
		return writeJSONDocument(rt.stdout, collaboration.Catalog())
	case "init":
		if len(args) != 2 {
			return errInvalidCommand
		}
		return collaboration.Init(ctx, args[1])
	case "enroll":
		if len(args) != 5 {
			return errInvalidCommand
		}
		s, err := collaboration.Open(ctx, args[1])
		if err != nil {
			return err
		}
		defer s.Close()
		path, err := s.Enroll(ctx, args[2], args[3], args[4])
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(rt.stdout, path)
		return err
	case "config":
		if len(args) != 3 {
			return errInvalidCommand
		}
		s, _, err := collaboration.Authenticate(ctx, args[1])
		if err != nil {
			return err
		}
		if err = s.Close(); err != nil {
			return err
		}
		executable, err := os.Executable()
		if err != nil {
			return err
		}
		return collaboration.WriteConfig(rt.stdout, args[2], executable, args[1])
	case "mcp":
		if len(args) != 2 {
			return errInvalidCommand
		}
		s, member, err := collaboration.Authenticate(ctx, args[1])
		if err != nil {
			return err
		}
		defer s.Close()
		return collaboration.ServeMCP(ctx, s, member, rt.stdin, rt.stdout)
	default:
		return errInvalidCommand
	}
}
