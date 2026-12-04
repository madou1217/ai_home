package main

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strconv"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
	ni "github.com/madou1217/ai_home/internal/adapters/networkidentity"
)

func runHistorySegmentChain(ctx context.Context, args []string, r commandRuntime) error {
	start := 3
	approved := ""
	if args[0] == "history-segment-chain-verify" {
		start = 4
		if len(args) < 5 || !wire.ValidBackupDigest(args[3]) {
			return errInvalidCommand
		}
		approved = args[3]
	}
	if len(args) <= start || len(args) > start+32 || !filepath.IsAbs(args[1]) || !filepath.IsAbs(args[2]) {
		return errInvalidCommand
	}
	revs := make([]int64, 0, len(args)-start)
	for _, s := range args[start:] {
		n, e := strconv.ParseInt(s, 10, 64)
		if e != nil || n <= 0 || strconv.FormatInt(n, 10) != s {
			return errInvalidCommand
		}
		revs = append(revs, n)
	}
	required, found := r.lookupEnv("AIH_NETWORK_WITNESS_DIR")
	if !found || !filepath.IsAbs(required) {
		return wire.ErrBackupWitness
	}
	home, e := resolveAIHomeDir(r)
	if e != nil {
		return e
	}
	result, e := ni.VerifyHistorySegmentChain(ctx, filepath.Join(home, "network-fabric"), required, args[1], args[2], approved, revs)
	if e != nil {
		return e
	}
	return json.NewEncoder(r.stdout).Encode(result)
}
