//go:build !darwin && !linux && !windows

package networkidentity

import (
	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
	"os"
)

func backupPolicyDirectoryHandle(_ *os.File) error { return wire.ErrBackupWitness }
func syncWitnessDirectory(_ string) error          { return wire.ErrBackupWitness }
