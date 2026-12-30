package main

import (
	"context"
	"encoding/json"
	"io"
	"path/filepath"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
	ni "github.com/madou1217/ai_home/internal/adapters/networkidentity"
)

// Two bounded canonical records on stdin: original inventory then Root policy.
// No credential, approval body or row payload is put into argv or the receipt.
func runHistoryHierarchicalRoot(ctx context.Context, args []string, r commandRuntime) error {
	if len(args) == 0 || args[0] != "history-hierarchical-root-prepare" && args[0] != "history-hierarchical-root-verify" {
		return errInvalidCommand
	}
	verify := args[0] == "history-hierarchical-root-verify"
	if !verify && len(args) != 10 || verify && len(args) != 11 {
		return errInvalidCommand
	}
	for _, pin := range args[1:4] {
		if !wire.ValidBackupDigest(pin) {
			return errInvalidCommand
		}
	}
	rootPin, first := "", 4
	if verify {
		rootPin, first = args[4], 5
		if !wire.ValidBackupDigest(rootPin) {
			return errInvalidCommand
		}
	}
	for _, path := range args[first:] {
		if !filepath.IsAbs(path) {
			return errInvalidCommand
		}
	}
	witness, found := r.lookupEnv("AIH_NETWORK_WITNESS_DIR")
	if !found || !filepath.IsAbs(witness) {
		return wire.ErrBackupWitness
	}
	raw, e := io.ReadAll(io.LimitReader(r.stdin, 65537))
	if e != nil {
		return e
	}
	if len(raw) > 65536 {
		return ni.ErrClipboardHierarchicalLimit
	}
	approval, policy, e := ni.DecodeClipboardHierarchicalRootInput(raw)
	if e != nil {
		return e
	}
	home, e := resolveAIHomeDir(r)
	if e != nil {
		return e
	}
	result, e := ni.PrepareClipboardHierarchicalRoot(ctx, filepath.Join(home, "network-fabric"), witness, args[1], args[2], args[3], rootPin, [2]string{args[first], args[first+1]}, [2]string{args[first+2], args[first+3]}, [2]string{args[first+4], args[first+5]}, approval, policy)
	if e != nil {
		return e
	}
	return json.NewEncoder(r.stdout).Encode(result)
}
