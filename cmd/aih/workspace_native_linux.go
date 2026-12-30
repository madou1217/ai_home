//go:build linux

package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/agy/acpclient"
	"github.com/madou1217/ai_home/internal/adapters/remotefsmount"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
	"github.com/madou1217/ai_home/internal/runtime/remoteworkspace"
)

type nativeTTY struct {
	f     *os.File
	lines chan string
	done  chan struct{}
	mu    sync.Mutex
}

func openNativeTTY() (*nativeTTY, error) {
	f, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		return nil, errors.New("native harness requires a human-controlled terminal for approvals")
	}
	t := &nativeTTY{f: f, lines: make(chan string), done: make(chan struct{})}
	go func() {
		defer close(t.lines)
		scanner := bufio.NewScanner(f)
		scanner.Buffer(make([]byte, 4096), 64*1024)
		for scanner.Scan() {
			select {
			case t.lines <- scanner.Text():
			case <-t.done:
				return
			}
		}
	}()
	return t, nil
}
func (t *nativeTTY) Close() { close(t.done); _ = t.f.Close() }
func (t *nativeTTY) ask(ctx context.Context, question string) (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if _, err := fmt.Fprint(t.f, question); err != nil {
		return "", err
	}
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case s, ok := <-t.lines:
		if !ok {
			return "", io.EOF
		}
		return s, nil
	}
}
func (t *nativeTTY) approve(ctx context.Context, r p.ApprovalRequest) (bool, error) {
	// Quoted display avoids control characters executing terminal sequences.
	prompt := "Type APPROVE to execute exactly once: "
	if strings.HasPrefix(r.Command, "RemotePTY isolated argv: ") {
		prompt = "Type APPROVE to open this interactive terminal once (subsequent input is authorized for its bounded lifetime): "
	}
	answer, err := t.ask(ctx, fmt.Sprintf("\nWorkspace authority command approval\n cwd=%q\n command=%q\n%s", r.Cwd, r.Command, prompt))
	return answer == "APPROVE", err
}
func (t *nativeTTY) authorize(ctx context.Context, r acpclient.PermissionRequest) (acpclient.PermissionDecision, error) {
	var allow string
	for _, o := range r.Options {
		if o.Kind == "allow_once" {
			if allow != "" {
				return acpclient.PermissionDecision{Cancelled: true}, nil
			}
			allow = o.ID
		}
	}
	if allow == "" {
		return acpclient.PermissionDecision{Cancelled: true}, nil
	}
	raw := string(r.ToolCall.RawInput)
	if len(raw) > 32768 {
		return acpclient.PermissionDecision{Cancelled: true}, nil
	}
	answer, err := t.ask(ctx, fmt.Sprintf("\nHarness tool approval\n tool=%q\n title=%q\n input=%q\nType APPROVE to allow once: ", r.ToolCall.Name, r.ToolCall.Title, raw))
	if err != nil || answer != "APPROVE" {
		return acpclient.PermissionDecision{Cancelled: true}, err
	}
	return acpclient.PermissionDecision{OptionID: allow}, nil
}
func runWorkspaceNative(ctx context.Context, args []string, runtime commandRuntime) (retErr error) {
	fs := flag.NewFlagSet("workspace native", flag.ContinueOnError)
	fs.SetOutput(runtime.stderr)
	server := fs.String("server", "", "existing Server profile (AWS-local loopback endpoint)")
	workspace := fs.String("workspace-id", "", "native enrolled workspace ID")
	mount := fs.String("mount", "", "existing empty AWS mount directory")
	account := fs.String("account-home", "", "explicit authorized agent-host account projection")
	harness := fs.String("harness", "agy", "native harness adapter (agy, pi, claude, codex, dsh or opencode)")
	dshNode := fs.String("dsh-node", "", "absolute Node executable for DSH")
	dshEntry := fs.String("dsh-entry", "", "absolute audited DSH package lib/bin.js")
	dshEffort := fs.String("dsh-effort", "", "advertised DSH reasoning_effort option")
	dshSession := fs.String("dsh-session-id", "", "explicit persistent DSH controller UUID")
	dshResume := fs.Bool("dsh-resume", false, "resume exact committed DSH ACP session")
	opencodeBinary := fs.String("opencode", "", "absolute OpenCode executable (native ACP mode)")
	opencodeConfigDir := fs.String("opencode-config-dir", "", "explicit OpenCode account config directory (defaults under account home)")
	opencodeEffort := fs.String("opencode-effort", "", "advertised OpenCode ACP effort/variant")
	opencodeMode := fs.String("opencode-mode", "", "advertised OpenCode ACP mode/agent, such as build or plan")
	opencodeControllerID := fs.String("opencode-session-id", "", "AIH controller UUID; actual OpenCode ACP session ID is checkpointed automatically")
	opencodeResume := fs.Bool("opencode-resume", false, "resume exact committed OpenCode ACP session")
	codexBinary := fs.String("codex", "", "absolute Codex App Server executable")
	codexSession := fs.String("codex-session-id", "", "explicit persistent Codex controller UUID")
	codexResume := fs.Bool("codex-resume", false, "resume only exact committed Codex thread")
	claudeBinary := fs.String("claude", "", "absolute Claude Code executable (restricted mode required)")
	claudeEffort := fs.String("claude-effort", "", "optional explicit Claude effort (low, medium, high, xhigh or max; empty preserves vendor default)")
	claudeSession := fs.String("claude-session-id", "", "explicit persistent Claude session UUID")
	claudeResume := fs.Bool("claude-resume", false, "resume only exact committed Claude history")
	piBinary := fs.String("pi", "", "absolute Pi executable")
	piProvider := fs.String("provider", "", "explicit Pi model provider ID")
	piSession := fs.String("pi-session-id", "", "explicit persistent Pi session UUID")
	piResume := fs.Bool("pi-resume", false, "resume only an exact committed Pi session")
	state := fs.String("state-dir", "", "private agent-host hook and execution ownership state directory")
	binary := fs.String("agy", "", "absolute AGY executable")
	helper := fs.String("bridge-helper", "", "absolute aih-remote-command executable")
	model := fs.String("model", "", "advertised harness model")
	effort := fs.String("effort", "", "advertised AGY effort")
	resume := fs.String("resume", "", "existing AGY ACP session ID")
	agentIsolation := fs.Bool("agent-isolation", false, "strict AWS namespace, executable allowlist and HTTPS CONNECT egress")
	egressHosts := fs.String("agent-egress-hosts", "", "comma-separated exact permitted public HTTPS DNS names (requires --agent-isolation)")
	agentPTY := fs.Bool("agent-pty", false, "enable isolated Mac PTY bridge for new AGY persistent tasks")
	allowNativeACLInherit := fs.Bool("allow-native-acl-inherit", false, "permit common shared/project creation modes with inherited NTFS ACLs (not POSIX mode enforcement)")
	allowStagedReplace := fs.Bool("allow-staged-replace", false, "explicitly permit non-atomic retained NTFS replacement (destination may briefly be absent)")
	mountOnly := fs.Bool("mount-only", false, "mount the authority without launching an agent or installing hooks")
	recoverJobs := fs.Bool("recover-jobs", false, "explicitly cancel recorded structured jobs from a stopped previous harness before launch")
	recoverHook := fs.Bool("recover-hook", false, "explicitly clean up a previous journal-proven managed hook")
	acknowledge := fs.Bool("ack-experimental", false, "acknowledge native bridge is not an OS sandbox")
	fs.Usage = func() {
		fmt.Fprintln(runtime.stderr, "aih workspace native --server PROFILE --workspace-id ID --mount DIR --account-home DIR --state-dir DIR --agy PATH --bridge-helper PATH --ack-experimental\nPi: --harness pi --pi PATH --provider ID --model ID --account-home DIR --state-dir DIR (ephemeral by default; --pi-session-id UUID enables persistence; --pi-resume resumes an exact committed session).\nDSH: --harness dsh --dsh-node PATH --dsh-entry PATH --model ID (optional --dsh-effort ID; --dsh-session-id UUID enables persistence; --dsh-resume resumes an exact committed ACP session).\nOpenCode: --harness opencode --opencode PATH --model provider/model (optional --opencode-effort ID, --opencode-mode ID; --opencode-session-id UUID (AIH controller ID) enables persistence; --opencode-resume resumes its exact committed ACP session).\nUse --recover-hook with --workspace-id, --server, --state-dir after ensuring old session is stopped. No mirror. Explicit one-time approvals; experimental, not OS-isolated.")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if *harness != "agy" && *harness != "pi" && *harness != "claude" && *harness != "codex" && *harness != "dsh" && *harness != "opencode" {
		return errors.New("native harness not registered")
	}
	if *harness == "pi" {
		if *piResume && *piSession == "" {
			return errors.New("--pi-resume requires --pi-session-id")
		}
		if *mountOnly || *recoverHook || *agentPTY || *agentIsolation || *egressHosts != "" || *resume != "" || *effort != "" || *binary != "" || *helper != "" || !filepath.IsAbs(*piBinary) || *piProvider == "" || *model == "" || !filepath.IsAbs(*account) || !filepath.IsAbs(*mount) {
			return errors.New("Pi native RPC requires explicit Pi executable, provider, model, account and mount; AGY-specific flags are not supported")
		}
	} else if *piBinary != "" || *piProvider != "" || *piSession != "" || *piResume {
		return errors.New("Pi executable, provider and session flags require --harness pi")
	}
	if *harness == "claude" {
		if err := remoteworkspace.ValidateClaudeEffort(*claudeEffort); err != nil {
			return err
		}
		if *claudeResume && *claudeSession == "" {
			return errors.New("--claude-resume requires --claude-session-id")
		}
		if *mountOnly || *recoverHook || *agentPTY || *agentIsolation || *egressHosts != "" || *resume != "" || *effort != "" || *binary != "" || !filepath.IsAbs(*claudeBinary) || !filepath.IsAbs(*helper) || !filepath.IsAbs(*account) || !filepath.IsAbs(*mount) || *model == "" {
			return errors.New("Claude restricted adapter requires explicit executable, bridge helper, model, account and mount; AGY-only flags unsupported")
		}
	} else if *claudeBinary != "" || *claudeEffort != "" || *claudeSession != "" || *claudeResume {
		return errors.New("Claude executable, effort and session flags require --harness claude")
	}
	if *harness == "codex" {
		if *codexResume && *codexSession == "" {
			return errors.New("--codex-resume requires --codex-session-id")
		}
		if *mountOnly || *recoverHook || *agentPTY || *agentIsolation || *egressHosts != "" || *resume != "" || *effort != "" || *binary != "" || *helper != "" || !filepath.IsAbs(*codexBinary) || !filepath.IsAbs(*account) || !filepath.IsAbs(*mount) || *model == "" {
			return errors.New("Codex adapter requires explicit executable, model, account and mount; AGY-only flags unsupported")
		}
	} else if *codexBinary != "" || *codexSession != "" || *codexResume {
		return errors.New("Codex executable and session flags require --harness codex")
	}
	if *harness == "dsh" {
		if *dshResume && *dshSession == "" {
			return errors.New("--dsh-resume requires --dsh-session-id")
		}
		if *mountOnly || *recoverHook || *agentPTY || *agentIsolation || *egressHosts != "" || *resume != "" || *effort != "" || *binary != "" || *helper != "" || !filepath.IsAbs(*dshNode) || !filepath.IsAbs(*dshEntry) || !filepath.IsAbs(*account) || !filepath.IsAbs(*mount) || *model == "" {
			return errors.New("DSH ACP adapter requires explicit Node, DSH entry, model, account and mount; AGY-only flags unsupported")
		}
	} else if *dshNode != "" || *dshEntry != "" || *dshEffort != "" || *dshSession != "" || *dshResume {
		return errors.New("--dsh-node and --dsh-entry require --harness dsh")
	}
	if *harness == "opencode" {
		if *opencodeResume && *opencodeControllerID == "" {
			return errors.New("--opencode-resume requires --opencode-session-id")
		}
		if *mountOnly || *recoverHook || *agentPTY || *agentIsolation || *egressHosts != "" || *resume != "" || *effort != "" || *binary != "" || *helper != "" ||
			*piBinary != "" || *piProvider != "" || *piSession != "" || *piResume || *claudeBinary != "" || *claudeEffort != "" || *claudeSession != "" || *claudeResume ||
			*codexBinary != "" || *codexSession != "" || *codexResume || *dshNode != "" || *dshEntry != "" || *dshEffort != "" || *dshSession != "" || *dshResume ||
			!filepath.IsAbs(*opencodeBinary) || !filepath.IsAbs(*account) || !filepath.IsAbs(*mount) || *model == "" || (*opencodeConfigDir != "" && !filepath.IsAbs(*opencodeConfigDir)) {
			return errors.New("OpenCode ACP requires explicit executable, model, account and mount; other harness-specific flags are not supported")
		}
	} else if *opencodeBinary != "" || *opencodeConfigDir != "" || *opencodeEffort != "" || *opencodeMode != "" || *opencodeControllerID != "" || *opencodeResume {
		return errors.New("OpenCode executable, config and session flags require --harness opencode")
	}
	if fs.NArg() != 0 || *workspace == "" || (!*mountOnly && !filepath.IsAbs(*state)) || !*acknowledge || (*mountOnly && *recoverHook) || (*agentPTY && (*mountOnly || *recoverHook)) {
		return errors.New("explicit native workspace, private state and --ack-experimental required")
	}
	if *recoverJobs && (*mountOnly || *recoverHook) {
		return errors.New("--recover-jobs requires a native harness launch")
	}
	if (*agentIsolation && (*mountOnly || *recoverHook || strings.TrimSpace(*egressHosts) == "")) || (!*agentIsolation && *egressHosts != "") {
		return errors.New("--agent-isolation requires explicit --agent-egress-hosts and a native agent session")
	}
	runCtx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *allowNativeACLInherit {
		runCtx = remotefsmount.WithNativeACLInheritance(runCtx)
		_, _ = fmt.Fprintln(runtime.stderr, "Warning: inherited native NTFS ACLs may differ from requested shared POSIX modes; private modes require the separately negotiated private ACL contract.")
	}
	if *allowStagedReplace {
		runCtx = remotefsmount.WithStagedReplacement(runCtx)
		_, _ = fmt.Fprintln(runtime.stderr, "Warning: non-atomic retained replacement explicitly enabled for this workspace.")
	}
	client, profile, _, err := newWorkspaceClient(runCtx, runtime, *server)
	if err != nil {
		return err
	}
	// Long-lived FUSE mounts issue 1 MiB WAN reads/writes and 15s mutation
	// outcome recovery queries that exceed the 10s short CLI HTTP budget.
	client.SetTimeout(45 * time.Second)
	endpoint, err := url.Parse(textValueFromMap(profile, "endpoint"))
	if err != nil {
		return err
	}
	host := endpoint.Hostname()
	if host != "localhost" {
		ip := net.ParseIP(host)
		if ip == nil || !ip.IsLoopback() {
			return errors.New("native agent runner must use AWS-local loopback management endpoint")
		}
	}
	inventory, err := client.List(runCtx)
	if err != nil {
		return err
	}
	found := false
	for _, w := range inventory.Workspaces {
		if w.ID == *workspace {
			c := p.NormalizeCapabilities(w.Capabilities)
			found = w.Online && c.MountWrite && c.MountWatch && (!*agentPTY || c.RemotePTY) && (*mountOnly || *recoverHook || (c.RemoteExec && c.Approval))
		}
	}
	if !found {
		return errors.New("online separately enrolled native workspace required")
	}
	if *mountOnly {
		if !filepath.IsAbs(*mount) {
			return errors.New("absolute mount directory required")
		}
		status := &remotefsmount.WatchStatus{}
		m, lease, err := remotefsmount.MountManagedWithWatch(runCtx, client, *workspace, *mount, status)
		if err != nil {
			return err
		}
		defer printNativeMountStats(runtime.stderr, status)
		done := make(chan struct{})
		go func() { m.Wait(); close(done) }()
		var unmountErr error
		select {
		case <-done:
		case <-runCtx.Done():
			unmountErr = m.Unmount()
		case <-lease.Done:
			unmountErr = m.Unmount()
		}
		closeCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return errors.Join(unmountErr, lease.WaitClosed(closeCtx))
	}
	if *harness == "pi" {
		resolved, err := validateNativeState(*mount, *state)
		if err != nil {
			return err
		}
		tty, err := openNativeTTY()
		if err != nil {
			return err
		}
		defer tty.Close()
		session, err := remoteworkspace.StartNativePi(runCtx, client, remoteworkspace.NativePiConfig{Workspace: *workspace, Mountpoint: *mount, AccountHome: *account, Binary: *piBinary, ExecStateDir: resolved, RecoverJobs: *recoverJobs, SessionID: *piSession, ResumeSession: *piResume, Provider: *piProvider, Model: *model, Approve: tty.approve, Output: runtime.stdout, Diagnostics: runtime.stderr})
		if err != nil {
			return err
		}
		defer func() {
			retErr = errors.Join(retErr, session.Close())
			printNativeMountStats(runtime.stderr, session.Watch)
		}()
		if *piSession == "" {
			fmt.Fprintln(runtime.stderr, "Native Pi RPC session (no persistence); type /exit to close.")
		} else {
			fmt.Fprintf(runtime.stderr, "Native Pi RPC persistent session %s; type /exit to close.\n", *piSession)
		}
		for {
			prompt, err := tty.ask(session.Context(), "\npi> ")
			if errors.Is(err, io.EOF) || runCtx.Err() != nil {
				return nil
			}
			if err != nil {
				return err
			}
			if prompt == "/exit" {
				return nil
			}
			if strings.TrimSpace(prompt) == "" {
				continue
			}
			turn, cancel := context.WithTimeout(runCtx, 30*time.Minute)
			err = session.Prompt(turn, prompt)
			cancel()
			if err != nil {
				return fmt.Errorf("native Pi turn stopped without replay: %w", err)
			}
			fmt.Fprintln(runtime.stderr, "\n[stop=settled]")
		}
	}
	if *harness == "claude" {
		resolved, err := validateNativeState(*mount, *state)
		if err != nil {
			return err
		}
		tty, err := openNativeTTY()
		if err != nil {
			return err
		}
		defer tty.Close()
		session, err := remoteworkspace.StartNativeClaude(runCtx, client, remoteworkspace.NativeClaudeConfig{Workspace: *workspace, Mountpoint: *mount, AccountHome: *account, Binary: *claudeBinary, Helper: *helper, Model: *model, Effort: *claudeEffort, ExecStateDir: resolved, RecoverJobs: *recoverJobs, SessionID: *claudeSession, ResumeSession: *claudeResume, Approve: tty.approve, Output: runtime.stdout, Diagnostics: runtime.stderr})
		if err != nil {
			return err
		}
		defer func() {
			retErr = errors.Join(retErr, session.Close())
			printNativeMountStats(runtime.stderr, session.Watch)
		}()
		if *claudeSession == "" {
			fmt.Fprintln(runtime.stderr, "Native Claude restricted CLI (independent non-persistent turns); type /exit to close.")
		} else {
			fmt.Fprintf(runtime.stderr, "Native Claude persistent session %s; type /exit to close.\n", *claudeSession)
		}
		for {
			prompt, err := tty.ask(session.Context(), "\nclaude> ")
			if errors.Is(err, io.EOF) || runCtx.Err() != nil {
				return nil
			}
			if err != nil {
				return err
			}
			if prompt == "/exit" {
				return nil
			}
			if strings.TrimSpace(prompt) == "" {
				continue
			}
			turn, cancel := context.WithTimeout(runCtx, 30*time.Minute)
			err = session.Prompt(turn, prompt)
			cancel()
			if err != nil {
				return fmt.Errorf("native Claude turn stopped without replay: %w", err)
			}
			fmt.Fprintln(runtime.stderr, "\n[stop=success]")
		}
	}
	if *harness == "codex" {
		resolved, err := validateNativeState(*mount, *state)
		if err != nil {
			return err
		}
		tty, err := openNativeTTY()
		if err != nil {
			return err
		}
		defer tty.Close()
		session, err := remoteworkspace.StartNativeCodex(runCtx, client, remoteworkspace.NativeCodexConfig{Workspace: *workspace, Mountpoint: *mount, AccountHome: *account, Binary: *codexBinary, Model: *model, ExecStateDir: resolved, RecoverJobs: *recoverJobs, SessionID: *codexSession, ResumeSession: *codexResume, Approve: tty.approve, Output: runtime.stdout, Diagnostics: runtime.stderr})
		if err != nil {
			return err
		}
		defer func() {
			retErr = errors.Join(retErr, session.Close())
			printNativeMountStats(runtime.stderr, session.Watch)
		}()
		if *codexSession == "" {
			fmt.Fprintln(runtime.stderr, "Native Codex App Server (ephemeral thread, multi-turn); type /exit to close.")
		} else {
			fmt.Fprintf(runtime.stderr, "Native Codex persistent controller %s; type /exit to close.\n", *codexSession)
		}
		for {
			prompt, err := tty.ask(session.Context(), "\ncodex> ")
			if errors.Is(err, io.EOF) || runCtx.Err() != nil {
				return nil
			}
			if err != nil {
				return err
			}
			if prompt == "/exit" {
				return nil
			}
			if strings.TrimSpace(prompt) == "" {
				continue
			}
			turn, cancel := context.WithTimeout(runCtx, 30*time.Minute)
			err = session.Prompt(turn, prompt)
			cancel()
			if err != nil {
				return fmt.Errorf("native Codex turn stopped without replay: %w", err)
			}
			fmt.Fprintln(runtime.stderr, "\n[stop=completed]")
		}
	}
	if *harness == "dsh" {
		resolved, err := validateNativeState(*mount, *state)
		if err != nil {
			return err
		}
		tty, err := openNativeTTY()
		if err != nil {
			return err
		}
		defer tty.Close()
		session, err := remoteworkspace.StartNativeDSH(runCtx, client, remoteworkspace.NativeDSHConfig{Workspace: *workspace, Mountpoint: *mount, AccountHome: *account, Node: *dshNode, Entry: *dshEntry, Model: *model, Effort: *dshEffort, ExecStateDir: resolved, RecoverJobs: *recoverJobs, SessionID: *dshSession, ResumeSession: *dshResume, Approve: tty.approve, Output: runtime.stdout})
		if err != nil {
			return err
		}
		defer func() {
			retErr = errors.Join(retErr, session.Close())
			printNativeMountStats(runtime.stderr, session.Watch)
		}()
		if *dshSession == "" {
			fmt.Fprintln(runtime.stderr, "Native DSH ACP authority tools (ephemeral session); type /exit to close.")
		} else {
			fmt.Fprintf(runtime.stderr, "Native DSH ACP persistent controller %s; type /exit to close.\n", *dshSession)
		}
		for {
			prompt, err := tty.ask(session.Context(), "\ndsh> ")
			if errors.Is(err, io.EOF) || runCtx.Err() != nil {
				return nil
			}
			if err != nil {
				return err
			}
			if prompt == "/exit" {
				return nil
			}
			if strings.TrimSpace(prompt) == "" {
				continue
			}
			turn, cancel := context.WithTimeout(runCtx, 30*time.Minute)
			err = session.Prompt(turn, prompt)
			cancel()
			if err != nil {
				return fmt.Errorf("native DSH turn stopped without replay: %w", err)
			}
			fmt.Fprintln(runtime.stderr, "\n[stop=end_turn]")
		}
	}
	if *harness == "opencode" {
		resolved, err := validateNativeState(*mount, *state)
		if err != nil {
			return err
		}
		tty, err := openNativeTTY()
		if err != nil {
			return err
		}
		defer tty.Close()
		session, err := remoteworkspace.StartNativeOpenCode(runCtx, client, remoteworkspace.NativeOpenCodeConfig{
			Workspace: *workspace, Mountpoint: *mount, AccountHome: *account, Binary: *opencodeBinary, ConfigDir: *opencodeConfigDir,
			Model: *model, Effort: *opencodeEffort, Mode: *opencodeMode, ExecStateDir: resolved, RecoverJobs: *recoverJobs,
			ControllerID: *opencodeControllerID, ResumeSession: *opencodeResume, Approve: tty.approve, Authorize: tty.authorize,
			Output: runtime.stdout, Diagnostics: runtime.stderr,
		})
		if err != nil {
			return err
		}
		defer func() {
			retErr = errors.Join(retErr, session.Close())
			printNativeMountStats(runtime.stderr, session.Watch)
		}()
		if *opencodeControllerID == "" {
			fmt.Fprintln(runtime.stderr, "Native OpenCode ACP authority session (ephemeral); type /exit to close.")
		} else {
			fmt.Fprintf(runtime.stderr, "Native OpenCode ACP persistent controller %s; type /exit to close.\n", *opencodeControllerID)
		}
		for {
			prompt, err := tty.ask(session.Context(), "\nopencode> ")
			if errors.Is(err, io.EOF) || runCtx.Err() != nil {
				return nil
			}
			if err != nil {
				return err
			}
			if prompt == "/exit" {
				return nil
			}
			if strings.TrimSpace(prompt) == "" {
				continue
			}
			turn, cancel := context.WithTimeout(runCtx, 30*time.Minute)
			err = session.Prompt(turn, prompt)
			cancel()
			if err != nil {
				return fmt.Errorf("native OpenCode turn stopped without replay: %w", err)
			}
			fmt.Fprintln(runtime.stderr, "\n[stop=end_turn]")
		}
	}
	managed, err := remoteworkspace.OpenManagedHook(client, *workspace, *state)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, managed.Close()) }()
	if *recoverHook {
		if !managed.Pending() {
			return errors.New("no managed hook recovery receipt")
		}
		return managed.Recover(runCtx)
	}
	if managed.Pending() {
		return errors.New("previous hook receipt exists; stop old session and use --recover-hook")
	}
	for _, v := range []string{*mount, *account, *binary, *helper} {
		if !filepath.IsAbs(v) {
			return errors.New("absolute mount, account projection, AGY and bridge helper required")
		}
	}
	resolved, err := validateNativeState(*mount, *state)
	if err != nil {
		return err
	}
	if resolved == "" {
		return errors.New("invalid state path")
	}
	tty, err := openNativeTTY()
	if err != nil {
		return err
	}
	defer tty.Close()
	cfg := remoteworkspace.NativeACPConfig{
		Workspace: *workspace, Mountpoint: *mount, AccountHome: *account, Approve: tty.approve, ExecStateDir: resolved, RecoverJobs: *recoverJobs,
		CommandBridge: &remoteworkspace.NativeBridgeConfig{EnablePTY: *agentPTY, Binary: *helper, Install: managed.Install, Cleanup: managed.Recover},
		Agent: acpclient.Config{Command: *binary, Args: []string{"acp", "--stdio", "--sandbox"}, Model: *model, Effort: *effort, ResumeSessionID: *resume, Permissions: acpclient.FuncBroker(tty.authorize), Events: acpclient.FuncSink(func(_ context.Context, e acpclient.Event) error {
			if e.Kind == acpclient.EventMessageDelta {
				_, err := io.WriteString(runtime.stdout, e.Text)
				return err
			}
			return nil
		})},
	}
	if *agentIsolation {
		cfg.Isolation = &remoteworkspace.StrictAgentConfig{AllowedHosts: strings.Split(*egressHosts, ",")}
	}
	session, err := remoteworkspace.StartNativeACP(runCtx, client, cfg)
	if err != nil {
		return err
	}
	defer func() {
		retErr = errors.Join(retErr, session.Close())
		printNativeMountStats(runtime.stderr, session.Watch)
	}()
	fmt.Fprintf(runtime.stderr, "\nNative AGY session %s (resume=%t); type /exit to close.\n", session.Agent.SessionID(), session.Agent.CanResume())
	for {
		prompt, err := tty.ask(runCtx, "\nagy> ")
		if errors.Is(err, io.EOF) || runCtx.Err() != nil {
			return nil
		}
		if err != nil {
			return err
		}
		if prompt == "/exit" {
			return nil
		}
		if strings.TrimSpace(prompt) == "" {
			continue
		}
		turn, cancel := context.WithTimeout(runCtx, 30*time.Minute)
		reason, err := session.Agent.Prompt(turn, prompt)
		cancel()
		if err != nil {
			return fmt.Errorf("native turn stopped, resume explicitly with original session ID: %w", err)
		}
		fmt.Fprintf(runtime.stderr, "\n[stop=%s]\n", reason)
	}
}

func printNativeMountStats(out io.Writer, s *remotefsmount.WatchStatus) {
	if s == nil {
		return
	}
	raw, err := json.Marshal(s.Snapshot())
	if err == nil {
		_, _ = fmt.Fprintf(out, "\n[aih] native mount stats: %s\n", raw)
	}
}
