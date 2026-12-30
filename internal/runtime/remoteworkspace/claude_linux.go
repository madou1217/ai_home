//go:build linux

package remoteworkspace

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/madou1217/ai_home/internal/adapters/providerstorage/providerroot"
	"github.com/madou1217/ai_home/internal/adapters/remotefsmount"
)

// NativeClaudeConfig uses an already-authorized dedicated account.
// Restricted mode is application policy, not an adversarial OS sandbox.
// Default ephemeral; optional exact native session persistence.
type NativeClaudeConfig struct {
	Workspace, Mountpoint, AccountHome, Binary, Helper, Model, Effort, ExecStateDir string
	RecoverJobs                                                                     bool
	SessionID                                                                       string
	ResumeSession                                                                   bool
	Approve                                                                         Approve
	Output, Diagnostics                                                             io.Writer
}

// ValidateClaudeEffort accepts an optional vendor-advertised launch selection.
// Empty preserves the legacy vendor default; explicit values are never normalized.
func ValidateClaudeEffort(effort string) error {
	switch effort {
	case "", "low", "medium", "high", "xhigh", "max":
		return nil
	default:
		return errors.New("unsupported Claude effort; use low, medium, high, xhigh or max")
	}
}

type claudeAdapter struct{ cfg NativeClaudeConfig }

func (a claudeAdapter) Manifest() HarnessManifest {
	return HarnessManifest{ID: "claude", Protocol: "stream-json", Required: []HarnessFeature{FeatureFilesystem, FeatureWatch, FeatureExec}}
}
func (a claudeAdapter) Preflight(ctx context.Context, root string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c := a.cfg
	if err := ValidateClaudeEffort(c.Effort); err != nil {
		return err
	}
	if (c.SessionID != "" && !validLaunchID(c.SessionID)) || (c.ResumeSession && c.SessionID == "") {
		return errors.New("explicit canonical Claude session UUID required")
	}
	if !filepath.IsAbs(c.AccountHome) || !filepath.IsAbs(c.Binary) || !filepath.IsAbs(c.Helper) || !safePiName(c.Model) || c.Output == nil || c.Diagnostics == nil || c.ExecStateDir == "" {
		return errors.New("explicit Claude executable, helper, authorized profile, model and execution state required")
	}
	home, err := filepath.EvalSymlinks(c.AccountHome)
	if err != nil {
		return err
	}
	if err = privateProjection(home, root, filepath.Join("/tmp", "aih-claude-reserved")); err != nil {
		return err
	}
	profile, err := os.Lstat(filepath.Join(home, providerroot.ConfigDir("claude")))
	if err != nil || !profile.IsDir() || profile.Mode().Perm()&0077 != 0 {
		return errors.New("existing private Claude configuration directory required")
	}
	if err = validateExecStateOutsideAccount(c.ExecStateDir, home); err != nil {
		return err
	}
	for _, name := range []string{c.Binary, c.Helper} {
		binary, err := trustedStrictExecutable(name, false)
		if err != nil {
			return err
		}
		if pathsOverlap(root, binary) || pathsOverlap(home, binary) {
			return errors.New("Claude/helper executable overlaps workspace or account")
		}
	}
	return nil
}
func (a claudeAdapter) Start(ctx context.Context, w *NativeWorkspace) (HarnessHandle, error) {
	if w == nil || w.ID() != a.cfg.Workspace || w.Terminals() == nil {
		return nil, errors.New("Claude requires admitted workspace command host")
	}
	if err := a.Preflight(ctx, w.Root()); err != nil {
		return nil, err
	}
	home, err := filepath.EvalSymlinks(a.cfg.AccountHome)
	if err != nil {
		return nil, err
	}
	binary, err := trustedStrictExecutable(a.cfg.Binary, false)
	if err != nil {
		return nil, err
	}
	helper, err := trustedStrictExecutable(a.cfg.Helper, false)
	if err != nil {
		return nil, err
	}
	auth, err := loadClaudeProfileAuth(home)
	if err != nil {
		return nil, err
	}
	lifetime, cancel := context.WithCancel(ctx)
	s := &claudeSession{ctx: lifetime, cancel: cancel, host: w.Terminals(), root: w.Root(), home: home, binary: binary, helper: helper, auth: auth, cfg: a.cfg}
	if a.cfg.SessionID != "" {
		s.persistence, err = openClaudeSessionStore(w, a.cfg, home, binary, helper)
		if err != nil {
			cancel()
			return nil, err
		}
	}
	return s, nil
}

type ClaudeSession struct {
	managed *ManagedHarness
	adapter *claudeSession
	Watch   *remotefsmount.WatchStatus
}

func StartNativeClaude(ctx context.Context, client NativeClient, cfg NativeClaudeConfig) (*ClaudeSession, error) {
	registry, err := NewHarnessRegistry(claudeAdapter{cfg})
	if err != nil {
		return nil, err
	}
	managed, err := registry.Start(ctx, client, "claude", NativeWorkspaceConfig{Workspace: cfg.Workspace, Mountpoint: cfg.Mountpoint, Approve: cfg.Approve, ExecStateDir: cfg.ExecStateDir, RecoverJobs: cfg.RecoverJobs})
	if err != nil {
		return nil, err
	}
	s, ok := managed.Handle().(*claudeSession)
	if !ok {
		return nil, errors.Join(errors.New("invalid Claude adapter"), managed.Close())
	}
	go func() { <-s.ctx.Done(); _ = managed.Close() }()
	return &ClaudeSession{managed: managed, adapter: s, Watch: managed.Workspace().WatchStatus()}, nil
}
func (s *ClaudeSession) Prompt(ctx context.Context, text string) error {
	return s.adapter.prompt(ctx, text)
}
func (s *ClaudeSession) Context() context.Context { return s.adapter.ctx }
func (s *ClaudeSession) Close() error             { return s.managed.Close() }

type claudeSession struct {
	ctx                        context.Context
	cancel                     context.CancelFunc
	host                       *AuthorityTerminalHost
	persistence                *claudeSessionStore
	auth                       *claudeProfileAuth
	root, home, binary, helper string
	cfg                        NativeClaudeConfig
	mu                         sync.Mutex
	once                       sync.Once
	closeErr                   error
}
type claudeRecord struct {
	Type, Subtype, Cwd, Model string
	RuntimeVersion            string `json:"claude_code_version"`
	// Claude uses snake_case for these wire properties.
	Session    string `json:"session_id"`
	Tools      []string
	MCPServers []struct{ Name, Status string } `json:"mcp_servers"`
	IsError    bool                            `json:"is_error"`
	Message    struct {
		ID      string
		Content []struct{ Type, Text, Name string }
	}
}

func (s *claudeSession) prompt(ctx context.Context, text string) (retErr error) {
	if ctx == nil || strings.TrimSpace(text) == "" || len(text) > 128*1024 || strings.ContainsRune(text, 0) {
		return errors.New("invalid Claude prompt")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ctx.Err(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// Any failed turn invalidates this adapter rather than replaying.
	defer func() {
		if retErr != nil {
			s.cancel()
		}
	}()
	if err := s.auth.check(s.home); err != nil {
		return err
	}
	turn, cancel := scopedPTYContext(ctx, s.ctx)
	defer cancel()
	id := uuid.NewString()
	version, resolvedModel, lastMessage := "", "", ""
	if s.persistence != nil {
		id = s.persistence.record.ID
		if err := s.persistence.begin(); err != nil {
			return err
		}
		// Registered before bridge/process cleanup so the manifest commits
		// only after both have settled and the direct child exited.
		defer func() {
			if retErr != nil {
				return
			}
			if ctx.Err() != nil || s.ctx.Err() != nil {
				retErr = errors.New("Claude turn interrupted before checkpoint")
				return
			}
			s.host.mu.Lock()
			clean := !s.host.ownershipFailed && len(s.host.pending) == 0 && len(s.host.terminals) == 0
			s.host.mu.Unlock()
			if !clean {
				retErr = errors.New("Claude authority jobs not settled")
				return
			}
			retErr = s.persistence.settle(version, resolvedModel, lastMessage, text)
		}()
	}
	// Per-turn socket and config, never reuse a previous helper endpoint.
	gate := make(chan struct{})
	bridge, err := newCommandBridge(turn, s.root, "", s.host, nil, true, gate)
	if err != nil {
		return err
	}
	config := filepath.Join(bridge.dir, "claude-mcp.json")
	defer func() {
		cancel()
		if e := os.Remove(config); e != nil && !errors.Is(e, os.ErrNotExist) {
			retErr = errors.Join(retErr, e)
		}
		bridge.Close()
	}()
	raw, err := json.Marshal(map[string]any{"mcpServers": map[string]any{claudeMCPName: map[string]any{"type": "stdio", "command": s.helper, "args": []string{"claude-mcp", bridge.socket, s.root}}}})
	if err != nil {
		return err
	}
	if err = os.WriteFile(config, raw, 0600); err != nil {
		return err
	}
	// Restricted mode confines native file tools to working directories
	// and certain Claude-owned files. Managed policy still applies.
	// No project MCP or Bash, and no ambient management credentials.
	args := []string{"--print", "--restricted", "--output-format", "stream-json", "--verbose", "--input-format", "text", "--model", s.cfg.Model, "--tools", "Read,Edit,Write,Glob,Grep", "--disallowedTools", "Bash", "--permission-mode", "dontAsk", "--allowedTools", "Read", "Edit", "Write", "Glob", "Grep", claudeShellTool, "--strict-mcp-config", "--mcp-config", config, "--disable-slash-commands", "--append-system-prompt", "This workspace is mounted from its authority. Use native file tools only inside the workspace. Use mcp__aih_authority__shell for all commands, with relative paths. No local Bash. Every authority command requires human approval."}
	// Preserve the legacy argv when no effort was explicitly selected.
	if s.cfg.Effort != "" {
		args = append(args, "--effort", s.cfg.Effort)
	}
	if s.persistence == nil {
		args = append(args, "--no-session-persistence", "--session-id", id)
	} else if s.persistence.record.Turns == 0 {
		args = append(args, "--session-id", id)
	} else {
		args = append(args, "--resume", id)
	}
	// A final -- prevents a variadic CLI option from consuming stdin mode.
	args = append(args, "--")
	cmd := exec.CommandContext(turn, s.binary, args...)
	cmd.Dir = s.root
	// Only the dedicated, validated static-auth snapshot joins the clean env.
	cmd.Env = append([]string{"PATH=/usr/local/bin:/usr/bin:/bin", "HOME=" + s.home, "CLAUDE_CONFIG_DIR=" + filepath.Join(s.home, providerroot.ConfigDir("claude")), "LANG=C.UTF-8", "DISABLE_AUTOUPDATER=1"}, s.auth.environment...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	cmd.WaitDelay = 5 * time.Second
	cmd.Stdin = strings.NewReader(text)
	cmd.Stderr = s.cfg.Diagnostics
	out, write, err := os.Pipe()
	if err != nil {
		return err
	}
	defer out.Close()
	defer write.Close()
	cmd.Stdout = write
	stopRead := context.AfterFunc(turn, func() { _ = out.Close() })
	defer stopRead()
	if err = s.auth.check(s.home); err != nil {
		return err
	}
	if err = cmd.Start(); err != nil {
		return err
	}
	_ = write.Close()
	defer func() {
		if retErr != nil {
			cancel()
		}
		retErr = errors.Join(retErr, cmd.Wait())
	}()
	scanner := bufio.NewScanner(out)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	initOK, final := false, false
	allowed := map[string]bool{"Read": true, "Edit": true, "Write": true, "Glob": true, "Grep": true, claudeShellTool: true, "EndConversation": true}
	for scanner.Scan() {
		var r claudeRecord
		if json.Unmarshal(scanner.Bytes(), &r) != nil || r.Type == "" || final {
			return errors.New("invalid Claude stream")
		}
		if r.Session != "" && r.Session != id {
			return errors.New("Claude session identity differs")
		}
		switch {
		case r.Type == "system" && r.Subtype == "init":
			if initOK || r.Session != id || r.Cwd != s.root || r.Model == "" {
				return errors.New("Claude initialization mismatch")
			}
			seenShell, connected := false, false
			for _, tool := range r.Tools {
				if !allowed[tool] {
					return fmt.Errorf("unadmitted Claude tool: %q", tool)
				}
				seenShell = seenShell || tool == claudeShellTool
			}
			for _, server := range r.MCPServers {
				if server.Name != claudeMCPName {
					return errors.New("unadmitted Claude MCP server")
				}
				connected = server.Status == "connected"
			}
			if !seenShell || !connected {
				return errors.New("Claude authority tool unavailable")
			}
			if s.persistence != nil {
				prior := s.persistence.record
				if !validCodexID(r.RuntimeVersion) || !validCodexID(r.Model) || (prior.Turns > 0 && (prior.RuntimeVersion != r.RuntimeVersion || prior.ResolvedModel != r.Model)) {
					return errors.New("Claude runtime or resolved model differs")
				}
				version, resolvedModel = r.RuntimeVersion, r.Model
			}
			initOK = true
			close(gate)
		case r.Type == "assistant":
			if !initOK {
				return errors.New("Claude assistant before initialization")
			}
			if s.persistence != nil {
				if !validCodexID(r.Message.ID) || r.Message.ID == s.persistence.record.LastMessage {
					return errors.New("Claude assistant message replay or identity missing")
				}
				lastMessage = r.Message.ID
			}
			for _, part := range r.Message.Content {
				if part.Type == "tool_use" && !allowed[part.Name] {
					return errors.New("unadmitted Claude tool call")
				}
				if part.Type == "text" {
					if _, err = io.WriteString(s.cfg.Output, part.Text); err != nil {
						return err
					}
				}
			}
		case r.Type == "result":
			if !initOK || r.Session != id || r.Subtype != "success" || r.IsError {
				return errors.New("Claude turn not confirmed successful")
			}
			final = true
		}
	}
	if err = scanner.Err(); err != nil {
		return err
	}
	if !initOK || !final {
		return errors.New("Claude process ended without successful result")
	}
	return turn.Err()
}
func (s *claudeSession) Close() error {
	s.once.Do(func() {
		s.cancel()
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.persistence != nil {
			s.closeErr = errors.Join(s.closeErr, s.persistence.Close())
		}
	})
	return s.closeErr
}
