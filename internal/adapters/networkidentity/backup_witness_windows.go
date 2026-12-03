//go:build windows

package networkidentity

import "os"

func backupPolicyDirectoryHandle(_ *os.File) error { return nil }

// Windows SQLite FULL synchronizes its transactions; policy file Sync is
// explicit. Directory entry power-loss durability is not claimed here.
func syncWitnessDirectory(_ string) error { return nil }
