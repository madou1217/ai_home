package clipboarde2ee

import "errors"

var ErrResidentApproval = errors.New("clipboard_e2ee_resident_approval_required")

const ResidentMaxStarts = 3

// ResidentApproval is an installation-local, non-secret durable startup
// receipt. Revision is a decimal string on JSON to avoid precision loss.
type ResidentApproval struct {
	Fingerprint string `json:"fingerprint"`
	Revision    int64  `json:"revision,string"`
	State       string `json:"state"`
	Starts      int    `json:"starts"`
}
