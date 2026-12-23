package main

import (
	"context"
	"os"
	"strconv"
	"strings"
	"time"
)

// proxyOwnerPID reads the server PID that owns a persistent entry. An invalid
// or missing value disables owner supervision; the entry then lives until the
// process is stopped explicitly.
func proxyOwnerPID() int {
	raw := strings.TrimSpace(os.Getenv("AIH_PROXY_OWNER_PID"))
	pid, err := strconv.Atoi(raw)
	if err != nil || pid <= 1 {
		return 0
	}
	return pid
}

// watchOwnerProcess stops a persistent entry when the server that started it
// disappears, so a detached listener cannot outlive its owner.
func watchOwnerProcess(ctx context.Context, pid int, stop context.CancelFunc) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if !ownerProcessAlive(pid) {
				stop()
				return
			}
		}
	}
}
