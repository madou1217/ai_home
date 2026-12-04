package main

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strconv"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
	ni "github.com/madou1217/ai_home/internal/adapters/networkidentity"
)

func runClipboardWitness(ctx context.Context, args []string, r commandRuntime) error {
	init := args[0] == "witness-init"
	recoverRuntime := args[0] == "witness-recover-runtime"
	recoverAdmission := args[0] == "witness-recover-admission"
	if init {
		if len(args) != 3 || !filepath.IsAbs(args[1]) || !wire.ValidBackupDigest(args[2]) {
			return errInvalidCommand
		}
	} else if recoverAdmission || recoverRuntime {
		if len(args) != 2 {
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
	if recoverAdmission || recoverRuntime {
		revision, e := strconv.ParseInt(args[1], 10, 64)
		if e != nil || revision <= 1 || strconv.FormatInt(revision, 10) != args[1] {
			return errInvalidCommand
		}
		required, found := r.lookupEnv("AIH_NETWORK_WITNESS_DIR")
		if !found || !filepath.IsAbs(required) {
			return wire.ErrBackupWitness
		}
		if recoverRuntime {
			report, e := ni.RecoverInterruptedRuntime(ctx, root, required, revision)
			if e != nil {
				return e
			}
			return json.NewEncoder(r.stdout).Encode(report)
		}
		report, e := ni.RecoverInterruptedAdmission(ctx, root, required, revision)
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
	path, found := r.lookupEnv("AIH_NETWORK_WITNESS_DIR")
	runtimeWitness, _ := r.lookupEnv("AIH_NETWORK_RUNTIME_WITNESS")
	if runtimeWitness != "" && runtimeWitness != "0" && runtimeWitness != "1" {
		return nil, wire.ErrBackupWitness
	}
	index, e := ni.ParseReceiptIndexConfig(r.lookupEnv)
	if e != nil {
		return nil, e
	}
	if index != nil {
		if runtimeWitness != "1" || !found || !filepath.IsAbs(path) {
			return nil, ni.ErrReceiptIndex
		}
		return ni.OpenWithRuntimeReceiptIndex(ctx, root, path, *index)
	}
	if runtimeWitness == "1" {
		if !found || !filepath.IsAbs(path) {
			return nil, wire.ErrBackupWitness
		}
		return ni.OpenWithRuntimeWitness(ctx, root, path)
	}
	if found {
		return ni.OpenWithRequiredWitness(ctx, root, path)
	}
	return ni.Open(ctx, root)
}
