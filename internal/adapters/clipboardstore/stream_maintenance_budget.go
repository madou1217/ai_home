package clipboardstore

import "time"

// Explicit maintenance has a separate deadline and continuous verification
// budget. Background sweeps retain their smaller limits; no cached digest
// state authorizes a namespace move.
const streamMaintenanceTimeout = 60 * time.Second

func streamMaintenanceManifestBudget() streamManifestBudget {
	return streamManifestBudget{Bytes: maxLegacyStreamBytes + int64(streamManifestSweepFiles), Files: streamManifestSweepFiles}
}
