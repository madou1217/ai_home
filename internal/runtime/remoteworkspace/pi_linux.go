//go:build linux

package remoteworkspace

import (
	"bufio"
	"context"
	_ "embed"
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
	"github.com/madou1217/ai_home/internal/adapters/remotefsmount"
)

//go:embed assets/pi-native.ts
var nativePiExtension []byte

// NativePiConfig takes an already-authorized dedicated Pi profile.
// The caller selects the model provider independently from the Pi harness.
// This first adapter is an explicit no-session RPC mode, not a TUI or
// a claim of OS isolation or provider session resume.
type NativePiConfig struct {
	ExecStateDir                                                string
	RecoverJobs                                                 bool
	Workspace, Mountpoint, AccountHome, Binary, Provider, Model string
	Approve                                                     Approve
	Output, Diagnostics                                         io.Writer
}
type piAdapter struct{ cfg NativePiConfig }

func (a piAdapter) Manifest() HarnessManifest {
	return HarnessManifest{ID: "pi", Protocol: "rpc-jsonl", Required: []HarnessFeature{FeatureFilesystem, FeatureWatch, FeatureExec}}
}
func safePiName(v string) bool {
	return v != "" && len(v) <= 256 && !strings.HasPrefix(v, "-") && !strings.ContainsAny(v, "\x00\r\n")
}
func (a piAdapter) Preflight(ctx context.Context, root string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	cfg := a.cfg
	if !filepath.IsAbs(cfg.AccountHome) || !filepath.IsAbs(cfg.Binary) || !safePiName(cfg.Provider) || !safePiName(cfg.Model) || cfg.Output == nil || cfg.Diagnostics == nil {
		return errors.New("explicit Pi executable, authorized private profile, provider and model required")
	}
	home, err := filepath.EvalSymlinks(cfg.AccountHome)
	if err != nil {
		return err
	}
	binary, err := trustedStrictExecutable(cfg.Binary, false)
	if err != nil {
		return err
	}
	if pathsOverlap(root, home) || pathsOverlap(root, binary) {
		return errors.New("Pi profile and executable must be outside workspace")
	}
	if err = validateExecStateOutsideAccount(cfg.ExecStateDir, home); err != nil {
		return err
	}
	// This is a private profile, not the ambient host HOME or a mount.
	if err = privateProjection(home, root, filepath.Join("/tmp", "aih-pi-reserved")); err != nil {
		return err
	}
	return nil
}
func (a piAdapter) Start(ctx context.Context, w *NativeWorkspace) (HarnessHandle, error) {
	return startPiAdapter(ctx, w, a.cfg)
}

type PiSession struct {
	managed *ManagedHarness
	adapter *piRPCSession
	Watch   *remotefsmount.WatchStatus
}

func StartNativePi(ctx context.Context, client NativeClient, cfg NativePiConfig) (*PiSession, error) {
	registry, err := NewHarnessRegistry(piAdapter{cfg: cfg})
	if err != nil {
		return nil, err
	}
	managed, err := registry.Start(ctx, client, "pi", NativeWorkspaceConfig{Workspace: cfg.Workspace, Mountpoint: cfg.Mountpoint, Approve: cfg.Approve, ExecStateDir: cfg.ExecStateDir, RecoverJobs: cfg.RecoverJobs})
	if err != nil {
		return nil, err
	}
	adapter, ok := managed.Handle().(*piRPCSession)
	if !ok {
		return nil, errors.Join(errors.New("invalid Pi adapter session"), managed.Close())
	}
	go func() { <-adapter.ctx.Done(); _ = managed.Close() }()
	return &PiSession{managed: managed, adapter: adapter, Watch: managed.Workspace().WatchStatus()}, nil
}
func (s *PiSession) Prompt(ctx context.Context, text string) error {
	return s.adapter.prompt(ctx, text)
}
func (s *PiSession) Close() error             { return s.managed.Close() }
func (s *PiSession) Context() context.Context { return s.adapter.ctx }

type piRPCSession struct {
	ctx              context.Context
	cancel           context.CancelFunc
	bridge           *NativeCommandBridge
	extension, ready string
	input, output    *os.File
	frames           chan json.RawMessage
	done             chan struct{}
	readDone         chan struct{}
	sink             io.Writer
	mu               sync.Mutex
	once             sync.Once
	closeErr         error
}

const piRPCFrameLimit = 4 * 1024 * 1024

type piRPCRecord struct {
	Type                  string
	ID                    string
	Command               string
	Success               bool
	Aborted               bool
	Data                  json.RawMessage
	Message               json.RawMessage
	AssistantMessageEvent struct{ Type, Delta string }
}

func startPiAdapter(ctx context.Context, w *NativeWorkspace, cfg NativePiConfig) (session *piRPCSession, retErr error) {
	if w == nil || w.ID() != cfg.Workspace || w.Terminals() == nil {
		return nil, errors.New("Pi requires an admitted workspace command host")
	}
	if err := (piAdapter{cfg: cfg}).Preflight(ctx, w.Root()); err != nil {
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
	lifetime, cancel := context.WithCancel(ctx)
	bridge, err := startDirectShellBridge(lifetime, w.Root(), w.Terminals())
	if err != nil {
		cancel()
		return nil, err
	}
	s := &piRPCSession{ctx: lifetime, cancel: cancel, bridge: bridge, extension: filepath.Join(bridge.dir, "native-pi.ts"), ready: filepath.Join(bridge.dir, "ready"), frames: make(chan json.RawMessage, 16), done: make(chan struct{}), readDone: make(chan struct{}), sink: cfg.Output}
	started := false
	success := false
	defer func() {
		if !success {
			if started {
				retErr = errors.Join(retErr, s.Close())
			} else {
				cancel()
				if s.input != nil {
					s.input.Close()
				}
				if s.output != nil {
					s.output.Close()
				}
				_ = os.Remove(s.extension)
				_ = os.Remove(s.ready)
				bridge.Close()
			}
		}
	}()
	if err = os.WriteFile(s.extension, nativePiExtension, 0600); err != nil {
		return nil, err
	}
	nonce := uuid.NewString()
	inRead, inWrite, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer inRead.Close()
	s.input = inWrite
	outRead, outWrite, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer outWrite.Close()
	s.output = outRead
	// No ambient account tokens, user-supplied flags, project extensions,
	// MCP servers, or built-in Bash admission before our ready receipt.
	args := []string{"-C", w.Root(), "--", binary, "--mode", "rpc", "--no-session", "--no-extensions", "--no-mcp", "--no-skills", "--no-prompt-templates", "--no-themes", "--tools", "read,edit,write", "--extension", s.extension, "--provider", cfg.Provider, "--model", cfg.Model}
	command := exec.CommandContext(lifetime, "/usr/bin/env", args...)
	command.Dir = "/"
	command.Env = []string{"PATH=/usr/local/bin:/usr/bin:/bin", "HOME=" + home, "PI_CODING_AGENT_DIR=" + home, "LANG=C.UTF-8", "AIH_NATIVE_ROOT=" + w.Root(), "AIH_NATIVE_SOCKET=" + bridge.socket, "AIH_NATIVE_READY_FILE=" + s.ready, "AIH_NATIVE_READY_NONCE=" + nonce}
	command.Stdin = inRead
	command.Stdout = outWrite
	command.Stderr = cfg.Diagnostics
	command.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	command.WaitDelay = 5 * time.Second
	if err = command.Start(); err != nil {
		return nil, err
	}
	started = true
	_ = inRead.Close()
	_ = outWrite.Close()
	go s.readFrames()
	go func() { _ = command.Wait(); cancel(); close(s.done) }()
	go func() { <-lifetime.Done(); _ = s.input.Close(); _ = s.output.Close() }()
	boot, stop := context.WithTimeout(lifetime, 30*time.Second)
	defer stop()
	var state struct {
		Model                     *struct{ ID, Provider string }
		IsStreaming, IsCompacting *bool
		PendingMessageCount       *int
	}
	if err = s.getState(boot, &state); err != nil {
		return nil, err
	}
	info, err := os.Lstat(s.ready)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() != int64(len(nonce)) {
		return nil, errors.New("invalid native Pi readiness receipt")
	}
	proof, err := os.ReadFile(s.ready)
	if err != nil || string(proof) != nonce || state.Model == nil || state.Model.ID != cfg.Model || state.Model.Provider != cfg.Provider || state.IsStreaming == nil || state.IsCompacting == nil || state.PendingMessageCount == nil || *state.IsStreaming || *state.IsCompacting || *state.PendingMessageCount != 0 {
		return nil, errors.New("native Pi readiness, model or idle state not confirmed")
	}
	success = true
	return s, nil
}
func (s *piRPCSession) readFrames() {
	defer close(s.readDone)
	defer close(s.frames)
	reader := bufio.NewReaderSize(s.output, piRPCFrameLimit+1)
	for {
		line, err := reader.ReadSlice('\n')
		if err != nil || len(line) > piRPCFrameLimit {
			s.cancel()
			return
		}
		if !json.Valid(line) {
			s.cancel()
			return
		}
		frame := append(json.RawMessage(nil), line...)
		select {
		case s.frames <- frame:
		case <-s.ctx.Done():
			return
		}
	}
}
func (s *piRPCSession) receive(ctx context.Context) (piRPCRecord, error) {
	var r piRPCRecord
	select {
	case <-ctx.Done():
		return r, ctx.Err()
	case <-s.ctx.Done():
		return r, errors.New("Pi RPC session ended")
	case raw, ok := <-s.frames:
		if !ok || json.Unmarshal(raw, &r) != nil || r.Type == "" {
			return r, errors.New("invalid Pi RPC record")
		}
		if r.Type == "extension_ui_request" {
			return r, errors.New("unsupported Pi extension UI request")
		}
		return r, nil
	}
}
func (s *piRPCSession) send(ctx context.Context, command string, data map[string]any) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	id := uuid.NewString()
	data["id"], data["type"] = id, command
	raw, err := json.Marshal(data)
	if err != nil || len(raw) > 256*1024 {
		return "", errors.New("invalid Pi RPC command")
	}
	// Cancellation terminates this session, so a blocked pipe write
	// cannot silently submit a prompt after its caller has cancelled.
	stop := context.AfterFunc(ctx, s.cancel)
	defer stop()
	frame := append(raw, '\n')
	n, err := s.input.Write(frame)
	if err == nil && n != len(frame) {
		err = io.ErrShortWrite
	}
	return id, err
}
func (s *piRPCSession) getState(ctx context.Context, out any) error {
	id, err := s.send(ctx, "get_state", map[string]any{})
	if err != nil {
		return err
	}
	for {
		r, err := s.receive(ctx)
		if err != nil {
			return err
		}
		if r.Type != "response" {
			continue
		}
		if r.ID != id || r.Command != "get_state" || !r.Success {
			return errors.New("Pi state request rejected")
		}
		if json.Unmarshal(r.Data, out) != nil {
			return errors.New("invalid Pi state")
		}
		return nil
	}
}
func (s *piRPCSession) prompt(ctx context.Context, text string) (retErr error) {
	if ctx == nil || strings.TrimSpace(text) == "" || len(text) > 128*1024 || strings.ContainsRune(text, 0) {
		return errors.New("invalid Pi prompt")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ctx.Err(); err != nil {
		return err
	}
	// On ambiguous submission or malformed/aborted turn, stop this
	// adapter rather than replaying a prompt or guessing its completion.
	defer func() {
		if retErr != nil {
			s.cancel()
		}
	}()
	id, err := s.send(ctx, "prompt", map[string]any{"message": text})
	if err != nil {
		return err
	}
	accepted, settled, started := false, false, false
	lastStop := ""
	for !accepted || !settled {
		r, err := s.receive(ctx)
		if err != nil {
			return err
		}
		switch r.Type {
		case "response":
			var data struct{ Disposition string }
			if accepted || r.ID != id || r.Command != "prompt" || !r.Success || json.Unmarshal(r.Data, &data) != nil || data.Disposition != "started" {
				return errors.New("Pi prompt not confirmed started")
			}
			accepted = true
		case "agent_start":
			started = true
		case "message_update":
			if r.AssistantMessageEvent.Type == "text_delta" {
				if _, err = io.WriteString(s.sink, r.AssistantMessageEvent.Delta); err != nil {
					return err
				}
			}
		case "message_end":
			var m struct{ Role, StopReason string }
			if json.Unmarshal(r.Message, &m) != nil {
				return errors.New("invalid Pi message completion")
			}
			if m.Role == "assistant" {
				lastStop = m.StopReason
			}
		case "agent_settled":
			if !started || r.Aborted || settled {
				return errors.New("Pi turn aborted or invalid completion")
			}
			settled = true
		}
	}
	if lastStop != "stop" {
		return fmt.Errorf("Pi turn did not end with a successful assistant stop: %q", lastStop)
	}
	return ctx.Err()
}
func (s *piRPCSession) Close() error {
	s.once.Do(func() {
		s.cancel()
		_ = s.input.Close()
		_ = s.output.Close()
		select {
		case <-s.done:
		case <-time.After(10 * time.Second):
			s.closeErr = errors.New("Pi process termination unconfirmed")
		}
		select {
		case <-s.readDone:
		case <-time.After(2 * time.Second):
			s.closeErr = errors.Join(s.closeErr, errors.New("Pi RPC reader did not stop"))
		}
		_ = os.Remove(s.ready)
		_ = os.Remove(s.extension)
		s.bridge.Close()
	})
	return s.closeErr
}
