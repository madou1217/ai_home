package main

import (
	"context"
	"encoding/json"
	"errors"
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

func runHistorySegmentAuthority(ctx context.Context, args []string, r commandRuntime) error {
	var revision int64
	if args[0] == "history-segment-authority-append" {
		if len(args) != 2 || !wire.ValidBackupDigest(args[1]) {
			return errInvalidCommand
		}
	} else if args[0] == "history-segment-authority-repack" {
		if len(args) != 5 || !wire.ValidBackupDigest(args[1]) || !wire.ValidBackupDigest(args[2]) || !filepath.IsAbs(args[3]) || !filepath.IsAbs(args[4]) {
			return errInvalidCommand
		}
	} else if args[0] == "history-segment-authority-bind" {
		if len(args) != 6 || !wire.ValidBackupDigest(args[1]) || !wire.ValidBackupDigest(args[2]) || !filepath.IsAbs(args[3]) || !filepath.IsAbs(args[4]) || !filepath.IsAbs(args[5]) {
			return errInvalidCommand
		}
	} else {
		if len(args) != 2 {
			return errInvalidCommand
		}
		n, e := strconv.ParseInt(args[1], 10, 64)
		if e != nil || n <= 1 || strconv.FormatInt(n, 10) != args[1] {
			return errInvalidCommand
		}
		revision = n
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
	if args[0] == "history-segment-authority-append" {
		result, e = ni.AppendSegmentAuthority(ctx, root, required, args[1])
	} else if args[0] == "history-segment-authority-repack" {
		result, e = ni.ApplySegmentRepack(ctx, root, required, args[1], args[2], args[3], args[4])
	} else if args[0] == "history-segment-authority-repack-recover" {
		result, e = ni.RecoverSegmentRepack(ctx, root, required, revision)
	} else if args[0] == "history-segment-authority-bind" {
		result, e = ni.ApplySegmentAuthority(ctx, root, required, args[1], args[2], args[3], args[4], args[5])
	} else {
		result, e = ni.RecoverSegmentAuthority(ctx, root, required, revision)
	}
	if e != nil {
		return e
	}
	if e = json.NewEncoder(r.stdout).Encode(result); e != nil {
		return errors.Join(ni.ErrSegmentAuthorityCommitted, e)
	}
	return nil
}
