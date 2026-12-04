package main

import (
	"context"
	"encoding/json"
	"fmt"
	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
	ni "github.com/madou1217/ai_home/internal/adapters/networkidentity"
	"path/filepath"
)

func runIdentitySchemaFence(ctx context.Context, args []string, r commandRuntime) error {
	enable := args[0] == "schema-fence-enable"
	if enable {
		if len(args) != 2 || !wire.ValidBackupDigest(args[1]) {
			return errInvalidCommand
		}
	} else if len(args) != 1 {
		return errInvalidCommand
	}
	required, found := r.lookupEnv("AIH_NETWORK_WITNESS_DIR")
	if !found || !filepath.IsAbs(required) {
		return wire.ErrBackupWitness
	}
	home, e := resolveAIHomeDir(r)
	if e != nil {
		return e
	}
	root := filepath.Join(home, "network-fabric")
	var result wire.IdentitySchemaFenceStatus
	if enable {
		result, e = ni.EnableIdentitySchemaFence(ctx, root, required, args[1])
	} else {
		result, e = ni.IdentitySchemaFenceStatus(ctx, root, required)
	}
	if e != nil {
		return e
	}
	if e = json.NewEncoder(r.stdout).Encode(result); e != nil && result.Changed {
		return fmt.Errorf("network_identity_schema_fence_committed_report_failed: fence committed; inspect schema-fence-status, do not downgrade or retry blindly: %w", e)
	}
	return e
}
