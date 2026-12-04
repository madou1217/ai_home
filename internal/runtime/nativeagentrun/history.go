package nativeagentrun

import (
	"context"
	"errors"
	"github.com/madou1217/ai_home/core/usageledger"
	"io"
	"io/fs"
	"sort"
)

// Recent reads at most a fixed number of registry entries, never session
// markers or usage facts. If the directory exceeds the scan budget, the
// returned ordering is only over the inspected subset.
func Recent(ctx context.Context, home string) (usageledger.RunHistory, error) {
	out := usageledger.RunHistory{Entries: make([]usageledger.RunHistoryEntry, 0)}
	root, err := open(home, false)
	if errors.Is(err, fs.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	defer root.Close()
	f, err := root.Open(".")
	if err != nil {
		return out, err
	}
	defer f.Close()
	entries, err := f.ReadDir(usageledger.RunHistoryScanLimit + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return out, err
	}
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		if out.Examined == usageledger.RunHistoryScanLimit {
			out.ScanTruncated = true
			break
		}
		out.Examined++
		if !e.IsDir() || !usageledger.ValidAgentRunID(e.Name()) {
			out.Skipped++
			continue
		}
		l, err := read(root, e.Name())
		if err != nil {
			out.Skipped++
			continue
		}
		out.Entries = append(out.Entries, usageledger.RunHistoryEntry{RunID: l.RunID, AtMS: l.StartedAtMS, Provider: l.Provider, AccountRef: l.AccountRef})
	}
	sort.Slice(out.Entries, func(i, j int) bool {
		a, b := out.Entries[i], out.Entries[j]
		if a.AtMS != b.AtMS {
			return a.AtMS > b.AtMS
		}
		return a.RunID < b.RunID
	})
	if len(out.Entries) > usageledger.RunHistoryLimit {
		out.ResultTruncated = true
		out.Entries = out.Entries[:usageledger.RunHistoryLimit]
	}
	return out, nil
}
