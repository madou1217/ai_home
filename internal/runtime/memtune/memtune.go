// Package memtune applies conservative Go runtime memory limits and idle heap
// scavenging so long-lived AIH server and session wrapper processes return burst
// allocations back to the OS instead of hoarding hundreds of megabytes of idle spans.
package memtune

import (
	"context"
	"os"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"time"
)

const (
	defaultServerMemLimitBytes int64 = 256 << 20
	minServerMemLimitBytes     int64 = 64 << 20
	defaultCLIMemLimitBytes    int64 = 48 << 20
	idleScavengeThresholdBytes       = 48 << 20
	idleScavengeInterval             = 60 * time.Second
)

// ApplyServerDefaults sets a soft Go memory limit (unless GOMEMLIMIT is already
// provided by the operator) and runs a lightweight background scavenger that
// returns large idle heap spans back to the OS.
func ApplyServerDefaults(ctx context.Context) {
	if strings.TrimSpace(os.Getenv("GOMEMLIMIT")) == "" {
		limit := defaultServerMemLimitBytes
		if raw := strings.TrimSpace(os.Getenv("AIH_SERVER_MEMLIMIT_MB")); raw != "" {
			if mb, err := strconv.ParseInt(raw, 10, 64); err == nil && mb > 0 {
				candidate := mb << 20
				if candidate < minServerMemLimitBytes {
					candidate = minServerMemLimitBytes
				}
				limit = candidate
			}
		}
		debug.SetMemoryLimit(limit)
	}
	if ctx == nil {
		return
	}
	go func() {
		ticker := time.NewTicker(idleScavengeInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				scavengeServerIfIdle()
			}
		}
	}()
}

// ApplyCLIDefaults applies a tight soft memory limit to aih-go CLI and tmux
// pane wrappers unless GOMEMLIMIT is explicitly configured.
func ApplyCLIDefaults() {
	if strings.TrimSpace(os.Getenv("GOMEMLIMIT")) == "" {
		debug.SetMemoryLimit(defaultCLIMemLimitBytes)
	}
}

// ReleaseIdle returns temporary startup/burst heap spans back to the OS.
func ReleaseIdle() {
	debug.FreeOSMemory()
}

func scavengeServerIfIdle() {
	var stats runtime.MemStats
	runtime.ReadMemStats(&stats)
	if stats.HeapIdle <= stats.HeapReleased {
		return
	}
	unreleasedIdle := stats.HeapIdle - stats.HeapReleased
	if unreleasedIdle >= idleScavengeThresholdBytes && unreleasedIdle > stats.HeapInuse/2 {
		debug.FreeOSMemory()
	}
}
