package main

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/madou1217/ai_home/internal/adapters/collaborationapi"
	"github.com/madou1217/ai_home/internal/runtime/collaboration"
)

// The explicit operator-only bridge accepts a private key file, never an MCP
// parameter, and does not pass its management key to a native agent.
func runCollabCanonical(ctx context.Context, args []string, rt commandRuntime) error {
	if len(args) != 4 && !(len(args) == 5 && args[4] == "--watch") {
		return fmt.Errorf("usage: aih collab canonical-bridge <membership-file> <canonical-session-id> <loopback-origin> <management-key-file> [--watch]")
	}
	s, member, err := collaboration.Authenticate(ctx, args[0])
	if err != nil {
		return err
	}
	defer s.Close()
	key, err := readManagementKeyFile(args[3])
	if err != nil {
		return err
	}
	client, err := collaborationapi.New(args[2], key)
	if err != nil {
		return err
	}
	defer client.Close()
	encoder := json.NewEncoder(rt.stdout)
	return s.BridgeCanonical(ctx, member, args[1], client, len(args) == 5, func(delivery collaboration.CanonicalDelivery) error { return encoder.Encode(delivery) })
}
