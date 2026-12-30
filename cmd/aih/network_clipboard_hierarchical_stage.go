package main

import (
	"context"
	"encoding/json"
	"path/filepath"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
	ni "github.com/madou1217/ai_home/internal/adapters/networkidentity"
)

func runHistoryHierarchicalStage(ctx context.Context, args []string, r commandRuntime) error {
	verify := len(args) > 0 && args[0] == "history-hierarchical-stage-verify"
	if !verify && len(args) != 4 || verify && len(args) != 5 || !wire.ValidBackupDigest(args[1]) {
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
	var result ni.ClipboardHierarchicalStageResult
	if verify {
		result, e = ni.VerifyStagedHistoryMaterial(ctx, root, required, args[1], args[2], args[3], args[4])
	} else {
		result, e = ni.StageSelectedHistoryMaterial(ctx, root, required, args[1], args[2], args[3])
	}
	if e != nil {
		return e
	}
	return json.NewEncoder(r.stdout).Encode(result)
}
