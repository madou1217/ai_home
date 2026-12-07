package main

import (
	"context"
	"encoding/json"
	"errors"
	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
	ni "github.com/madou1217/ai_home/internal/adapters/networkidentity"
	"path/filepath"
	"strconv"
)

func runHistorySegmentMaintenance(ctx context.Context, args []string, r commandRuntime) error {
	var rev int64
	write := false
	switch args[0] {
	case "history-segment-authority-capacity", "history-segment-authority-compact-preview", "history-segment-authority-repack-preview":
		if len(args) != 2 || !wire.ValidBackupDigest(args[1]) {
			return errInvalidCommand
		}
	case "history-segment-authority-compact":
		write = true
		if len(args) != 3 || !wire.ValidBackupDigest(args[1]) || !wire.ValidBackupDigest(args[2]) {
			return errInvalidCommand
		}
	case "history-segment-authority-compact-recover":
		write = true
		if len(args) != 2 {
			return errInvalidCommand
		}
		n, e := strconv.ParseInt(args[1], 10, 64)
		if e != nil || n <= 1 || strconv.FormatInt(n, 10) != args[1] {
			return errInvalidCommand
		}
		rev = n
	default:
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
	var result any
	switch args[0] {
	case "history-segment-authority-capacity":
		result, e = ni.SegmentAuthorityCapacity(ctx, root, required, args[1])
	case "history-segment-authority-repack-preview":
		result, e = ni.PreviewSegmentRepack(ctx, root, required, args[1])
	case "history-segment-authority-compact-preview":
		result, e = ni.PreviewSegmentCompaction(ctx, root, required, args[1])
	case "history-segment-authority-compact":
		result, e = ni.ApplySegmentCompaction(ctx, root, required, args[1], args[2])
	case "history-segment-authority-compact-recover":
		result, e = ni.RecoverSegmentCompaction(ctx, root, required, rev)
	}
	if e != nil {
		return e
	}
	if args[0] == "history-segment-authority-compact" {
		write = result.(wire.IdentityCompactionResult).Changed
	}
	if e = json.NewEncoder(r.stdout).Encode(result); e != nil && write {
		return errors.Join(ni.ErrSegmentAuthorityCommitted, e)
	}
	return e
}
