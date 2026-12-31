//go:build darwin || linux || windows

package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/madou1217/ai_home/internal/adapters/remotefs"
	"github.com/madou1217/ai_home/internal/adapters/remotefs/journal"
)

func runWorkspaceRetained(ctx context.Context, args []string, runtime commandRuntime) error {
	const usage = `aih workspace recovery retained list|inspect|restore|purge|outcome
All actions: --root DIR --state-dir DIR --workspace-id ID
list: enumerate retained UUIDs, including unexpected objects for manual review
inspect: --retained-id UUID [--destination relative/path]
restore: --retained-id UUID --action-id NEW_UUID --destination relative/path --observation-sha256 HASH --note NOTE
purge: --retained-id UUID --action-id NEW_UUID --observation-sha256 HASH --note NOTE --accept-purge
outcome: --action-id UUID
Stop the connector and all independent writers before operating.
Inspect for the exact intended destination (or omit destination for purge).
Restore never overwrites a destination. Purge is irreversible, never recursive.
Uncertain original operations must be reconciled before restore, and cannot be purged.
Use the same action UUID and parameters for outcome replay. Do not retry an uncertain action.
`
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
		_, _ = io.WriteString(runtime.stdout, usage)
		return nil
	}
	action := args[0]
	flags := flag.NewFlagSet("workspace recovery retained "+action, flag.ContinueOnError)
	ofFlagUsage(flags, "")
	flags.SetOutput(runtime.stderr)
	root := flags.String("root", "", "authority root")
	state := flags.String("state-dir", "", "existing private authority state")
	workspace := flags.String("workspace-id", "", "original workspace identity")
	retained := flags.String("retained-id", "", "original mutation UUID")
	id := flags.String("action-id", "", "new operation UUID")
	destination := flags.String("destination", "", "absent workspace-relative destination")
	digest := flags.String("observation-sha256", "", "exact inspection observation")
	note := flags.String("note", "", "operator reason")
	purge := flags.Bool("accept-purge", false, "explicit irreversible single-object deletion")
	if err := flags.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 || !filepath.IsAbs(*root) || !filepath.IsAbs(*state) || *workspace == "" {
		return errors.New("absolute root, state dir and original workspace required")
	}
	invalid := errors.New("invalid retained recovery options; see --help")
	switch action {
	case "list":
		if *retained != "" || *id != "" || *destination != "" || *digest != "" || *note != "" || *purge {
			return invalid
		}
	case "inspect":
		if *retained == "" || *id != "" || *digest != "" || *note != "" || *purge {
			return invalid
		}
	case "restore", "purge":
		if *retained == "" || *id == "" || *digest == "" || *note == "" {
			return invalid
		}
		if action == "restore" && (*destination == "" || *purge) {
			return invalid
		}
		if action == "purge" && (*destination != "" || !*purge) {
			return invalid
		}
	case "outcome":
		if *id == "" || *retained != "" || *destination != "" || *digest != "" || *note != "" || *purge {
			return invalid
		}
	default:
		return invalid
	}
	info, err := os.Lstat(filepath.Join(*state, "operations.sqlite3"))
	if err != nil || !info.Mode().IsRegular() {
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
	case "list":
		out, err := m.ListRetained(ctx)
		if err != nil {
			return err
		}
		return enc.Encode(out)
	case "inspect":
		out, err := m.InspectRetained(ctx, *retained, *destination)
		if err != nil {
			return err
		}
		return enc.Encode(out)
	case "outcome":
		out, err := m.InspectRetainedAction(ctx, *id)
		if err != nil {
			return err
		}
		return enc.Encode(out)
	default:
		out, err := m.ResolveRetained(ctx, remotefs.RetainedRequest{ActionID: *id, RetainedID: *retained, Destination: *destination, ObservationSHA256: *digest, Note: *note, AcceptPurge: *purge})
		if err != nil {
			return err
		}
		if err = enc.Encode(out); err != nil {
			return err
		}
		if out.State != journal.Committed {
			return fmt.Errorf("retained action %s: %s", out.State, out.Code)
		}
		return nil
	}
}
