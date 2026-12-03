package main

import (
	"context"
	"encoding/json"
	"path/filepath"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
	ni "github.com/madou1217/ai_home/internal/adapters/networkidentity"
)

// Do not call Store.Open here: its schema migrations and creation would
// change the image before comparing the externally retained fingerprint.
func runClipboardBackupCheckpoint(ctx context.Context, args []string, r commandRuntime) error {
	verify := args[0] == "backup-verify"
	if verify {
		if len(args) != 2 || !wire.ValidBackupDigest(args[1]) {
			return errInvalidCommand
		}
	} else if len(args) != 1 {
		return errInvalidCommand
	}
	home, e := resolveAIHomeDir(r)
	if e != nil {
		return e
	}
	checkpoint, e := ni.ExactBackupCheckpoint(ctx, filepath.Join(home, "network-fabric"))
	if e != nil {
		return e
	}
	if verify {
		if checkpoint.Digest != args[1] {
			return wire.ErrBackupMismatch
		}
		return json.NewEncoder(r.stdout).Encode(struct {
			Match      bool                  `json:"match"`
			Checkpoint wire.BackupCheckpoint `json:"checkpoint"`
		}{true, checkpoint})
	}
	return json.NewEncoder(r.stdout).Encode(checkpoint)
}
