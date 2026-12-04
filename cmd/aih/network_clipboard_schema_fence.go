package main

import (
	"context"
	"encoding/json"
	"fmt"
	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
	ni "github.com/madou1217/ai_home/internal/adapters/networkidentity"
	"path/filepath"
	"strconv"
)

func runIdentitySchemaFence(ctx context.Context, args []string, r commandRuntime) error {
	enable := args[0] == "schema-fence-enable"
	full := args[0] == "history-index-enforce"
	rotate := args[0] == "history-index-rotate"
	migrate := args[0] == "receipt-index-migrate"
	bind := args[0] == "receipt-index-bind" || full || rotate || migrate
	recoverBinding := args[0] == "receipt-index-recover"
	var recoveryRevision int64
	if recoverBinding {
		if len(args) != 2 {
			return errInvalidCommand
		}
		n, e := strconv.ParseInt(args[1], 10, 64)
		if e != nil || n <= 1 || strconv.FormatInt(n, 10) != args[1] {
			return errInvalidCommand
		}
		recoveryRevision = n
	}

	var cfg ni.ReceiptIndexConfig
	if bind {
		if ((!migrate && len(args) != 4) || (migrate && len(args) != 5)) || !wire.ValidBackupDigest(args[3]) {
			return errInvalidCommand
		}
		n, e := strconv.ParseInt(args[2], 10, 64)
		cfg = ni.ReceiptIndexConfig{Directory: args[1], Revision: n}
		if e != nil || strconv.FormatInt(n, 10) != args[2] || !cfg.Valid() {
			return errInvalidCommand
		}
	}
	if enable {
		if len(args) != 2 || !wire.ValidBackupDigest(args[1]) {
			return errInvalidCommand
		}
	} else if !bind && !recoverBinding && len(args) != 1 {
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
	var result wire.IdentitySchemaFenceStatus
	if recoverBinding {
		result, e = ni.RecoverReceiptBinding(ctx, root, required, recoveryRevision)
	} else if migrate {
		result, e = ni.MigrateReceiptIndex(ctx, root, required, args[3], cfg, args[4])
	} else if rotate {
		result, e = ni.RotateHistoryIndex(ctx, root, required, args[3], cfg)
	} else if full {
		result, e = ni.EnforceHistoryIndex(ctx, root, required, args[3], cfg)
	} else if bind {
		result, e = ni.BindReceiptIndex(ctx, root, required, args[3], cfg)
	} else if enable {
		result, e = ni.EnableIdentitySchemaFence(ctx, root, required, args[1])
	} else {
		result, e = ni.IdentitySchemaFenceStatus(ctx, root, required)
	}
	if e != nil {
		return e
	}
	if e = json.NewEncoder(r.stdout).Encode(result); e != nil && result.Changed {
		return fmt.Errorf("network_identity_schema_fence_committed_report_failed: fence committed; inspect schema-fence-status, do not downgrade or retry blindly: %w", e)
	}
	return e
}
