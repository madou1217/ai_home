package main

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strconv"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
	ni "github.com/madou1217/ai_home/internal/adapters/networkidentity"
)

func runIdentityCompactPreview(ctx context.Context, args []string, r commandRuntime) error {
	var revision, classificationTime int64
	switch args[0] {
	case "history-rollover":
		if len(args) != 5 || !wire.ValidBackupDigest(args[1]) || !wire.ValidBackupDigest(args[2]) || !filepath.IsAbs(args[4]) {
			return errInvalidCommand
		}
		n, e := strconv.ParseInt(args[3], 10, 64)
		if e != nil || n <= 0 || strconv.FormatInt(n, 10) != args[3] {
			return errInvalidCommand
		}
		classificationTime = n
	case "identity-compact-preview":
		if len(args) != 2 || !wire.ValidBackupDigest(args[1]) {
			return errInvalidCommand
		}
	case "identity-compact":
		if len(args) != 4 || !wire.ValidBackupDigest(args[1]) || !wire.ValidBackupDigest(args[2]) || !filepath.IsAbs(args[3]) {
			return errInvalidCommand
		}
	case "history-rollover-capacity", "history-rollover-preview", "disposition-index-migrate", "exchange-index-migrate", "outbox-index-migrate":
		if len(args) != 3 || !wire.ValidBackupDigest(args[1]) || !filepath.IsAbs(args[2]) {
			return errInvalidCommand
		}
	case "identity-compact-recover", "disposition-index-recover", "exchange-index-recover", "outbox-index-recover", "history-rollover-recover":
		if len(args) != 3 || !filepath.IsAbs(args[2]) {
			return errInvalidCommand
		}
		n, e := strconv.ParseInt(args[1], 10, 64)
		if e != nil || n <= 1 || strconv.FormatInt(n, 10) != args[1] {
			return errInvalidCommand
		}
		revision = n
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
	case "history-rollover":
		result, e = ni.ApplyHistoryRollover(ctx, root, required, args[1], args[2], args[4], classificationTime)
	case "history-rollover-recover":
		result, e = ni.RecoverHistoryRollover(ctx, root, required, revision, args[2])
	case "history-rollover-capacity":
		result, e = ni.HistoryRolloverCapacity(ctx, root, required, args[1], args[2])
	case "history-rollover-preview":
		result, e = ni.PreviewHistoryRollover(ctx, root, required, args[1], args[2])
	case "identity-compact":
		result, e = ni.ApplyIdentityCompaction(ctx, root, required, args[1], args[2], args[3])
	case "identity-compact-recover":
		result, e = ni.RecoverIdentityCompaction(ctx, root, required, revision, args[2])
	case "outbox-index-migrate":
		result, e = ni.MigrateOutboxIndex(ctx, root, required, args[1], args[2])
	case "outbox-index-recover":
		result, e = ni.RecoverOutboxMigration(ctx, root, required, revision, args[2])
	case "exchange-index-migrate":
		result, e = ni.MigrateExchangeIndex(ctx, root, required, args[1], args[2])
	case "exchange-index-recover":
		result, e = ni.RecoverExchangeMigration(ctx, root, required, revision, args[2])
	case "disposition-index-migrate":
		result, e = ni.MigrateDispositionIndex(ctx, root, required, args[1], args[2])
	case "disposition-index-recover":
		result, e = ni.RecoverDispositionMigration(ctx, root, required, revision, args[2])
	default:
		result, e = ni.PreviewIdentityCompaction(ctx, root, required, args[1])
	}
	if e != nil {
		return e
	}
	return json.NewEncoder(r.stdout).Encode(result)
}
