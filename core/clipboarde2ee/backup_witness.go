package clipboarde2ee

import "errors"

var (
	ErrBackupWitness        = errors.New("clipboard_backup_witness_unavailable")
	ErrBackupWitnessRunning = errors.New("clipboard_backup_witness_unclean_session")
)

// BackupWitnessStatus contains no device key or database contents.
type BackupWitnessStatus struct {
	Revision int64  `json:"revision,string"`
	State    string `json:"state"`
	Digest   string `json:"digest,omitempty"`
}
