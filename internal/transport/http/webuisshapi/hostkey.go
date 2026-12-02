package webuisshapi

import (
	"github.com/madou1217/ai_home/internal/adapters/sshtrust"
	"golang.org/x/crypto/ssh"
)

// AppStateHostKeyCallback delegates to the shared managed SSH trust policy.
func AppStateHostKeyCallback(aiHomeDir string, hostHomes ...string) ssh.HostKeyCallback {
	return sshtrust.AppStateHostKeyCallback(aiHomeDir, hostHomes...)
}
