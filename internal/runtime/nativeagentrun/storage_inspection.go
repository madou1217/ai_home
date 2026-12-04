package nativeagentrun

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/madou1217/ai_home/core/usageledger"
)

// RegistryStorage describes a bounded inspection, not a deletion inventory.
// Age is based on launch intent, never on last activity or process liveness.
type RegistryStorage struct {
	Examined            int         `json:"examined"`
	Valid               int         `json:"valid"`
	Older               int         `json:"older"`
	Skipped             int         `json:"skipped"`
	Truncated           bool        `json:"truncated"`
	ReceiptBytes        int64       `json:"receipt_bytes"`
	Index               FileStorage `json:"index"`
	PreservedIndex      FileStorage `json:"preserved_index"`
	RecoveryGenerations int         `json:"recovery_generations"`
}

type FileStorage struct {
	Files        int   `json:"files"`
	LogicalBytes int64 `json:"logical_bytes"`
	Incomplete   bool  `json:"incomplete"`
}

// InspectSQLiteFiles counts logical sizes, not physical disk blocks or
// reclaimable space. Unknown types are skipped without following symlinks.
func InspectSQLiteFiles(path string) FileStorage {
	var out FileStorage
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		st, err := os.Lstat(path + suffix)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil || !st.Mode().IsRegular() {
			out.Incomplete = true
			continue
		}
		out.Files++
		out.LogicalBytes += st.Size()
	}
	return out
}

func InspectStorage(ctx context.Context, home string, cutoff int64) (RegistryStorage, error) {
	var out RegistryStorage
	if !filepath.IsAbs(home) {
		return out, ErrInvalid
	}
	root, err := open(home, false)
	if errors.Is(err, fs.ErrNotExist) {
		out.Index, out.PreservedIndex, out.RecoveryGenerations = inspectHistoryIndexes(home)
		return out, nil
	}
	if err != nil {
		return out, err
	}
	defer root.Close()
	out.Index, out.PreservedIndex, out.RecoveryGenerations = inspectHistoryIndexes(home)
	before, err := registryStamp(root)
	if err != nil {
		return out, err
	}
	f, err := root.Open(".")
	if err != nil {
		return out, err
	}
	defer f.Close()
	for {
		entries, e := f.ReadDir(128)
		if e != nil && !errors.Is(e, io.EOF) {
			return out, e
		}
		for _, entry := range entries {
			if ctx.Err() != nil || out.Examined == usageledger.RunHistoryScanLimit {
				out.Truncated = true
				return out, nil
			}
			out.Examined++
			if !entry.IsDir() || !usageledger.ValidAgentRunID(entry.Name()) {
				out.Skipped++
				continue
			}
			l, e := read(root, entry.Name())
			if e != nil {
				out.Skipped++
				continue
			}
			st, e := root.Lstat(filepath.Join(entry.Name(), "launch.json"))
			if e != nil || !st.Mode().IsRegular() || st.Size() > 4096 {
				out.Skipped++
				continue
			}
			out.Valid++
			out.ReceiptBytes += st.Size()
			if l.StartedAtMS < cutoff {
				out.Older++
			}
		}
		if errors.Is(e, io.EOF) || len(entries) == 0 {
			break
		}
	}
	after, err := registryStamp(root)
	if err != nil || before != after {
		out.Truncated = true
	}
	return out, nil
}
