package main

import (
	"context"
	"encoding/json"
	"io"
	"path/filepath"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
	ni "github.com/madou1217/ai_home/internal/adapters/networkidentity"
)

// Approval metadata arrives on bounded stdin. No object/config supplies an
// output path or implicitly enrolls/selects an authority or fallback identity.
func runHistoryHierarchicalOrigin(ctx context.Context, args []string, r commandRuntime) error {
	if len(args) == 0 || args[0] != "history-hierarchical-origin-register" && args[0] != "history-hierarchical-origin-verify" {
		return errInvalidCommand
	}
	verify := args[0] == "history-hierarchical-origin-verify"
	if !verify && len(args) != 7 || verify && len(args) != 8 {
		return errInvalidCommand
	}
	if !wire.ValidBackupDigest(args[1]) || !wire.ValidBackupDigest(args[2]) {
		return errInvalidCommand
	}
	origin := ""
	start := 3
	if verify {
		origin = args[3]
		start = 4
		if !wire.ValidBackupDigest(origin) {
			return errInvalidCommand
		}
	}
	for _, p := range args[start:] {
		if !filepath.IsAbs(p) {
			return errInvalidCommand
		}
	}
	required, found := r.lookupEnv("AIH_NETWORK_WITNESS_DIR")
	if !found || !filepath.IsAbs(required) {
		return wire.ErrBackupWitness
	}
	raw, e := io.ReadAll(io.LimitReader(r.stdin, 65537))
	if e != nil {
		return e
	}
	if len(raw) > 65536 {
		return ni.ErrClipboardHierarchicalLimit
	}
	approval, e := ni.DecodeClipboardHierarchicalOriginApproval(raw)
	if e != nil {
		return e
	}
	home, e := resolveAIHomeDir(r)
	if e != nil {
		return e
	}
	result, e := ni.RegisterClipboardHierarchicalOrigin(ctx, filepath.Join(home, "network-fabric"), required, args[1], args[2], origin, [2]string{args[start], args[start+1]}, [2]string{args[start+2], args[start+3]}, approval)
	if e != nil {
		return e
	}
	return json.NewEncoder(r.stdout).Encode(result)
}
