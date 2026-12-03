package main

import (
	"context"
	"encoding/json"
	"path/filepath"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
	ni "github.com/madou1217/ai_home/internal/adapters/networkidentity"
)

func runClipboardWitness(ctx context.Context, args []string, r commandRuntime) error {
	init := args[0] == "witness-init"
	if init {
		if len(args) != 3 || !filepath.IsAbs(args[1]) || !wire.ValidBackupDigest(args[2]) {
			return errInvalidCommand
		}
	} else if len(args) != 1 {
		return errInvalidCommand
	}
	home, e := resolveAIHomeDir(r)
	if e != nil {
		return e
	}
	root := filepath.Join(home, "network-fabric")
	if args[0] == "witness-recovery-inspect" {
		required, found := r.lookupEnv("AIH_NETWORK_WITNESS_DIR")
		if !found || !filepath.IsAbs(required) {
			return wire.ErrBackupWitness
		}
		report, e := ni.InspectBackupRecovery(ctx, root, required)
		if e != nil {
			return e
		}
		return json.NewEncoder(r.stdout).Encode(report)
	}
	var status wire.BackupWitnessStatus
	if init {
		status, e = ni.EnrollBackupWitness(ctx, root, args[1], args[2])
	} else {
		status, e = ni.WitnessStatus(ctx, root)
	}
	if e != nil {
		return e
	}
	return json.NewEncoder(r.stdout).Encode(status)
}

func openNetworkStore(ctx context.Context, root string, r commandRuntime) (*ni.Store, error) {
	if path, found := r.lookupEnv("AIH_NETWORK_WITNESS_DIR"); found {
		return ni.OpenWithRequiredWitness(ctx, root, path)
	}
	return ni.Open(ctx, root)
}
