//go:build linux

package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"time"

	"github.com/google/uuid"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
	"github.com/madou1217/ai_home/internal/runtime/remoteworkspace"
)

func runWorkspacePTYAttachment(ctx context.Context, args []string, runtime commandRuntime) (retErr error) {
	action := args[0]
	f := flag.NewFlagSet("workspace pty "+action, flag.ContinueOnError)
	f.SetOutput(runtime.stderr)
	server := f.String("server", "", "server profile")
	workspace := f.String("workspace-id", "", "workspace")
	id := f.String("id", "", "owned terminal UUID")
	state := f.String("state-dir", "", "existing dedicated private local checkpoint directory")
	journal := f.String("journal", "", "initial authority journal UUID")
	root := f.String("root-identity", "", "initial authority root identity")
	wait := f.Int("wait-ms", 2000, "output poll wait")
	rows := f.Int("rows", 24, "terminal rows")
	cols := f.Int("cols", 80, "terminal columns")
	if err := f.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	u, e := uuid.Parse(*id)
	if e != nil || u == uuid.Nil || u.String() != *id || *workspace == "" || *state == "" || f.NArg() != 0 {
		return errors.New("explicit workspace, terminal and state directory required")
	}
	allowed := map[string]bool{"server": true, "workspace-id": true, "id": true, "state-dir": true}
	switch action {
	case "attach-init":
		allowed["journal"] = true
		allowed["root-identity"] = true
	case "attach-read":
		allowed["wait-ms"] = true
	case "attach-status", "attach-input", "attach-retry":
	case "attach-resize":
		allowed["rows"] = true
		allowed["cols"] = true
	default:
		return errors.New("invalid PTY attachment action")
	}
	valid := true
	seen := map[string]bool{}
	f.Visit(func(v *flag.Flag) { seen[v.Name] = true; valid = valid && allowed[v.Name] })
	if !valid || *wait < 0 || *wait > 2000 || *rows < 1 || *rows > 200 || *cols < 2 || *cols > 500 || (action == "attach-resize" && (!seen["rows"] || !seen["cols"])) {
		return errors.New("invalid PTY attachment flags")
	}
	var data []byte
	if action == "attach-input" || action == "attach-retry" {
		if runtime.stdin == nil {
			return errors.New("explicit terminal input bytes required")
		}
		var err error
		data, err = io.ReadAll(io.LimitReader(runtime.stdin, p.PTYInputLimit+1))
		if err != nil {
			return err
		}
		if len(data) == 0 || len(data) > p.PTYInputLimit {
			return errors.New("invalid PTY input length")
		}
	}
	store, err := remoteworkspace.OpenPTYCheckpointStore(*state)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, store.Close()) }()
	checkpoint, found, err := store.Load()
	if err != nil {
		return err
	}
	if action == "attach-init" {
		if found {
			return errors.New("checkpoint already exists; use attach-status")
		}
		j, e := uuid.Parse(*journal)
		if e != nil || j == uuid.Nil || j.String() != *journal || *root == "" {
			return errors.New("explicit prior owned journal and root identity required")
		}
		checkpoint = remoteworkspace.PTYCheckpoint{Workspace: *workspace, ID: *id, Journal: *journal, RootIdentity: *root}
	} else if !found || checkpoint.Workspace != *workspace || checkpoint.ID != *id {
		return errors.New("PTY checkpoint missing or identity differs")
	}
	budget, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	client, _, _, err := newWorkspaceClient(budget, runtime, *server)
	if err != nil {
		return err
	}
	if action == "attach-init" {
		ref := p.PTYRef{ID: *id}
		var status p.PTYStatusResult
		if err = client.PTY(budget, *workspace, p.OperationPTYStatus, ref, &status); err != nil {
			return workspaceCLIError(err)
		}
		if err = p.ValidatePTYStatus(ref, status); err != nil {
			return err
		}
		if !status.Owned || !status.Isolated || status.Journal != *journal || status.RootIdentity != *root || status.Floor != 0 || status.LastInputSequence != 0 || status.InputFailed || status.Incomplete || status.Closing || status.Exited {
			return errors.New("initial live owned PTY is not pristine")
		}
		if err = store.Save(checkpoint); err != nil {
			return err
		}
	}
	attachment, err := remoteworkspace.AttachOwnedPTY(budget, client, checkpoint, store.Save)
	if err != nil {
		return workspaceCLIError(err)
	}
	defer func() {
		cleanup, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		retErr = errors.Join(retErr, attachment.Release(cleanup))
	}()
	enc := json.NewEncoder(runtime.stdout)
	switch action {
	case "attach-init", "attach-status":
		status, err := attachment.Status(budget)
		if err != nil {
			return workspaceCLIError(err)
		}
		return enc.Encode(map[string]any{"status": status, "checkpoint": attachment.Checkpoint()})
	case "attach-read":
		out, err := attachment.Read(budget, *wait)
		if err != nil {
			return workspaceCLIError(err)
		}
		// At-least-once output: only advance after successful local delivery.
		// A process crash between delivery and Save may redeliver this frame.
		if err = enc.Encode(out); err != nil {
			return err
		}
		if out.Next != attachment.Checkpoint().Offset {
			return attachment.AckOutput(out.Next)
		}
		return nil
	case "attach-input", "attach-retry":
		if action == "attach-input" {
			err = attachment.Write(budget, data)
		} else {
			err = attachment.RetryPending(budget, data)
		}
		if err != nil {
			return workspaceCLIError(err)
		}
	case "attach-resize":
		if err = attachment.Resize(budget, uint16(*rows), uint16(*cols)); err != nil {
			return workspaceCLIError(err)
		}
	}
	return enc.Encode(map[string]any{"ok": true, "checkpoint": attachment.Checkpoint()})
}
