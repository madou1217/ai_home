package main

import (
	"context"
	"encoding/json"
	"io"
	"path/filepath"

	"github.com/google/uuid"
	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
	ni "github.com/madou1217/ai_home/internal/adapters/networkidentity"
)

// Exact original inventory/policy input; no free-form SQL, live mutation,
// credentials, hidden latest-root lookup or implicit operation ID.
func runHistoryHierarchicalImportSource(ctx context.Context, args []string, r commandRuntime) error {
	if len(args) != 13 || args[0] != "history-hierarchical-import-source-predict" {
		return errInvalidCommand
	}
	for _, d := range args[1:5] {
		if !wire.ValidBackupDigest(d) {
			return errInvalidCommand
		}
	}
	id, e := uuid.Parse(args[5])
	if e != nil || id.String() != args[5] || id == uuid.Nil {
		return errInvalidCommand
	}
	for _, p := range args[6:] {
		if !filepath.IsAbs(p) {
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
	result, e := ni.PredictClipboardHierarchicalImportSource(ctx, filepath.Join(home, "network-fabric"), witness, args[1], args[2], args[3], args[4], args[5], [2]string{args[6], args[7]}, [2]string{args[8], args[9]}, [2]string{args[10], args[11]}, args[12], approval, policy)
	if e != nil {
		return e
	}
	return json.NewEncoder(r.stdout).Encode(result)
}
