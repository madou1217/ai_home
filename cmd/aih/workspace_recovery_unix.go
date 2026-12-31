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
)

func runWorkspaceRecovery(ctx context.Context, args []string, runtime commandRuntime) error {
	const usage = "aih workspace recovery binding --root DIR --state-dir DIR --workspace-id ID\naih workspace recovery adopt-binding --root DIR --state-dir DIR --workspace-id ID --observation-sha256 HASH --note NOTE --accept-legacy-binding\naih workspace recovery inspect --root DIR --state-dir DIR --workspace-id ID\naih workspace recovery audit --root DIR --state-dir DIR --workspace-id ID [--after UUID] [--limit 100]\naih workspace recovery phases --root DIR --state-dir DIR --workspace-id ID --operation-id UUID\naih workspace recovery finalize-published --root DIR --state-dir DIR --workspace-id ID --operation-id UUID --observation-sha256 HASH --accept-published-receipt\naih workspace recovery discard-atomic-backup --root DIR --state-dir DIR --workspace-id ID --operation-id UUID --observation-sha256 HASH --note NOTE --accept-backup-discard\naih workspace recovery ack --root DIR --state-dir DIR --workspace-id ID --operation-id UUID --observation-sha256 HASH --note NOTE --accept-uncertain\naih workspace recovery writers --root DIR --state-dir DIR --workspace-id ID\naih workspace recovery writer-ack --root DIR --state-dir DIR --workspace-id ID --operation-id UUID --observation-sha256 HASH --note NOTE --accept-uncertain\naih workspace recovery writer-audit --root DIR --state-dir DIR --workspace-id ID [--after UUID] [--limit 100]\naih workspace recovery retained --help (offline retained-object inspection, restore, and explicit purge)\naih workspace recovery journal --help (offline lossless compaction and space reclamation)\nStop the write connector before recovery. Ack preserves the original uncertain outcome and never replays the operation.\n"
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
		_, _ = io.WriteString(runtime.stdout, usage)
		return nil
	}
	action := args[0]
	if action == "journal" {
		return runWorkspaceJournal(ctx, args[1:], runtime)
	}
	if action == "retained" {
		return runWorkspaceRetained(ctx, args[1:], runtime)
	}
	if action != "finalize-published" && action != "discard-atomic-backup" && action != "inspect" && action != "ack" && action != "audit" && action != "phases" && action != "binding" && action != "adopt-binding" && action != "writers" && action != "writer-ack" && action != "writer-audit" {
		return errors.New("unknown workspace recovery action")
	}
	fs := flag.NewFlagSet("workspace recovery", flag.ContinueOnError)
	ofFlagUsage(fs, "")
	fs.SetOutput(runtime.stderr)
	root := fs.String("root", "", "authority root")
	state := fs.String("state-dir", "", "private journal directory")
	workspace := fs.String("workspace-id", "", "original workspace identity")
	id := fs.String("operation-id", "", "unresolved UUID")
	digest := fs.String("observation-sha256", "", "fresh observation SHA-256")
	note := fs.String("note", "", "operator review note")
	after := fs.String("after", "", "reconciliation audit cursor")
	limit := fs.Int("limit", 100, "reconciliation audit page size (1..256)")
	adopt := fs.Bool("accept-legacy-binding", false, "explicitly adopt existing unbound journal after offline review")
	accept := fs.Bool("accept-uncertain", false, "explicitly acknowledge that original outcome is uncertain")
	acceptPublished := fs.Bool("accept-published-receipt", false, "explicitly finalize a fully published atomic or staged replacement without filesystem replay")
	acceptBackupDiscard := fs.Bool("accept-backup-discard", false, "explicitly remove only a verified duplicate NTFS backup link while preserving the original destination")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 || !filepath.IsAbs(*root) || !filepath.IsAbs(*state) || *workspace == "" {
		return errors.New("absolute root, state dir and original workspace ID required")
	}
	if action == "discard-atomic-backup" {
		if !*acceptBackupDiscard || *accept || *acceptPublished || *adopt || *id == "" || *digest == "" || *note == "" || *after != "" || *limit != 100 {
			return errors.New("explicit backup-discard acceptance, operation UUID, fresh observation SHA-256 and note required")
		}
	} else if *acceptBackupDiscard {
		return errors.New("backup-discard flag requires discard-atomic-backup")
	}
	if action == "finalize-published" {
		if !*acceptPublished || *accept || *adopt || *id == "" || *digest == "" || *note != "" || *after != "" || *limit != 100 {
			return errors.New("explicit published receipt acceptance, UUID and fresh observation SHA-256 required")
		}
	} else if *acceptPublished {
		return errors.New("published receipt flag requires finalize-published")
	}
	if action == "binding" || action == "adopt-binding" {
		if *id != "" || *after != "" || *limit != 100 || *accept {
			return errors.New("invalid binding review options")
		}
		if action == "binding" {
			if *digest != "" || *note != "" || *adopt {
				return errors.New("binding inspection does not accept adoption options")
			}
			report, err := remotefs.InspectAuthorityBinding(ctx, *root, *state, *workspace)
			if err != nil {
				return err
			}
			enc := json.NewEncoder(runtime.stdout)
			enc.SetIndent("", "  ")
			return enc.Encode(report)
		}
		if !*adopt || *digest == "" || *note == "" {
			return errors.New("explicit adoption, fresh binding observation SHA-256 and note required")
		}
		if err := remotefs.AdoptAuthorityBinding(ctx, *root, *state, *workspace, *digest, *note); err != nil {
			return err
		}
		_, _ = fmt.Fprintln(runtime.stdout, "Existing journal adopted; original outcomes preserved, no replay performed.")
		return nil
	}
	if *adopt {
		return errors.New("legacy adoption flag requires adopt-binding")
	}
	if action != "audit" && action != "writer-audit" && (*after != "" || *limit != 100) {
		return errors.New("audit cursor and limit require audit action")
	}
	if (action == "audit" || action == "writer-audit") && (*id != "" || *digest != "" || *note != "" || *accept || *limit < 1 || *limit > 256) {
		return errors.New("invalid reconciliation audit options")
	}
	if action == "phases" && (*id == "" || *digest != "" || *note != "" || *accept) {
		return errors.New("namespace audit requires operation UUID only")
	}
	if (action == "inspect" || action == "writers") && (*id != "" || *digest != "" || *note != "" || *accept) {
		return errors.New("inspect does not accept mutation or acknowledgement options")
	}
	if (action == "ack" || action == "writer-ack") && (!*accept || *id == "" || *digest == "" || *note == "") {
		return errors.New("explicit acknowledgement, operation ID, observation SHA-256 and note required")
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
	switch action {
	case "discard-atomic-backup":
		out, err := m.DiscardAtomicBackup(ctx, *id, *digest, *note, *acceptBackupDiscard)
		if err != nil {
			return err
		}
		enc := json.NewEncoder(runtime.stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(out)
	case "finalize-published":
		out, err := m.FinalizePublishedReplacement(ctx, *id, *digest)
		if err != nil {
			return err
		}
		enc := json.NewEncoder(runtime.stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(out)
	case "writers":
		out, err := m.InspectWriterRecovery(ctx)
		if err != nil {
			return err
		}
		enc := json.NewEncoder(runtime.stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(out)
	case "writer-audit":
		out, err := m.InspectWriterRecoveryAudit(ctx, *after, *limit)
		if err != nil {
			return err
		}
		enc := json.NewEncoder(runtime.stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(out)
	case "writer-ack":
		if err := m.AcknowledgeWriterRecovery(ctx, *id, *digest, *note); err != nil {
			return err
		}
		_, _ = fmt.Fprintln(runtime.stdout, "Uncertain descriptor acknowledged; original evidence retained, no writes replayed. Other unresolved records still block admission.")
		return nil
	}
	if action == "phases" {
		out, err := m.InspectNamespacePhases(ctx, *id)
		if err != nil {
			return err
		}
		enc := json.NewEncoder(runtime.stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(out)
	}
	if action == "audit" {
		out, err := m.InspectReconciliations(ctx, *after, *limit)
		if err != nil {
			return err
		}
		enc := json.NewEncoder(runtime.stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(out)
	}
	if action == "inspect" {
		out, err := m.InspectUnresolved(ctx)
		if err != nil {
			return err
		}
		enc := json.NewEncoder(runtime.stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(out)
	}
	if err = m.AcknowledgeUnresolved(ctx, *id, *digest, *note); err != nil {
		return err
	}
	_, _ = fmt.Fprintln(runtime.stdout, "Uncertain operation acknowledged; original outcome retained, no replay performed.")
	return nil
}
