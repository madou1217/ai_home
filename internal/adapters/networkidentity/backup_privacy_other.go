//go:build !darwin && !linux && !windows

package networkidentity

import (
	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
	"os"
)

func backupPrivateHandle(_ *os.File, _ bool) error { return wire.ErrBackupCheckpoint }
