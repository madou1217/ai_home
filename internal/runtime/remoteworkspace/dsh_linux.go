//go:build linux

package remoteworkspace

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/agy/acpclient"
	"github.com/madou1217/ai_home/internal/adapters/remotefsmount"
)

const supportedDSHVersion = "0.2.1-rc.5"

type NativeDSHConfig struct {
	Workspace, Mountpoint, AccountHome, Node, Entry, Model, Effort, ExecStateDir string
	RecoverJobs                                                                  bool
	SessionID                                                                    string
	ResumeSession                                                                bool
	Approve                                                                      Approve
	Output                                                                       io.Writer
}
type dshAdapter struct{ cfg NativeDSHConfig }

func (a dshAdapter) Manifest() HarnessManifest {
	return HarnessManifest{ID: "dsh", Protocol: "acp", Required: []HarnessFeature{FeatureFilesystem, FeatureWatch, FeatureExec}}
}
func dshEntry(name string) (string, error) {
	real, err := filepath.EvalSymlinks(name)
	if err != nil || !filepath.IsAbs(real) || filepath.Base(real) != "bin.js" || filepath.Base(filepath.Dir(real)) != "lib" {
		return "", errors.New("explicit DSH package lib/bin.js required")
	}
	info, err := os.Stat(real)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0022 != 0 {
		return "", errors.New("unsafe DSH entry")
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || (st.Uid != 0 && st.Uid != uint32(os.Getuid())) {
		return "", errors.New("untrusted DSH entry owner")
	}
	manifest := filepath.Join(filepath.Dir(filepath.Dir(real)), "package.json")
	m, err := os.Lstat(manifest)
	if err != nil || !m.Mode().IsRegular() || m.Size() > 256*1024 || m.Mode().Perm()&0022 != 0 {
		return "", errors.New("unsafe DSH package manifest")
	}
	raw, err := os.ReadFile(manifest)
	if err != nil {
		return "", err
	}
	var pkg struct{ Name, Version string }
	if json.Unmarshal(raw, &pkg) != nil || pkg.Name != "@deepseek-ai/dsh" || pkg.Version != supportedDSHVersion {
		return "", errors.New("unsupported DSH package; require audited 0.2.1-rc.5")
	}
	return real, nil
}
func (a dshAdapter) Preflight(ctx context.Context, root string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c := a.cfg
	if (c.SessionID != "" && !validLaunchID(c.SessionID)) || (c.ResumeSession && c.SessionID == "") {
		return errors.New("explicit canonical DSH controller UUID required")
	}
	if !filepath.IsAbs(c.Node) || !filepath.IsAbs(c.Entry) || !filepath.IsAbs(c.AccountHome) || !safePiName(c.Model) || (c.Effort != "" && !safePiName(c.Effort)) || c.ExecStateDir == "" || c.Output == nil {
		return errors.New("explicit DSH node, entry, authorized profile, model and execution state required")
	}
	home, err := filepath.EvalSymlinks(c.AccountHome)
	if err != nil {
		return err
	}
	if err = privateProjection(home, root, "/tmp/aih-dsh-reserved"); err != nil {
		return err
	}
	if err = validateExecStateOutsideAccount(c.ExecStateDir, home); err != nil {
		return err
	}
	// DSH_HOME must be provisioned explicitly; no host credential linking
	// or profile installation is done by this adapter.
	profile, err := os.Lstat(filepath.Join(home, ".dsh"))
	if err != nil || !profile.IsDir() || profile.Mode().Perm()&0077 != 0 {
		return errors.New("existing private .dsh directory required")
	}
	node, err := trustedStrictExecutable(c.Node, false)
	if err != nil {
		return err
	}
	entry, err := dshEntry(c.Entry)
	if err != nil {
		return err
	}
	for _, bin := range []string{node, entry} {
		if pathsOverlap(root, bin) || pathsOverlap(home, bin) || pathsOverlap(c.ExecStateDir, bin) {
			return errors.New("DSH executable overlaps mutable state")
		}
	}
	return nil
}

type dshSession struct {
	ctx         context.Context
	cancel      context.CancelFunc
	agent       *acpclient.Session
	bridge      *dshToolBridge
	persistence *dshSessionStore
	mu          sync.Mutex
	once        sync.Once
	closeErr    error
}

func (a dshAdapter) Start(ctx context.Context, w *NativeWorkspace) (HarnessHandle, error) {
	if w == nil || w.ID() != a.cfg.Workspace || w.Terminals() == nil {
		return nil, errors.New("DSH requires admitted workspace")
	}
	if err := a.Preflight(ctx, w.Root()); err != nil {
		return nil, err
	}
	home, err := filepath.EvalSymlinks(a.cfg.AccountHome)
	if err != nil {
		return nil, err
	}
	node, err := trustedStrictExecutable(a.cfg.Node, false)
	if err != nil {
		return nil, err
	}
	entry, err := dshEntry(a.cfg.Entry)
	if err != nil {
		return nil, err
	}
	lifetime, cancel := context.WithCancel(ctx)
	var persistence *dshSessionStore
	if a.cfg.SessionID != "" {
		persistence, err = openDSHSessionStore(w, a.cfg, home, node, entry)
		if err != nil {
			cancel()
			return nil, err
		}
	}
	bridge, err := openDSHToolBridge(lifetime, w)
	if err != nil {
		cancel()
		if persistence != nil {
			return nil, errors.Join(err, persistence.Close())
		}
		return nil, err
	}
	fail := func(err error) (HarnessHandle, error) {
		cancel()
		var closeErr error
		if persistence != nil {
			closeErr = persistence.Close()
		}
		return nil, errors.Join(err, bridge.Close(), closeErr)
	}
	defs, err := json.Marshal(codexDynamicTools())
	if err != nil {
		return fail(err)
	}
	env := []string{"PATH=/usr/local/bin:/usr/bin:/bin", "HOME=" + home, "DSH_HOME=" + filepath.Join(home, ".dsh"), "XDG_CONFIG_HOME=" + home, "XDG_DATA_HOME=" + filepath.Join(home, ".local", "share"), "XDG_STATE_HOME=" + filepath.Join(home, ".local", "state"), "LANG=C.UTF-8", "DSH_PERMISSION_MODE=read-only", "AIH_DSH_SOCKET=" + bridge.socket, "AIH_DSH_NONCE=" + bridge.nonce, "AIH_DSH_TOOLS=" + string(defs)}
	// No automatic local execution permissions, no management credentials.
	// The authority tool path has its own exact per-command human approval.
	boot, stop := context.WithTimeout(lifetime, 120*time.Second)
	defer stop()
	// DSH 0.2.1-rc.5 session/list returns closed resumable sessions and omits
	// currently active sessions, so RequireSessionList validates exact persisted
	// identity prior to session/resume rather than immediately after session/new.
	acpConfig := acpclient.Config{Command: node, Args: []string{entry, "--profile", "acp", "--patch", bridge.patch}, Dir: w.Root(), ProcessDir: home, Env: env, ExactEnvironment: true, Handshake: 120 * time.Second, Model: a.cfg.Model, Effort: a.cfg.Effort, ModelOptionID: "model", EffortOptionID: "reasoning_effort", ClientName: "aih-dsh-authority", RequireSessionList: persistence != nil && a.cfg.ResumeSession, RequireSessionClose: persistence != nil, RequireModelMatch: persistence != nil && a.cfg.ResumeSession, Permissions: acpclient.FuncBroker(func(context.Context, acpclient.PermissionRequest) (acpclient.PermissionDecision, error) {
		return acpclient.PermissionDecision{Cancelled: true}, nil
	}), Events: acpclient.FuncSink(func(_ context.Context, event acpclient.Event) error {
		if event.Kind == acpclient.EventMessageDelta {
			_, err := io.WriteString(a.cfg.Output, event.Text)
			return err
		}
		return nil
	})}
	if persistence != nil && a.cfg.ResumeSession {
		acpConfig.ResumeSessionID = persistence.record.SessionID
	}
	agent, err := acpclient.Start(boot, acpConfig)
	if err != nil {
		return fail(err)
	}
	if persistence != nil {
		if !agent.CanResume() {
			return fail(errors.Join(errors.New("DSH ACP does not advertise persistent resume"), agent.Close()))
		}
		if a.cfg.ResumeSession {
			if agent.SessionID() != persistence.record.SessionID {
				return fail(errors.Join(errors.New("DSH resumed another session"), agent.Close()))
			}
		} else if err = persistence.commitNew(agent.SessionID()); err != nil {
			return fail(errors.Join(err, agent.Close()))
		}
	}
	if err = bridge.admit(boot, agent.SessionID()); err != nil {
		return fail(errors.Join(err, agent.Close()))
	}
	if persistence != nil && a.cfg.ResumeSession {
		if err = persistence.confirmResume(agent.SessionID()); err != nil {
			return fail(errors.Join(err, agent.Close()))
		}
	}
	s := &dshSession{ctx: lifetime, cancel: cancel, agent: agent, bridge: bridge, persistence: persistence}
	go func() {
		select {
		case <-bridge.ctx.Done():
		case <-agent.ProcessDone():
		case <-lifetime.Done():
		}
		cancel()
	}()
	return s, nil
}

type DSHSession struct {
	managed *ManagedHarness
	adapter *dshSession
	Watch   *remotefsmount.WatchStatus
}

func StartNativeDSH(ctx context.Context, client NativeClient, cfg NativeDSHConfig) (*DSHSession, error) {
	registry, err := NewHarnessRegistry(dshAdapter{cfg})
	if err != nil {
		return nil, err
	}
	managed, err := registry.Start(ctx, client, "dsh", NativeWorkspaceConfig{Workspace: cfg.Workspace, Mountpoint: cfg.Mountpoint, Approve: cfg.Approve, ExecStateDir: cfg.ExecStateDir, RecoverJobs: cfg.RecoverJobs})
	if err != nil {
		return nil, err
	}
	s, ok := managed.Handle().(*dshSession)
	if !ok {
		return nil, errors.Join(errors.New("invalid DSH adapter"), managed.Close())
	}
	go func() { <-s.ctx.Done(); _ = managed.Close() }()
	return &DSHSession{managed: managed, adapter: s, Watch: managed.Workspace().WatchStatus()}, nil
}
func (s *DSHSession) Context() context.Context { return s.adapter.ctx }
func (s *DSHSession) Close() error             { return s.managed.Close() }
func (s *DSHSession) Prompt(ctx context.Context, text string) (retErr error) {
	if ctx == nil || strings.TrimSpace(text) == "" || len(text) > 128*1024 || strings.ContainsRune(text, 0) {
		return errors.New("invalid DSH prompt")
	}
	a := s.adapter
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.ctx.Err(); err != nil {
		return err
	}
	turn, stop := scopedPTYContext(ctx, a.ctx)
	defer stop()
	defer func() {
		if retErr != nil {
			a.cancel()
		}
	}()
	if err := a.bridge.beginTurn(turn); err != nil {
		return err
	}
	bridgeTurn := true
	defer func() {
		if bridgeTurn {
			retErr = errors.Join(retErr, a.bridge.endTurn())
		}
		if retErr != nil {
			a.cancel()
		}
	}()
	if a.persistence != nil {
		if err := a.persistence.begin(); err != nil {
			return err
		}
	}
	// Do not automatically resume or replay a failed prompt.
	reason, err := a.agent.Prompt(turn, text)
	if err != nil {
		return err
	}
	if reason != "end_turn" {
		return errors.New("DSH turn not confirmed complete: " + reason)
	}
	if err = turn.Err(); err != nil {
		return err
	}
	if err = a.bridge.endTurn(); err != nil {
		return err
	}
	bridgeTurn = false
	if a.persistence != nil {
		a.bridge.tools.host.mu.Lock()
		clean := !a.bridge.tools.host.ownershipFailed && len(a.bridge.tools.host.pending) == 0 && len(a.bridge.tools.host.terminals) == 0
		a.bridge.tools.host.mu.Unlock()
		if !clean {
			return errors.New("DSH authority jobs not settled")
		}
		if err = a.persistence.settle(); err != nil {
			return err
		}
	}
	return turn.Err()
}
func (s *dshSession) Close() error {
	s.once.Do(func() {
		s.cancel()
		s.bridge.cancel()
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.agent.CanClose() {
			ctx, stop := context.WithTimeout(context.Background(), 15*time.Second)
			s.closeErr = errors.Join(s.closeErr, s.agent.CloseSession(ctx))
			stop()
		}
		s.closeErr = errors.Join(s.closeErr, s.agent.Close())
		s.closeErr = errors.Join(s.closeErr, s.bridge.Close())
		if s.persistence != nil {
			s.closeErr = errors.Join(s.closeErr, s.persistence.Close())
		}
	})
	return s.closeErr
}
