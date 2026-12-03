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

// BackupRecoveryInspection is a point-in-time offline diagnostic. Even a
// matching image may have been rolled back during an unclean session.
// No inspection grants startup approval or establishes freshness.
type BackupRecoveryInspection struct {
	Revision            int64  `json:"revision,string"`
	State               string `json:"state"`
	MatchesLastAdmitted bool   `json:"matchesLastAdmitted"`
	FreshnessProven     bool   `json:"freshnessProven"`
	StartupBlocked      bool   `json:"startupBlocked"`
}

// BackupAdmissionRecovery confirms only cancellation of a proven pre-write
// admission, not approval of any interrupted business session.
type BackupAdmissionRecovery struct {
	Revision int64  `json:"revision,string"`
	State    string `json:"state"`
}
