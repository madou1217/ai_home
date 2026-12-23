//go:build darwin

package accountbrowserhost

import (
	"bytes"
	"context"
	"os/exec"
	"path/filepath"
	"time"
)

// profileHasLiveProcess reports whether any process still carries this exact
// user-data directory. It is a stale-marker check, not process containment, so
// any failure to inspect the process table fails closed.
func profileHasLiveProcess(sessionDir string) bool {
	dataDir := filepath.Join(sessionDir, userDataDirName)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, "/bin/ps", "-axo", "command=").Output()
	if err != nil {
		return true
	}
	return bytes.Contains(output, []byte("--user-data-dir="+dataDir))
}
