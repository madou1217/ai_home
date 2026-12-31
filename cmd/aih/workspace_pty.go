package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"strings"

	"github.com/google/uuid"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

// The management CLI is deliberately cursor-oriented instead of automatically
// replaying interactive input. A transport error after an input RPC is an
// uncertain acknowledgement; the caller may retry only the same sequence
// and exact bytes. Output is JSON/base64, safe to consume without rendering
// terminal control sequences into the management shell.
func runWorkspacePTY(ctx context.Context, args []string, runtime commandRuntime) error {
	const usage = `aih workspace pty inspect|open|open-owned|status|read|input|resize|close|cancel-owned
All actions: --workspace-id ID [--server PROFILE]; except inspect, --id UUID
inspect: return owned authority journal and root identity
status: return live output floor/end, last acknowledged input sequence and hash
open-owned/cancel-owned: same exact open arguments plus --journal UUID --connector-id ID --root-identity ID (cancel-owned has no approval-id)
open: --cwd relative/dir [--rows 24 --cols 80 --timeout-ms 1800000] [--approval-id ID] -- executable [argv...]
read: [--offset 0 --wait-ms 2000]
input: --sequence N  (exact bytes from stdin, 1..4096 bytes)
resize: --rows N --cols N
close: no additional arguments
Linux durable controller (all require --state-dir DIR and --id UUID):
attach-init: --journal UUID --root-identity ID (pristine owned terminal)
attach-status: reconcile last acknowledged input, never dispatch input
attach-read: [--wait-ms 2000] (JSON output, then durable cursor commit)
attach-input: exact bytes from stdin; persist pending digest before dispatch
attach-retry: explicit exact prior pending bytes from stdin
attach-resize: --rows N --cols N
Use one dedicated private local state directory per terminal. The first
attachment permanently fences legacy read/input/resize/close for that PTY.
Each attach action acquires a 30s renewable authority lease and releases
it on completion. After an uncertain release, wait for expiry; no force
takeover. Exact cancel-owned remains an administrative termination path.
The connector must have an explicit native isolated PTY enrollment.
Choose a fresh UUID before open; retry the same UUID and exact argv after
approval. Approve separately with workspace approvals, never auto-approve.
After disconnect, use the same UUID and last acknowledged byte cursor.
No automatic input replay. Preserve the same sequence and bytes if retrying.
Dropped/incomplete output is explicit. A terminal does not survive authority
process restart. Close the terminal explicitly when finished.
`
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
		_, _ = io.WriteString(runtime.stdout, usage)
		return nil
	}
	action := args[0]
	if strings.HasPrefix(action, "attach-") {
		return runWorkspacePTYAttachment(ctx, args, runtime)
	}
	f := flag.NewFlagSet("workspace pty "+action, flag.ContinueOnError)
	ofFlagUsage(f, "")
	f.SetOutput(runtime.stderr)
	server := f.String("server", "", "server profile")
	workspace := f.String("workspace-id", "", "enrolled workspace")
	id := f.String("id", "", "terminal launch UUID")
	journalID := f.String("journal", "", "owned authority PTY journal UUID")
	connectorID := f.String("connector-id", "", "owned authority connector identity")
	rootIdentity := f.String("root-identity", "", "owned authority workspace root identity")
	cwd := f.String("cwd", ".", "workspace relative directory")
	approval := f.String("approval-id", "", "one-use explicit approval")
	rows := f.Int("rows", 24, "terminal rows (1..200)")
	cols := f.Int("cols", 80, "terminal columns (2..500)")
	timeout := f.Int("timeout-ms", 1800000, "absolute terminal lifetime")
	offset := f.Int64("offset", 0, "last acknowledged output byte")
	wait := f.Int("wait-ms", 2000, "long poll wait (0..2000)")
	seq := f.Uint64("sequence", 0, "next input sequence")
	if err := f.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	u, err := uuid.Parse(*id)
	if *workspace == "" || (action != "inspect" && (err != nil || u == uuid.Nil || u.String() != *id)) {
		return errors.New("workspace and canonical nonzero terminal UUID required")
	}
	seen := map[string]bool{}
	f.Visit(func(x *flag.Flag) { seen[x.Name] = true })
	allowed := map[string]bool{"server": true, "workspace-id": true, "id": true}
	permit := func(names ...string) {
		for _, n := range names {
			allowed[n] = true
		}
	}
	invalid := errors.New("invalid PTY arguments; see workspace pty --help")
	var op string
	var input, output any
	ref := p.PTYRef{ID: *id}
	validSize := func() bool { return *rows >= 1 && *rows <= 200 && *cols >= 2 && *cols <= 500 }
	switch action {
	case "inspect":
		if f.NArg() != 0 || *id != "" {
			return invalid
		}
		op = p.OperationPTYInspectOwned
		input = struct{}{}
		output = &p.RemoteExecIdentity{}
	case "status":
		if f.NArg() != 0 {
			return invalid
		}
		op = p.OperationPTYStatus
		input = ref
		output = &p.PTYStatusResult{}
	case "open", "open-owned", "cancel-owned":
		permit("cwd", "rows", "cols", "timeout-ms")
		if action != "cancel-owned" {
			permit("approval-id")
		}
		if action != "open" {
			permit("journal", "connector-id", "root-identity")
		}
		argv := f.Args()
		if len(argv) == 0 || len(argv) > 257 || !validSize() || !fs.ValidPath(*cwd) || strings.ContainsAny(*cwd, "\\\x00") || len(*cwd) > 4096 || *timeout <= 0 || int64(*timeout) > p.MaxJobTimeout.Milliseconds() {
			return invalid
		}
		if argv[0] == "" || argv[0] == "." || argv[0] == ".." || strings.ContainsAny(argv[0], "/\\\x00") {
			return invalid
		}
		request := p.RemoteExecStartRequest{ID: *id, Executable: argv[0], Args: append([]string{}, argv[1:]...), Cwd: *cwd, TimeoutMS: *timeout, ApprovalID: *approval}
		if action != "open" {
			if err := bindOwnedPTYAuthority(&request, *journalID, *connectorID, *rootIdentity); err != nil {
				return err
			}
		}
		op = p.OperationPTYOpen
		input = p.PTYOpenRequest{RemoteExecStartRequest: request, Rows: uint16(*rows), Cols: uint16(*cols)}
		output = &p.PTYOpenResult{}
		if action == "open-owned" {
			op = p.OperationPTYOpenOwned
		}
		if action == "cancel-owned" {
			op = p.OperationPTYCancelOwned
			output = &p.RemoteExecCancelResult{}
		}
	case "read":
		permit("offset", "wait-ms")
		if f.NArg() != 0 || *offset < 0 || *wait < 0 || *wait > 2000 {
			return invalid
		}
		op = p.OperationPTYRead
		input = p.PTYReadRequest{PTYRef: ref, Offset: *offset, WaitMS: *wait}
		output = &p.PTYReadResult{}
	case "input":
		permit("sequence")
		if f.NArg() != 0 || *seq == 0 || runtime.stdin == nil {
			return invalid
		}
		op = p.OperationPTYInput
		// Read only after flag validation, below.
	case "resize":
		permit("rows", "cols")
		if f.NArg() != 0 || !seen["rows"] || !seen["cols"] || !validSize() {
			return invalid
		}
		op = p.OperationPTYResize
		input = p.PTYResizeRequest{PTYRef: ref, Rows: uint16(*rows), Cols: uint16(*cols)}
	case "close":
		if f.NArg() != 0 {
			return invalid
		}
		op = p.OperationPTYClose
		input = ref
	default:
		return invalid
	}
	for name := range seen {
		if !allowed[name] {
			return fmt.Errorf("option --%s is not valid for pty %s", name, action)
		}
	}
	if action == "input" {
		data, err := io.ReadAll(io.LimitReader(runtime.stdin, p.PTYInputLimit+1))
		if err != nil {
			return err
		}
		if len(data) == 0 || len(data) > p.PTYInputLimit {
			return invalid
		}
		input = p.PTYInputRequest{PTYRef: ref, Sequence: *seq, Data: data}
	}
	client, _, _, err := newWorkspaceClient(ctx, runtime, *server)
	if err != nil {
		return err
	}
	if err = client.PTY(ctx, *workspace, op, input, output); err != nil {
		return workspaceCLIError(err)
	}
	switch out := output.(type) {
	case *p.RemoteExecIdentity:
		j, e := uuid.Parse(out.Journal)
		if e != nil || j == uuid.Nil || j.String() != out.Journal || out.RootIdentity == "" {
			return errors.New("invalid owned PTY identity")
		}
	case *p.PTYStatusResult:
		if err = p.ValidatePTYStatus(ref, *out); err != nil {
			return err
		}
	case *p.RemoteExecCancelResult:
		if out.ID != *id || (out.State != p.RemoteExecLaunchCancelled && out.State != p.RemoteExecTerminationConfirmed) {
			return errors.New("invalid owned PTY closure proof")
		}
	case *p.PTYOpenResult:
		if out.ID != *id || (action == "open-owned" && !out.Isolated) {
			return errors.New("remote PTY identity mismatch")
		}
	case *p.PTYReadResult:
		if err = p.ValidatePTYRead(input.(p.PTYReadRequest), *out); err != nil {
			return err
		}
	case nil:
		output = map[string]any{"ok": true, "id": *id}
	}
	return json.NewEncoder(runtime.stdout).Encode(output)
}

// bindOwnedPTYAuthority binds a PTY launch or cancellation to the exact
// connector session authority returned by `workspace pty inspect`. The
// journal alone is not sufficient: a stale connector or replaced workspace
// root must fail closed before a process can be launched or cancelled.
func bindOwnedPTYAuthority(request *p.RemoteExecStartRequest, journalID, connectorID, rootIdentity string) error {
	journalUUID, err := uuid.Parse(journalID)
	if err != nil || journalUUID == uuid.Nil || journalUUID.String() != journalID {
		return errors.New("owned PTY requires a canonical authority journal UUID")
	}
	if connectorID != strings.TrimSpace(connectorID) || rootIdentity != strings.TrimSpace(rootIdentity) {
		return errors.New("owned PTY authority identity contains surrounding whitespace")
	}
	if connectorID == "" || len(connectorID) > 256 || rootIdentity == "" || len(rootIdentity) > 4096 {
		return errors.New("owned PTY requires connector and root identity from workspace pty inspect")
	}
	for _, value := range []string{connectorID, rootIdentity} {
		for _, r := range value {
			if r < 0x20 || r == 0x7f {
				return errors.New("owned PTY authority identity contains control characters")
			}
		}
	}
	request.AuthorityJournal = journalID
	request.ConnectorID = connectorID
	request.RootIdentity = rootIdentity
	return nil
}
