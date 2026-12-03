package clipboarde2ee

import (
	"encoding/hex"
	"errors"
)

const BackupCheckpointVersion = 1

var (
	ErrBackupCheckpoint = errors.New("clipboard_backup_checkpoint_unavailable")
	ErrBackupMismatch   = errors.New("clipboard_backup_checkpoint_mismatch")
)

// BackupCheckpoint is an exact offline image fingerprint, not a monotonic
// counter, signature, SQLite integrity proof, or automatic startup approval.
// Keep the latest trusted value outside the database's rollback domain.
type BackupCheckpoint struct {
	Version        int    `json:"version"`
	Digest         string `json:"digest"`
	IdentityBytes  int64  `json:"identityBytes"`
	MailboxPresent bool   `json:"mailboxPresent"`
	MailboxBytes   int64  `json:"mailboxBytes"`
}

func ValidBackupDigest(s string) bool {
	if len(s) != 64 {
		return false
	}
	b, e := hex.DecodeString(s)
	return e == nil && hex.EncodeToString(b) == s
}
