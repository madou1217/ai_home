package main

import (
	"context"
	"encoding/json"
	"path/filepath"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
	ni "github.com/madou1217/ai_home/internal/adapters/networkidentity"
)

func runHistorySegmentLeafAudit(ctx context.Context, args []string, r commandRuntime) error {
	if len(args) != 2 || !wire.ValidBackupDigest(args[1]) {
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
	result, e := ni.AuditSelectedHistoryLeaves(ctx, filepath.Join(home, "network-fabric"), required, args[1])
	if e != nil {
		return e
	}
	return json.NewEncoder(r.stdout).Encode(result)
}
