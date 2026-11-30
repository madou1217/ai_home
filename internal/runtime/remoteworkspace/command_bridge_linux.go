//go:build linux

package remoteworkspace

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/madou1217/ai_home/internal/contracts/workspaceexec"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
	"golang.org/x/sys/unix"
)

const bridgeRequestLimit = 128 * 1024
const bridgeOutputLimit = 2 * 1024 * 1024
const bridgeTicketLimit = 64
const bridgeLifetime = 2 * time.Minute
const bridgeStreamLifetime = 30 * time.Minute
const bridgeFrameLimit = 512 * 1024
const bridgeStreamLimit = 16 * 1024 * 1024

// NativeCommandBridge is an opt-in AGY PreToolUse adapter. A ticket only
// identifies an original command; it is not approval. MacTerminalHost still
// requests exact human approval before every remote process launch.
type NativeCommandBridge struct {
	root, binary, dir, socket string
	listener                  *net.UnixListener
	host                      *AuthorityTerminalHost
	pty                       *AuthorityPTYHost
	ownsPTY                   bool
	directShell               bool
	directGate                <-chan struct{}
	ctx                       context.Context
	cancel                    context.CancelFunc
	mu                        sync.Mutex
	tickets                   map[string]bridgeTicket
	prepared                  atomic.Uint64
	run                       atomic.Uint64
	wg                        sync.WaitGroup
	once                      sync.Once
}
type bridgeTicket struct {
	command, cwd string
	expires      time.Time
	persistent   bool
}
type bridgeRequest struct {
	Action     string   `json:"action"`
	Ticket     string   `json:"ticket,omitempty"`
	Command    string   `json:"command,omitempty"`
	Cwd        string   `json:"cwd,omitempty"`
	Workspaces []string `json:"workspaces,omitempty"`
	Persistent bool     `json:"persistent,omitempty"`
	Rows       uint16   `json:"rows,omitempty"`
	Cols       uint16   `json:"cols,omitempty"`
	Shell      string   `json:"shell,omitempty"`
	TimeoutMS  int      `json:"timeoutMs,omitempty"`
}
type bridgeResponse struct {
	Ticket    string `json:"ticket,omitempty"`
	Output    string `json:"output,omitempty"`
	Error     string `json:"error,omitempty"`
	ExitCode  int64  `json:"exitCode"`
	Truncated bool   `json:"truncated,omitempty"`
}

func StartNativeCommandBridge(ctx context.Context, root, binary string, host *AuthorityTerminalHost, interactive ...PTYRPC) (*NativeCommandBridge, error) {
	if len(interactive) > 1 {
		return nil, errors.New("at most one PTY transport permitted")
	}
	var pty *AuthorityPTYHost
	if len(interactive) == 1 && interactive[0] != nil {
		var err error
		pty, err = NewAuthorityPTYHost(ctx, host, interactive[0])
		if err != nil {
			return nil, err
		}
	}
	b, err := startNativeCommandBridge(ctx, root, binary, host, pty)
	if err != nil {
		if pty != nil {
			pty.cancel()
		}
		return nil, err
	}
	b.ownsPTY = pty != nil
	return b, nil
}
func startNativeCommandBridge(ctx context.Context, root, binary string, host *AuthorityTerminalHost, interactive *AuthorityPTYHost) (*NativeCommandBridge, error) {
	if host == nil || !filepath.IsAbs(root) || !filepath.IsAbs(binary) || (interactive != nil && interactive.host != host) {
		return nil, errors.New("absolute mount and trusted bridge executable required")
	}
	binary, err := filepath.EvalSymlinks(binary)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(binary)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 || info.Mode().Perm()&0022 != 0 {
		return nil, errors.New("unsafe bridge executable")
	}
	if _, err := relative(root, binary); err == nil {
		return nil, errors.New("bridge executable cannot reside on exported workspace")
	}
	return newCommandBridge(ctx, root, binary, host, interactive, false)
}

// A separate bridge mode for trusted protocol adapters that already own
// the original tool input (e.g. Pi). It has no hook-ticket or PTY surface.
func startDirectShellBridge(ctx context.Context, root string, host *AuthorityTerminalHost) (*NativeCommandBridge, error) {
	if ctx == nil || host == nil || !filepath.IsAbs(root) || filepath.Clean(root) != host.root {
		return nil, errors.New("explicit mounted command host required")
	}
	return newCommandBridge(ctx, root, "", host, nil, true)
}
func newCommandBridge(ctx context.Context, root, binary string, host *AuthorityTerminalHost, interactive *AuthorityPTYHost, direct bool, gates ...<-chan struct{}) (*NativeCommandBridge, error) {
	if len(gates) > 1 || (len(gates) > 0 && !direct) {
		return nil, errors.New("invalid direct shell gate")
	}
	dir, err := os.MkdirTemp("/tmp", "aih-cmd-")
	if err != nil {
		return nil, err
	}
	sock := filepath.Join(dir, "run.sock")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: sock, Net: "unix"})
	if err != nil {
		_ = os.Remove(dir)
		return nil, err
	}
	if err = os.Chmod(sock, 0600); err != nil {
		_ = listener.Close()
		_ = os.Remove(dir)
		return nil, err
	}
	lifetime, cancel := context.WithCancel(ctx)
	b := &NativeCommandBridge{root: filepath.Clean(root), binary: binary, dir: dir, socket: sock, listener: listener, host: host, ctx: lifetime, cancel: cancel, tickets: make(map[string]bridgeTicket), directShell: direct}
	b.pty = interactive
	if len(gates) == 1 {
		b.directGate = gates[0]
	}
	b.wg.Add(1)
	go b.serve()
	return b, nil
}
func shellLiteral(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }
func (b *NativeCommandBridge) HookConfiguration() ([]byte, error) {
	return b.hookConfigurationAt(b.binary, b.socket)
}
func (b *NativeCommandBridge) hookConfigurationAt(binary, socket string) ([]byte, error) {
	// No permissionOverrides and no auto-approval. The installer must refuse
	// to overwrite an existing workspace hooks.json, and own cleanup.
	hook := map[string]any{"aih-remote-command": map[string]any{"PreToolUse": []any{map[string]any{"matcher": "^run_command$", "hooks": []any{map[string]any{"type": "command", "command": shellLiteral(binary) + " hook " + shellLiteral(socket), "timeout": 10}}}}}}
	return json.MarshalIndent(hook, "", "  ")
}
func (b *NativeCommandBridge) serve() {
	defer b.wg.Done()
	slots := make(chan struct{}, 8)
	for {
		c, err := b.listener.AcceptUnix()
		if err != nil {
			return
		}
		select {
		case slots <- struct{}{}:
		default:
			_ = c.Close()
			continue
		}
		b.wg.Add(1)
		go func() { defer b.wg.Done(); defer func() { <-slots; _ = c.Close() }(); b.handle(c) }()
	}
}
func sameUID(c *net.UnixConn) bool {
	raw, err := c.SyscallConn()
	if err != nil {
		return false
	}
	var cred *unix.Ucred
	var readErr error
	err = raw.Control(func(fd uintptr) { cred, readErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED) })
	return err == nil && readErr == nil && cred != nil && cred.Uid == uint32(os.Getuid())
}
func (b *NativeCommandBridge) handle(c *net.UnixConn) {
	if !sameUID(c) {
		return
	}
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	var req bridgeRequest
	// Consume a complete newline-delimited message before observing
	// disconnect. A JSON decoder may leave a trailing newline unread on the
	// socket, which must not be mistaken for helper cancellation.
	reader := bufio.NewReaderSize(c, bridgeRequestLimit+1)
	frame, err := reader.ReadSlice('\n')
	if err != nil || len(frame) > bridgeRequestLimit {
		return
	}
	d := json.NewDecoder(bytes.NewReader(frame))
	d.DisallowUnknownFields()
	if d.Decode(&req) != nil {
		return
	}
	if d.Decode(new(any)) != io.EOF {
		return
	}

	lifetime := bridgeLifetime
	if req.Action == "stream" || req.Action == "pty" || req.Action == "shell-stream" {
		lifetime = bridgeStreamLifetime
	}
	_ = c.SetDeadline(time.Now().Add(lifetime + 10*time.Second))
	ctx, cancel := context.WithTimeout(b.ctx, lifetime)
	defer cancel()
	if b.directShell != (req.Action == "shell-stream") {
		_ = json.NewEncoder(c).Encode(bridgeStreamFrame{Done: true, ExitCode: 1, Error: "bridge action not admitted"})
		return
	}
	if req.Action == "pty" {
		b.servePTY(ctx, c, reader, req)
		return
	}
	// Detect helper exit so a cancelled native command cannot leave an
	// unbounded remote job. The helper half-closes neither side while waiting.
	go func() { var x [1]byte; _, _ = reader.Read(x[:]); cancel() }()
	if req.Action == "shell-stream" {
		b.streamShell(ctx, c, req)
		return
	}
	if req.Action == "stream" {
		b.stream(ctx, c, req)
		return
	}
	out := b.dispatch(ctx, req)
	_ = json.NewEncoder(c).Encode(out)
}

type bridgeStreamFrame struct {
	Stdout   []byte `json:"stdout,omitempty"`
	Stderr   []byte `json:"stderr,omitempty"`
	Dropped  bool   `json:"dropped,omitempty"`
	Done     bool   `json:"done,omitempty"`
	ExitCode int64  `json:"exitCode,omitempty"`
	Error    string `json:"error,omitempty"`
}

func (b *NativeCommandBridge) consumeTicket(id string) (bridgeTicket, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	t, ok := b.tickets[id]
	delete(b.tickets, id)
	return t, ok && time.Now().Before(t.expires)
}
func (b *NativeCommandBridge) stream(ctx context.Context, c *net.UnixConn, r bridgeRequest) {
	t, ok := b.consumeTicket(r.Ticket)
	if !ok || t.persistent || ctx.Err() != nil {
		_ = json.NewEncoder(c).Encode(bridgeStreamFrame{Done: true, ExitCode: 1, Error: "missing, expired or consumed command ticket"})
		return
	}
	b.streamJob(ctx, c, func() (string, error) {
		return b.host.Create(ctx, workspaceexec.TerminalSpec{Command: "sh", Args: []string{"-c", t.command}, Cwd: t.cwd})
	})
}
func (b *NativeCommandBridge) streamShell(ctx context.Context, c *net.UnixConn, r bridgeRequest) {
	fail := func() {
		_ = json.NewEncoder(c).Encode(bridgeStreamFrame{Done: true, ExitCode: 1, Error: "invalid direct authority shell request"})
	}
	if r.Shell != "bash" || len(r.Command) == 0 || len(r.Command) > 32*1024 || strings.ContainsRune(r.Command, 0) || strings.TrimSpace(r.Command) == "" || strings.Contains(r.Command, b.root) || r.TimeoutMS < 1 || r.TimeoutMS > int(bridgeStreamLifetime.Milliseconds()) || r.Ticket != "" || r.Persistent || len(r.Workspaces) != 0 || r.Rows != 0 || r.Cols != 0 {
		fail()
		return
	}
	if _, err := relative(b.root, r.Cwd); err != nil {
		fail()
		return
	}
	if b.directGate != nil {
		select {
		case <-b.directGate:
		case <-ctx.Done():
			fail()
			return
		case <-time.After(5 * time.Second):
			fail()
			return
		}
	}
	if ctx.Err() != nil {
		fail()
		return
	}
	b.streamJob(ctx, c, func() (string, error) {
		return b.host.Start(ctx, ExecSpec{Target: TargetAuthority, Executable: r.Shell, Args: []string{"-c", r.Command}, Cwd: r.Cwd, TimeoutMS: r.TimeoutMS}, nil)
	})
}
func (b *NativeCommandBridge) streamJob(ctx context.Context, c *net.UnixConn, launch func() (string, error)) {
	b.run.Add(1)
	send := func(f bridgeStreamFrame) error {
		// A client which stopped reading must not keep the remote job alive.
		_ = c.SetWriteDeadline(time.Now().Add(5 * time.Second))
		return json.NewEncoder(c).Encode(f)
	}
	fail := func(reason string) { _ = send(bridgeStreamFrame{Done: true, ExitCode: 1, Error: reason}) }
	id, err := launch()
	if err != nil {
		fail("authority command rejected or launch failed (" + p.ErrorCode(err) + ")")
		return
	}
	released := false
	release := func() error {
		cleanup, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		return b.host.Release(cleanup, id)
	}
	defer func() {
		if !released {
			_ = release()
		}
	}()
	var terminal *bridgeStreamFrame
	var total int
	dropped := false
	err = b.host.Stream(ctx, id, func(f JobFrame) error {
		total += len(f.Stdout) + len(f.Stderr)
		if total > bridgeStreamLimit {
			return errors.New("remote output exceeds bridge stream limit")
		}
		frame := bridgeStreamFrame{Stdout: f.Stdout, Stderr: f.Stderr, Done: f.Done, ExitCode: f.ExitCode}
		if f.Dropped && !dropped {
			frame.Dropped = true
			dropped = true
		}
		if f.Done && f.Signal != "" {
			frame.Error = "authority command ended with " + f.Signal
			frame.ExitCode = 1
		}
		if f.Done && dropped && frame.ExitCode == 0 {
			frame.Error = "remote output was incomplete"
			frame.ExitCode = 1
		}
		if len(frame.Stdout) == 0 && len(frame.Stderr) == 0 && !frame.Dropped && !frame.Done {
			return nil
		}
		if frame.Done {
			// Deliver output immediately, but defer terminal proof until
			// the exact owned job has been released.
			final := frame
			final.Stdout, final.Stderr = nil, nil
			terminal = &final
			frame.Done = false
			frame.Error = ""
			frame.ExitCode = 0
			if len(frame.Stdout) == 0 && len(frame.Stderr) == 0 && !frame.Dropped {
				return nil
			}
		}
		return send(frame)
	})
	if err != nil || terminal == nil {
		fail("authority command stream interrupted or output limit exceeded")
		return
	}
	if err = release(); err != nil {
		fail("authority termination or ownership release unconfirmed")
		return
	}
	released = true
	_ = send(*terminal)
}
func (b *NativeCommandBridge) dispatch(ctx context.Context, r bridgeRequest) bridgeResponse {
	deny := func(reason string) bridgeResponse { return bridgeResponse{Error: reason, ExitCode: 1} }
	if ctx.Err() != nil {
		return deny("command bridge closed")
	}
	switch r.Action {
	case "prepare":
		b.prepared.Add(1)
		if r.Persistent && b.pty == nil {
			return deny("isolated persistent PTY is not enabled")
		}
		if len(r.Command) == 0 || len(r.Command) > 32*1024 || strings.ContainsRune(r.Command, 0) || strings.TrimSpace(r.Command) == "" {
			return deny("invalid remote command")
		}
		if strings.Contains(r.Command, b.root) {
			return deny("embedded AWS mount path requires explicit path mapping")
		}
		valid := false
		for _, root := range r.Workspaces {
			if filepath.Clean(root) == b.root {
				valid = true
			}
		}
		if !valid {
			return deny("hook workspace does not match mounted root")
		}
		if r.Cwd == "" {
			r.Cwd = b.root
		}
		if _, err := relative(b.root, r.Cwd); err != nil {
			return deny("command cwd outside remote workspace")
		}
		b.mu.Lock()
		defer b.mu.Unlock()
		now := time.Now()
		for id, t := range b.tickets {
			if !now.Before(t.expires) {
				delete(b.tickets, id)
			}
		}
		if len(b.tickets) >= bridgeTicketLimit {
			return deny("pending command ticket limit")
		}
		id := uuid.NewString()
		b.tickets[id] = bridgeTicket{command: r.Command, cwd: r.Cwd, expires: now.Add(bridgeLifetime), persistent: r.Persistent}
		return bridgeResponse{Ticket: id}
	case "run":
		b.run.Add(1)
		t, ok := b.consumeTicket(r.Ticket)
		if !ok || t.persistent {
			return deny("missing, expired or consumed command ticket")
		}
		id, err := b.host.Create(ctx, workspaceexec.TerminalSpec{Command: "sh", Args: []string{"-c", t.command}, Cwd: t.cwd})
		if err != nil {
			return deny("authority command rejected or launch failed (" + p.ErrorCode(err) + ")")
		}
		defer func() {
			cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = b.host.Release(cleanup, id)
		}()
		exit, err := b.host.Wait(ctx, id)
		if err != nil {
			return deny("Mac command wait failed")
		}
		out, err := b.host.Output(ctx, id)
		if err != nil {
			return deny("Mac command output unavailable")
		}
		if exit.ExitCode == nil || exit.Signal != "" {
			return deny("Mac command did not exit normally")
		}
		return bridgeResponse{Output: out.Output, ExitCode: *exit.ExitCode, Truncated: out.Truncated}
	default:
		return deny("unsupported command bridge operation")
	}
}
func (b *NativeCommandBridge) Close() {
	b.once.Do(func() {
		b.cancel()
		_ = b.listener.Close()
		b.wg.Wait()
		if b.ownsPTY && b.pty != nil {
			ctx, stop := context.WithTimeout(context.Background(), 15*time.Second)
			_ = b.pty.Close(ctx)
			stop()
		}
		_ = os.Remove(b.socket)
		_ = os.Remove(b.dir)
	})
}
func exchangeBridge(ctx context.Context, socket string, req bridgeRequest) (bridgeResponse, error) {
	var out bridgeResponse
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", socket)
	if err != nil {
		return out, err
	}
	defer conn.Close()
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	if err = json.NewEncoder(conn).Encode(req); err != nil {
		return out, err
	}
	if err = json.NewDecoder(io.LimitReader(conn, bridgeOutputLimit)).Decode(&out); err != nil {
		return out, err
	}
	if out.Error != "" {
		return out, errors.New(out.Error)
	}
	return out, nil
}

// RunCommandHook implements only the documented argument-rewrite contract.
// A malformed event, unsupported terminal-ID reuse, or unavailable bridge
// returns deny, never the unmodified local command.
func RunCommandHook(ctx context.Context, binary, socket string, in io.Reader, out io.Writer) error {
	type response struct {
		Decision  string         `json:"decision"`
		Reason    string         `json:"reason,omitempty"`
		Overwrite map[string]any `json:"overwrite,omitempty"`
	}
	result := response{Decision: "deny", Reason: "Mac command route unavailable"}
	defer func() { _ = json.NewEncoder(out).Encode(result) }()
	var event struct {
		ToolCall struct {
			Name string `json:"name"`
			Args struct {
				CommandLine         string
				Cwd                 string
				RunPersistent       bool
				RequestedTerminalID string
			} `json:"args"`
		} `json:"toolCall"`
		Workspaces []string `json:"workspacePaths"`
	}
	if err := json.NewDecoder(io.LimitReader(in, bridgeRequestLimit)).Decode(&event); err != nil {
		return nil
	}
	if event.ToolCall.Name != "run_command" || event.ToolCall.Args.RequestedTerminalID != "" {
		result.Reason = "provider terminal-ID reuse is not supported by this bridge"
		return nil
	}
	r, err := exchangeBridge(ctx, socket, bridgeRequest{Action: "prepare", Command: event.ToolCall.Args.CommandLine, Cwd: event.ToolCall.Args.Cwd, Workspaces: event.Workspaces, Persistent: event.ToolCall.Args.RunPersistent})
	if err != nil || r.Ticket == "" {
		return nil
	}
	if _, err = uuid.Parse(r.Ticket); err != nil {
		return nil
	}
	mode := "run-stream"
	if event.ToolCall.Args.RunPersistent {
		mode = "run-pty"
	}
	result = response{Decision: "force_ask", Reason: "Run original command on Mac; separate Mac approval required", Overwrite: map[string]any{"CommandLine": shellLiteral(binary) + " " + mode + " " + shellLiteral(socket) + " " + shellLiteral(r.Ticket)}}
	return nil
}
func RunBridgedCommand(ctx context.Context, socket, ticket string, out, stderr io.Writer) int {
	if _, err := uuid.Parse(ticket); err != nil {
		fmt.Fprintln(stderr, "invalid remote command ticket")
		return 1
	}
	r, err := exchangeBridge(ctx, socket, bridgeRequest{Action: "run", Ticket: ticket})
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	_, _ = io.WriteString(out, r.Output)
	if r.Truncated {
		fmt.Fprintln(stderr, "[remote output truncated]")
	}
	if r.ExitCode < 0 || r.ExitCode > 255 {
		return 1
	}
	return int(r.ExitCode)
}

// CommandBridgeStats reports received requests, not successful execution.
func (s *NativeSession) CommandBridgeStats() (prepared, run uint64) {
	if s == nil || s.managed == nil {
		return 0, 0
	}
	adapter, ok := s.managed.Handle().(*acpAdapterSession)
	if !ok || adapter.bridge == nil {
		return 0, 0
	}
	return adapter.bridge.prepared.Load(), adapter.bridge.run.Load()
}

// RunBridgedStream writes the exact remote bytes as they arrive. A complete
// final frame is mandatory; EOF or an invalid frame is not a successful exit.
func RunBridgedStream(ctx context.Context, socket, ticket string, out, stderr io.Writer) int {
	u, err := uuid.Parse(ticket)
	if err != nil || u == uuid.Nil || u.String() != ticket {
		fmt.Fprintln(stderr, "invalid remote command ticket")
		return 1
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", socket)
	if err != nil {
		fmt.Fprintln(stderr, "Mac command bridge unavailable")
		return 1
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	if err = json.NewEncoder(conn).Encode(bridgeRequest{Action: "stream", Ticket: ticket}); err != nil {
		return 1
	}
	reader := bufio.NewReaderSize(conn, bridgeFrameLimit+1)
	total := 0
	lost := false
	for {
		raw, e := reader.ReadSlice('\n')
		if e != nil || len(raw) > bridgeFrameLimit {
			fmt.Fprintln(stderr, "remote stream ended without valid exit frame")
			return 1
		}
		var frame bridgeStreamFrame
		d := json.NewDecoder(bytes.NewReader(raw))
		d.DisallowUnknownFields()
		if d.Decode(&frame) != nil || d.Decode(new(any)) != io.EOF || (!frame.Done && frame.Error != "") || len(frame.Stdout) > 128*1024 || len(frame.Stderr) > 128*1024 {
			return 1
		}
		total += len(frame.Stdout) + len(frame.Stderr)
		if total > bridgeStreamLimit {
			return 1
		}
		for _, v := range []struct {
			w io.Writer
			b []byte
		}{{out, frame.Stdout}, {stderr, frame.Stderr}} {
			if len(v.b) > 0 {
				n, e := v.w.Write(v.b)
				if e != nil || n != len(v.b) {
					return 1
				}
			}
		}
		if frame.Dropped {
			lost = true
			fmt.Fprintln(stderr, "[remote output truncated or dropped]")
		}
		if frame.Done {
			if frame.Error != "" {
				fmt.Fprintln(stderr, frame.Error)
				return 1
			}
			if frame.ExitCode < 0 || frame.ExitCode > 255 || (lost && frame.ExitCode == 0) {
				return 1
			}
			return int(frame.ExitCode)
		}
	}
}
