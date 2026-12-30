package main

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strconv"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
	ni "github.com/madou1217/ai_home/internal/adapters/networkidentity"
)

func runClipboardExternalArchive(ctx context.Context, args []string, r commandRuntime) error {
	expected := map[string]int{"metadata-export": 2, "metadata-archive-list": 1, "metadata-archive-verify": 3, "metadata-archive-replicate": 4, "history-segment-stage": 4, "history-segment-verify": 3, "history-segment-index-audit": 4}
	if len(args) != expected[args[0]] {
		return errInvalidCommand
	}
	for i := 1; i < len(args); i++ {
		if i == len(args)-1 && (args[0] == "metadata-archive-verify" || args[0] == "metadata-archive-replicate" || args[0] == "history-segment-stage" || args[0] == "history-segment-verify" || args[0] == "history-segment-index-audit") {
			break
		}
		if !filepath.IsAbs(args[i]) {
			return errInvalidCommand
		}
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
	case "metadata-export":
		result, e = ni.ExportMetadataArchive(ctx, root, required, args[1])
	case "metadata-archive-list":
		result, e = ni.MetadataArchiveList(ctx, root, required)
	case "metadata-archive-verify", "metadata-archive-replicate", "history-segment-stage", "history-segment-verify", "history-segment-index-audit":
		raw := args[len(args)-1]
		rev, parseErr := strconv.ParseInt(raw, 10, 64)
		if parseErr != nil || rev <= 0 || strconv.FormatInt(rev, 10) != raw {
			return errInvalidCommand
		}
		if args[0] == "history-segment-index-audit" {
			result, e = ni.AuditHistorySegmentIndex(ctx, root, required, args[1], args[2], rev)
		} else if args[0] == "history-segment-stage" {
			result, e = ni.StageHistorySegments(ctx, root, required, args[1], args[2], rev)
		} else if args[0] == "history-segment-verify" {
			result, e = ni.VerifyHistorySegments(ctx, root, required, args[1], rev)
		} else if args[0] == "metadata-archive-verify" {
			result, e = ni.VerifyMetadataArchive(ctx, root, required, args[1], rev)
		} else {
			result, e = ni.ReplicateMetadataArchive(ctx, root, required, args[1], args[2], rev)
		}
	default:
		return errInvalidCommand
	}
	if e != nil {
		return e
	}
	return json.NewEncoder(r.stdout).Encode(result)
}
