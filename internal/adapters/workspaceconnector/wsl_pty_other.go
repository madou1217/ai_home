//go:build !windows

package workspaceconnector

import (
	"errors"

	"github.com/madou1217/ai_home/internal/runtime/pty"
)

func newWSLPTYStarter(wslPTYConfig) (pty.Starter, error) {
	return nil, errors.New("WSL PTY is only available on Windows")
}

func newWSLPTYRecoveryCanceller(string, string) (wslPTYCanceller, error) {
	return nil, errors.New("WSL PTY recovery is only available on Windows")
}
