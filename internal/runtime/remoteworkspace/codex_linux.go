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
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/madou1217/ai_home/internal/adapters/providerstorage/providerroot"
	"github.com/madou1217/ai_home/internal/adapters/remotefsmount"
)

type NativeCodexConfig struct {
	Workspace, Mountpoint, AccountHome, Binary, Model, ExecStateDir string
	RecoverJobs                                                     bool
	SessionID                                                       string
	ResumeSession                                                   bool
	Approve                                                         Approve
	Output, Diagnostics                                             io.Writer
}
type codexNativeAdapter struct{ cfg NativeCodexConfig }

func (a codexNativeAdapter) Manifest() HarnessManifest {
	return HarnessManifest{ID: "codex", Protocol: "app-server-jsonl", Required: []HarnessFeature{FeatureFilesystem, FeatureWatch, FeatureExec}}
}
func (a codexNativeAdapter) Preflight(ctx context.Context, root string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c := a.cfg
	if (c.SessionID != "" && !validLaunchID(c.SessionID)) || (c.ResumeSession && c.SessionID == "") {
		return errors.New("explicit canonical Codex session UUID required")
	}
	if !filepath.IsAbs(c.AccountHome) || !filepath.IsAbs(c.Binary) || !safePiName(c.Model) || c.ExecStateDir == "" || c.Output == nil || c.Diagnostics == nil {
		return errors.New("explicit Codex executable, model, private account and execution state required")
	}
	home, err := filepath.EvalSymlinks(c.AccountHome)
	if err != nil {
		return err
	}
	if err = privateProjection(home, root, "/tmp/aih-codex-reserved"); err != nil {
		return err
	}
	if err = validateExecStateOutsideAccount(c.ExecStateDir, home); err != nil {
		return err
	}
	profile := filepath.Join(home, providerroot.ConfigDir("codex"))
	info, err := os.Lstat(profile)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return errors.New("existing private Codex configuration directory required")
	}
	// This adapter selects standard OpenAI auth. Do not inherit arbitrary
	// provider hooks, MCP servers, shell rules or custom config.
	config := filepath.Join(profile, "config.toml")
	info, err = os.Lstat(config)
	if err == nil {
		if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > 4096 {
			return errors.New("unsafe Codex configuration")
		}
		b, err := os.ReadFile(config)
		if err != nil || strings.TrimSpace(string(b)) != "" {
			return errors.New("dedicated Codex profile must have empty or absent config.toml")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	binary, err := trustedStrictExecutable(c.Binary, false)
	if err != nil {
		return err
	}
	if pathsOverlap(root, binary) || pathsOverlap(home, binary) {
		return errors.New("Codex binary overlaps workspace or account")
	}
	return nil
}
func (a codexNativeAdapter) Start(ctx context.Context, w *NativeWorkspace) (HarnessHandle, error) {
	return startNativeCodex(ctx, w, a.cfg)
}

type CodexSession struct {
	managed *ManagedHarness
	adapter *codexNativeSession
	Watch   *remotefsmount.WatchStatus
}

func StartNativeCodex(ctx context.Context, client NativeClient, cfg NativeCodexConfig) (*CodexSession, error) {
	registry, err := NewHarnessRegistry(codexNativeAdapter{cfg})
	if err != nil {
		return nil, err
	}
	m, err := registry.Start(ctx, client, "codex", NativeWorkspaceConfig{Workspace: cfg.Workspace, Mountpoint: cfg.Mountpoint, Approve: cfg.Approve, ExecStateDir: cfg.ExecStateDir, RecoverJobs: cfg.RecoverJobs})
	if err != nil {
		return nil, err
	}
	s, ok := m.Handle().(*codexNativeSession)
	if !ok {
		return nil, errors.Join(errors.New("invalid Codex adapter"), m.Close())
	}
	go func() { <-s.ctx.Done(); _ = m.Close() }()
	return &CodexSession{managed: m, adapter: s, Watch: m.Workspace().WatchStatus()}, nil
}
func (s *CodexSession) Prompt(ctx context.Context, text string) error {
	return s.adapter.prompt(ctx, text)
}
func (s *CodexSession) Context() context.Context { return s.adapter.ctx }
func (s *CodexSession) Close() error             { return s.managed.Close() }

type codexNativeSession struct {
	ctx                 context.Context
	cancel              context.CancelFunc
	host                *AuthorityTerminalHost
	persistence         *codexSessionStore
	files               *os.Root
	root, thread, model string
	in, out             *os.File
	messages            chan codexNativeMessage
	done, readDone      chan struct{}
	sink                io.Writer
	next                uint64
	mu                  sync.Mutex
	once                sync.Once
	closeErr            error
}
type codexNativeMessage struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	Result json.RawMessage `json:"result"`
	Error  json.RawMessage `json:"error"`
}
type codexTurnRef struct{ ID, Status string }
type codexTurnEvent struct {
	ThreadID string
	Turn     codexTurnRef
}

func startNativeCodex(ctx context.Context, w *NativeWorkspace, cfg NativeCodexConfig) (_ *codexNativeSession, retErr error) {
	if w == nil || w.ID() != cfg.Workspace || w.Terminals() == nil {
		return nil, errors.New("Codex requires admitted workspace host")
	}
	if err := (codexNativeAdapter{cfg}).Preflight(ctx, w.Root()); err != nil {
		return nil, err
	}
	home, err := filepath.EvalSymlinks(cfg.AccountHome)
	if err != nil {
		return nil, err
	}
	binary, err := trustedStrictExecutable(cfg.Binary, false)
	if err != nil {
		return nil, err
	}
	files, err := os.OpenRoot(w.Root())
	if err != nil {
		return nil, err
	}
	lifetime, cancel := context.WithCancel(ctx)
	s := &codexNativeSession{ctx: lifetime, cancel: cancel, host: w.Terminals(), files: files, root: w.Root(), model: cfg.Model, messages: make(chan codexNativeMessage, 32), done: make(chan struct{}), readDone: make(chan struct{}), sink: cfg.Output}
	started, success := false, false
	defer func() {
		if !success {
			if started {
				retErr = errors.Join(retErr, s.Close())
			} else {
				cancel()
				if s.in != nil {
					s.in.Close()
				}
				if s.out != nil {
					s.out.Close()
				}
				files.Close()
				if s.persistence != nil {
					retErr = errors.Join(retErr, s.persistence.Close())
				}
			}
		}
	}()
	if cfg.SessionID != "" {
		s.persistence, err = openCodexSessionStore(w, cfg, home, binary)
		if err != nil {
			return nil, err
		}
	}
	if cfg.ResumeSession && s.persistence == nil {
		return nil, errors.New("persistent Codex checkpoint required for resume")
	}
	read, write, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer read.Close()
	s.in = write
	readOut, writeOut, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer writeOut.Close()
	s.out = readOut
	args := []string{"app-server", "--listen", "stdio://", "-c", "features.shell_tool=false", "-c", "features.unified_exec=false", "-c", "project_doc_max_bytes=0", "-c", "web_search=\"disabled\""}
	cmd := exec.CommandContext(lifetime, binary, args...)
	// No workspace instructions or ambient account tokens in process startup.
	cmd.Dir = home
	cmd.Env = []string{"PATH=/usr/local/bin:/usr/bin:/bin", "HOME=" + home, "CODEX_HOME=" + filepath.Join(home, providerroot.ConfigDir("codex")), "LANG=C.UTF-8"}
	cmd.Stdin = read
	cmd.Stdout = writeOut
	cmd.Stderr = cfg.Diagnostics
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	cmd.WaitDelay = 5 * time.Second
	if err = cmd.Start(); err != nil {
		return nil, err
	}
	started = true
	_ = read.Close()
	_ = writeOut.Close()
	go s.readLoop()
	go func() { _ = cmd.Wait(); cancel(); close(s.done) }()
	go func() { <-lifetime.Done(); _ = s.in.Close(); _ = s.out.Close() }()
	boot, stop := context.WithTimeout(lifetime, 60*time.Second)
	defer stop()
	var init struct{ CodexHome, PlatformOs, UserAgent string }
	if err = s.request(boot, "initialize", map[string]any{"clientInfo": map[string]any{"name": "aih-native-workspace", "version": "1.0.0"}, "capabilities": map[string]any{"experimentalApi": true, "explicitGatewayOauth": true}}, &init); err != nil {
		return nil, err
	}
	if init.CodexHome != filepath.Join(home, providerroot.ConfigDir("codex")) || init.PlatformOs != "linux" || init.UserAgent == "" {
		return nil, errors.New("Codex runtime identity mismatch")
	}
	if cfg.ResumeSession && s.persistence.record.RuntimeIdentity != init.UserAgent {
		return nil, errors.New("Codex runtime version changed; explicit session migration required")
	}
	if err = s.send(boot, map[string]any{"method": "initialized"}); err != nil {
		return nil, err
	}
	var thread struct {
		Cwd, Model, ModelProvider, ApprovalPolicy string
		Sandbox                                   struct {
			Type          string
			NetworkAccess bool
		}
		Thread codexThreadState
	}
	params := map[string]any{"cwd": s.root, "model": cfg.Model, "modelProvider": "openai", "allowProviderModelFallback": false, "ephemeral": true, "approvalPolicy": "never", "sandbox": "read-only", "environments": []any{}, "runtimeWorkspaceRoots": []string{s.root}, "dynamicTools": codexDynamicTools(), "config": map[string]any{"features.shell_tool": false, "features.unified_exec": false, "project_doc_max_bytes": 0, "web_search": "disabled"}, "developerInstructions": "Use only the supplied authority dynamic tools. Files are on the real mounted workspace, not a mirror. Use read_file, list_directory, create_file, replace_file and run_command; paths must be relative. Do not execute local commands or use local tools. Each remote command needs human approval."}
	method := "thread/start"
	if s.persistence != nil {
		params["ephemeral"] = false
		params["historyMode"] = "legacy"
		if cfg.ResumeSession {
			method = "thread/resume"
			for _, k := range []string{"ephemeral", "historyMode", "dynamicTools", "environments", "allowProviderModelFallback"} {
				delete(params, k)
			}
			params["threadId"] = s.persistence.record.Thread
			params["excludeTurns"] = true
		}
	}
	if err = s.request(boot, method, params, &thread); err != nil {
		return nil, err
	}
	if thread.Cwd != s.root || thread.Thread.Cwd != s.root || thread.Model != cfg.Model || thread.ModelProvider != "openai" || thread.ApprovalPolicy != "never" || thread.Sandbox.Type != "readOnly" || thread.Sandbox.NetworkAccess || thread.Thread.Ephemeral != (s.persistence == nil) || !validCodexID(thread.Thread.ID) {
		return nil, errors.New("Codex thread policy or environment not confirmed")
	}
	if !bytes.Equal(bytes.TrimSpace(thread.Thread.Environments), []byte("[]")) {
		if !cfg.ResumeSession {
			return nil, errors.New("Codex thread environment not confirmed")
		}
		thread.Thread, err = s.clearResumedEnvironment(boot, thread.Thread)
		if err != nil {
			return nil, err
		}
	}
	s.thread = thread.Thread.ID
	if s.persistence != nil {
		if cfg.ResumeSession {
			if thread.Thread.ID != s.persistence.record.Thread {
				return nil, errors.New("Codex resume returned another thread")
			}
			if err = s.persistentThread(boot, s.persistence.record.LastTurn); err != nil {
				return nil, err
			}
		}
		if err = s.persistence.boot(thread.Thread, init.UserAgent); err != nil {
			return nil, err
		}
	}
	success = true
	return s, nil
}
func validCodexID(v string) bool {
	return len(v) > 0 && len(v) <= 128 && !strings.ContainsAny(v, "\x00\r\n")
}
func (s *codexNativeSession) readLoop() {
	defer close(s.readDone)
	defer close(s.messages)
	defer s.cancel()
	scanner := bufio.NewScanner(s.out)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		var r codexNativeMessage
		if json.Unmarshal(scanner.Bytes(), &r) != nil || (r.Method == "" && len(r.ID) == 0) {
			return
		}
		select {
		case s.messages <- r:
		case <-s.ctx.Done():
			return
		default:
			return
		}
	}
}
func (s *codexNativeSession) send(ctx context.Context, v any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	raw, err := json.Marshal(v)
	if err != nil || len(raw) > 4*1024*1024 {
		return errors.New("invalid Codex RPC frame")
	}
	stop := context.AfterFunc(ctx, s.cancel)
	defer stop()
	frame := append(raw, '\n')
	n, err := s.in.Write(frame)
	if err == nil && n != len(frame) {
		err = io.ErrShortWrite
	}
	return err
}
func (s *codexNativeSession) receive(ctx context.Context) (codexNativeMessage, error) {
	var r codexNativeMessage
	select {
	case <-ctx.Done():
		return r, ctx.Err()
	case <-s.ctx.Done():
		return r, errors.New("Codex app-server disconnected")
	case r, ok := <-s.messages:
		if !ok {
			return r, errors.New("Codex stream closed")
		}
		return r, nil
	}
}
func (s *codexNativeSession) request(ctx context.Context, method string, params any, out any) error {
	s.next++
	id := s.next
	if err := s.send(ctx, map[string]any{"id": id, "method": method, "params": params}); err != nil {
		return err
	}
	for {
		r, err := s.receive(ctx)
		if err != nil {
			return err
		}
		if r.Method != "" {
			if len(r.ID) != 0 {
				return errors.New("unexpected Codex server request before admission")
			}
			if s.persistence != nil {
				switch r.Method {
				case "turn/started", "item/started", "item/agentMessage/delta", "error":
					return errors.New("unexpected Codex activity during persistence boundary")
				}
			}
			continue
		}
		if string(r.ID) != strconv.FormatUint(id, 10) || len(r.Error) != 0 || json.Unmarshal(r.Result, out) != nil {
			return errors.New("Codex RPC rejected or response identity mismatch: " + method)
		}
		return nil
	}
}
func (s *codexNativeSession) prompt(ctx context.Context, text string) (retErr error) {
	if ctx == nil || strings.TrimSpace(text) == "" || len(text) > 128*1024 || strings.ContainsRune(text, 0) {
		return errors.New("invalid Codex prompt")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ctx.Err(); err != nil {
		return err
	}
	turnCtx, stop := scopedPTYContext(ctx, s.ctx)
	defer stop()
	defer func() {
		if retErr != nil {
			s.cancel()
		}
	}()
	if s.persistence != nil {
		if err := s.persistence.begin(); err != nil {
			return err
		}
	}
	s.next++
	id := s.next
	params := map[string]any{"threadId": s.thread, "cwd": s.root, "model": s.model, "approvalPolicy": "never", "sandboxPolicy": map[string]any{"type": "readOnly", "networkAccess": false}, "environments": []any{}, "clientUserMessageId": uuid.NewString(), "input": []any{map[string]any{"type": "text", "text": text, "text_elements": []any{}}}}
	if err := s.send(turnCtx, map[string]any{"id": id, "method": "turn/start", "params": params}); err != nil {
		return err
	}
	accepted, finished := false, false
	turnID := ""
	seenCalls := make(map[string]bool)
	seenRequests := make(map[string]bool)
	messageDeltas := make(map[string]bool)
	started := false
	bind := func(v string) bool {
		if !validCodexID(v) || turnID != "" && turnID != v {
			return false
		}
		turnID = v
		return true
	}
	for !accepted || !finished {
		r, err := s.receive(turnCtx)
		if err != nil {
			return err
		}
		if r.Method == "" {
			var out struct{ Turn codexTurnRef }
			if accepted || string(r.ID) != strconv.FormatUint(id, 10) || len(r.Error) != 0 || json.Unmarshal(r.Result, &out) != nil || !bind(out.Turn.ID) {
				return errors.New("Codex turn start unconfirmed")
			}
			accepted = true
			continue
		}
		if len(r.ID) != 0 {
			key := string(r.ID)
			if !validCodexRPCID(r.ID) || seenRequests[key] {
				return errors.New("invalid or duplicate Codex RPC request ID")
			}
			seenRequests[key] = true
			if r.Method != "item/tool/call" || finished {
				return errors.New("unadmitted Codex server request")
			}
			var call struct {
				ThreadID, TurnID, CallID, Tool string
				Namespace                      *string
				SupportedResultFormat          *string
				Arguments                      json.RawMessage
			}
			if strictClaudeJSON(r.Params, &call) != nil || turnID == "" || call.ThreadID != s.thread || call.TurnID != turnID || call.Namespace != nil || !validCodexID(call.CallID) || !codexToolAllowed(call.Tool) || seenCalls[call.CallID] || len(seenCalls) >= 4096 {
				return errors.New("invalid, duplicate or unadmitted Codex tool call")
			}
			// Codex 0.174 also accepts contentItems when it advertises structuredContent.
			if call.SupportedResultFormat != nil && *call.SupportedResultFormat != "structuredContent" {
				return errors.New("unsupported Codex dynamic tool result format")
			}
			seenCalls[call.CallID] = true
			result := (&authorityToolHost{root: s.root, files: s.files, host: s.host}).tool(turnCtx, call.Tool, call.Arguments)
			if result.Fatal != nil {
				return result.Fatal
			}
			if err = s.send(turnCtx, map[string]any{"id": r.ID, "result": map[string]any{"success": result.Success, "contentItems": []any{map[string]any{"type": "inputText", "text": result.Text}}}}); err != nil {
				return err
			}
			continue
		}
		switch r.Method {
		case "turn/started", "turn/completed":
			var ev codexTurnEvent
			if json.Unmarshal(r.Params, &ev) != nil || ev.ThreadID != s.thread || !bind(ev.Turn.ID) {
				return errors.New("Codex turn event identity mismatch")
			}
			if r.Method == "turn/started" {
				if started || finished || ev.Turn.Status != "inProgress" {
					return errors.New("invalid Codex turn start event")
				}
				started = true
			}
			if r.Method == "turn/completed" {
				if finished || ev.Turn.Status != "completed" {
					return fmt.Errorf("Codex turn ended without success: %q", ev.Turn.Status)
				}
				finished = true
			}
		case "item/agentMessage/delta":
			var ev struct{ ThreadID, TurnID, ItemID, Delta string }
			if json.Unmarshal(r.Params, &ev) != nil || ev.ThreadID != s.thread || turnID == "" || ev.TurnID != turnID {
				return errors.New("Codex message identity mismatch")
			}
			if !validCodexID(ev.ItemID) || (!messageDeltas[ev.ItemID] && len(messageDeltas) >= 4096) {
				return errors.New("Codex message identity limit")
			}
			messageDeltas[ev.ItemID] = true
			if _, err = io.WriteString(s.sink, ev.Delta); err != nil {
				return err
			}
		case "item/started", "item/completed":
			var ev struct {
				ThreadID, TurnID string
				Item             struct{ Type, Tool, ID, Text string }
			}
			if json.Unmarshal(r.Params, &ev) != nil || ev.ThreadID != s.thread || turnID == "" || ev.TurnID != turnID {
				return errors.New("Codex item identity mismatch")
			}
			switch ev.Item.Type {
			case "userMessage", "reasoning", "plan", "contextCompaction", "functionCallOutput":
			case "agentMessage":
				if !validCodexID(ev.Item.ID) {
					return errors.New("invalid Codex message identity")
				}
				if r.Method == "item/completed" && !messageDeltas[ev.Item.ID] {
					if len(messageDeltas) >= 4096 {
						return errors.New("Codex message identity limit")
					}
					messageDeltas[ev.Item.ID] = true
					if _, err = io.WriteString(s.sink, ev.Item.Text); err != nil {
						return err
					}
				}
			case "dynamicToolCall":
				if !codexToolAllowed(ev.Item.Tool) {
					return errors.New("unadmitted Codex dynamic item")
				}
			default:
				return fmt.Errorf("unadmitted Codex item: %q", ev.Item.Type)
			}
		case "error":
			return errors.New("Codex reported a turn error")
		}
	}
	if err := turnCtx.Err(); err != nil {
		return err
	}
	if s.persistence != nil {
		s.host.mu.Lock()
		clean := !s.host.ownershipFailed && len(s.host.pending) == 0 && len(s.host.terminals) == 0
		s.host.mu.Unlock()
		if !clean {
			return errors.New("Codex authority jobs not settled")
		}
		if turnID == s.persistence.record.LastTurn {
			return errors.New("Codex completed turn identity repeated")
		}
		if err := s.persistentThread(turnCtx, turnID); err != nil {
			return err
		}
	}
	return turnCtx.Err()
}
func (s *codexNativeSession) Close() error {
	s.once.Do(func() {
		s.cancel()
		_ = s.in.Close()
		_ = s.out.Close()
		s.mu.Lock()
		defer s.mu.Unlock()
		confirmed := false
		select {
		case <-s.done:
			confirmed = true
		case <-time.After(10 * time.Second):
			s.closeErr = errors.New("Codex process termination unconfirmed")
		}
		select {
		case <-s.readDone:
		case <-time.After(2 * time.Second):
			s.closeErr = errors.Join(s.closeErr, errors.New("Codex reader termination unconfirmed"))
		}
		if s.persistence != nil {
			if !confirmed {
				s.closeErr = errors.Join(s.closeErr, s.persistence.markDirty())
			}
			s.closeErr = errors.Join(s.closeErr, s.persistence.Close())
		}
		s.closeErr = errors.Join(s.closeErr, s.files.Close())
	})
	return s.closeErr
}

func validCodexRPCID(raw json.RawMessage) bool {
	if len(raw) == 0 || len(raw) > 256 {
		return false
	}
	if raw[0] == '"' {
		var id string
		return json.Unmarshal(raw, &id) == nil && validCodexID(id)
	}
	_, err := strconv.ParseInt(string(raw), 10, 64)
	return err == nil
}
