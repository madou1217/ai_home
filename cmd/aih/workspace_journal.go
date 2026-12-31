//go:build darwin || linux || windows

package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/remotefs"
	"github.com/madou1217/ai_home/internal/adapters/remotefs/journal"
)

func runWorkspaceJournal(ctx context.Context, args []string, runtime commandRuntime) error {
	const usage = "aih workspace recovery journal stats|compact|reclaim --root DIR --state-dir DIR --workspace-id ID\ncompact: --before RFC3339 --limit 128 [--after UUID] --note NOTE --accept-format-v2\nreclaim: --accept-vacuum (requires sufficient temporary disk space)\nStop all writer processes before maintenance. Never run older binaries after compaction.\n"
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
		_, _ = io.WriteString(runtime.stdout, usage)
		return nil
	}
	action := args[0]
	f := flag.NewFlagSet("workspace recovery journal "+action, flag.ContinueOnError)
	ofFlagUsage(f, "")
	f.SetOutput(runtime.stderr)
	root := f.String("root", "", "authority root")
	state := f.String("state-dir", "", "private state")
	workspace := f.String("workspace-id", "", "original workspace")
	before := f.String("before", "", "terminal operation cutoff RFC3339")
	after := f.String("after", "", "last scanned UUID")
	limit := f.Int("limit", 128, "1..256 operations per batch")
	note := f.String("note", "", "operator reason")
	accept := f.Bool("accept-format-v2", false, "allow durable journal format upgrade")
	vacuum := f.Bool("accept-vacuum", false, "allow SQLite in-place space reclamation")
	if err := f.Parse(args[1:]); err != nil {
		return err
	}
	if f.NArg() != 0 || !filepath.IsAbs(*root) || !filepath.IsAbs(*state) || *workspace == "" {
		return errors.New("absolute root/state and original workspace required")
	}
	var cutoff time.Time
	switch action {
	case "compact":
		var err error
		cutoff, err = time.Parse(time.RFC3339, *before)
		if err != nil || !*accept || *vacuum || *note == "" || *limit < 1 || *limit > 256 {
			return errors.New("explicit cutoff, note, limit and format upgrade acceptance required")
		}
	case "stats", "reclaim":
		if *before != "" || *after != "" || *limit != 128 || *note != "" || *accept || (action == "reclaim") != *vacuum {
			return errors.New("invalid journal maintenance options")
		}
	default:
		return errors.New("unknown journal maintenance action")
	}
	i, err := os.Lstat(filepath.Join(*state, "operations.sqlite3"))
	if err != nil || !i.Mode().IsRegular() {
		return errors.New("existing authority journal required")
	}
	m, err := remotefs.NewMutator(ctx, *root, *state, *workspace)
	if err != nil {
		return err
	}
	defer m.Close()
	enc := json.NewEncoder(runtime.stdout)
	enc.SetIndent("", "  ")
	switch action {
	case "stats":
		out, e := m.JournalStorage(ctx)
		if e != nil {
			return e
		}
		return enc.Encode(out)
	case "compact":
		out, e := m.CompactJournal(ctx, journal.CompactRequest{BeforeNS: cutoff.UnixNano(), After: *after, Limit: *limit, Note: *note})
		if e != nil {
			return e
		}
		return enc.Encode(out)
	default:
		if err = m.ReclaimJournal(ctx); err != nil {
			return err
		}
		out, e := m.JournalStorage(ctx)
		if e != nil {
			return e
		}
		return enc.Encode(out)
	}
}
