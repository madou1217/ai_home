package main

import (
	"context"
	"errors"
	"io"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/host/boundedinput"
)

// readServerManagementKeyFromStdin keeps the secret out of process arguments.
// The existing bounded input reader rejects TTYs and unknown readers, requires
// EOF, and leaves the caller's pipe/file open with no surviving reader worker.
func readServerManagementKeyFromStdin(ctx context.Context, input io.Reader) (string, error) {
	inputCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	raw, err := boundedinput.Read(inputCtx, input, 4096)
	defer clear(raw)
	if err != nil {
		return "", errors.New("cannot read management key from stdin (non-TTY pipe or file required; 4096-byte input limit; 15s deadline; EOF required)")
	}
	key := strings.TrimSpace(string(raw))
	if key == "" {
		return "", errors.New("management key from stdin is empty")
	}
	for _, value := range key {
		if value < 0x21 || value > 0x7e {
			return "", errors.New("management key from stdin must contain only printable non-space ASCII")
		}
	}
	return key, nil
}
