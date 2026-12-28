package main

import (
	"context"
	"errors"
	"io"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/host/boundedinput"
)

// readWorkspaceEnrollmentCode keeps the one-time secret out of process arguments.
// The input must be a caller-owned pipe or file, and its contents are never logged.
func readWorkspaceEnrollmentCode(ctx context.Context, input io.Reader) (string, error) {
	inputCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	raw, err := boundedinput.Read(inputCtx, input, 4096)
	defer clear(raw)
	if err != nil {
		return "", errors.New("cannot read workspace enrollment code from stdin (pipe or file required; 4096-byte limit; 15s deadline)")
	}
	code := strings.TrimSpace(string(raw))
	if code == "" {
		return "", errors.New("workspace enrollment code from stdin is empty")
	}
	for _, value := range code {
		if value < 0x21 || value > 0x7e {
			return "", errors.New("workspace enrollment code from stdin is invalid")
		}
	}
	return code, nil
}
