package main

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strconv"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
	ni "github.com/madou1217/ai_home/internal/adapters/networkidentity"
)

func runClipboardMetadataLookup(ctx context.Context, args []string, r commandRuntime) error {
	if (args[0] == "metadata-archive-lookup" && len(args) != 6) || (args[0] == "metadata-receipt-compare" && len(args) != 5) {
		return errInvalidCommand
	}
	if args[0] == "history-segment-lookup" && (len(args) < 6 || len(args) > 3+3*128 || (len(args)-3)%3 != 0) {
		return errInvalidCommand
	}
	if !filepath.IsAbs(args[1]) {
		return errInvalidCommand
	}
	rev, e := strconv.ParseInt(args[2], 10, 64)
	if e != nil || rev <= 0 || strconv.FormatInt(rev, 10) != args[2] {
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
	if args[0] == "history-segment-lookup" {
		queries := make([]wire.HistorySegmentQuery, 0, (len(args)-3)/3)
		for i := 3; i < len(args); i += 3 {
			queries = append(queries, wire.HistorySegmentQuery{Kind: args[i], NodeID: args[i+1], Key: args[i+2]})
		}
		result, e = ni.LookupHistorySegments(ctx, root, required, args[1], rev, queries)
	} else if args[0] == "metadata-archive-lookup" {
		result, e = ni.LookupMetadataArchive(ctx, root, required, args[1], rev, args[3], args[4], args[5])
	} else {
		result, e = ni.CompareMetadataReceipt(ctx, root, required, args[1], rev, args[3], args[4])
	}
	if e != nil {
		return e
	}
	return json.NewEncoder(r.stdout).Encode(result)
}
