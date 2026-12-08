//go:build linux

package remoteworkspace

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/agy/acpclient"
	"github.com/madou1217/ai_home/internal/adapters/remotefsmount"
)

type NativeACPConfig struct {
	ExecStateDir string
	RecoverJobs  bool
	Workspace    string
	Mountpoint   string
	Agent        acpclient.Config
	// AccountHome is the already-authorized AWS-local AGY profile. The
	// caller resolves it using the account provider; no credentials cross
	// the workspace connector, and the mount never serves as HOME.
	AccountHome   string
	Approve       Approve
	CommandBridge *NativeBridgeConfig
	Isolation     *StrictAgentConfig
}

// NativeBridgeConfig explicitly installs the provider's workspace hook.
// It must not replace an existing hook or change account-wide settings.
type NativeBridgeConfig struct {
	EnablePTY bool
	Binary    string
	Install   func(context.Context, []byte, string, string) error
	Cleanup   func(context.Context) error
}

// NativeSession preserves the existing ACP caller API. The generic
// ManagedHarness owns the infrastructure and adapter lifecycle.
type NativeSession struct {
	Agent   *acpclient.Session
	Watch   *remotefsmount.WatchStatus
	managed *ManagedHarness
}
type acpAdapterSession struct {
	bridge      *NativeCommandBridge
	egress      *agentEgress
	cleanupHook func(context.Context) error
	Agent       *acpclient.Session
	cancel      context.CancelFunc
	once        sync.Once
	closeErr    error
}
type agyACPAdapter struct{ cfg NativeACPConfig }

func (a agyACPAdapter) Manifest() HarnessManifest {
	required := []HarnessFeature{FeatureFilesystem, FeatureWatch, FeatureExec}
	if a.cfg.CommandBridge != nil && a.cfg.CommandBridge.EnablePTY {
		required = append(required, FeaturePTY)
	}
	return HarnessManifest{ID: "agy", Protocol: "acp", Required: required}
}
func (a agyACPAdapter) Preflight(ctx context.Context, root string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if a.cfg.Agent.Command == "" || a.cfg.Agent.Permissions == nil {
		return errors.New("explicit ACP executable and permission broker required")
	}
	if a.cfg.Isolation != nil && a.cfg.CommandBridge == nil {
		return errors.New("strict agent isolation requires the managed command bridge")
	}
	if a.cfg.CommandBridge != nil && a.cfg.CommandBridge.Install == nil {
		return errors.New("explicit workspace hook installer required")
	}
	home, err := validateACPAccountHome(root, a.cfg.AccountHome)
	if err != nil {
		return err
	}
	return validateExecStateOutsideAccount(a.cfg.ExecStateDir, home)
}
func validateACPAccountHome(root, home string) (string, error) {
	if !filepath.IsAbs(home) {
		return "", errors.New("explicit authorized AGY account home required")
	}
	accountHome, err := filepath.EvalSymlinks(home)
	if err != nil {
		return "", err
	}
	profile, err := os.Stat(accountHome)
	if err != nil || !profile.IsDir() {
		return "", errors.New("AGY account home is not a directory")
	}
	if pathsOverlap(root, accountHome) {
		return "", errors.New("AGY account home and workspace must not overlap")
	}
	return accountHome, nil
}
func (a agyACPAdapter) Start(ctx context.Context, w *NativeWorkspace) (HarnessHandle, error) {
	return startACPOnWorkspace(ctx, w, a.cfg)
}

// StartNativeACP is the compatibility entry to the registered AGY/ACP
// adapter. Additional harnesses register their own actual implementation.
func StartNativeACP(ctx context.Context, client NativeClient, cfg NativeACPConfig) (*NativeSession, error) {
	registry, err := NewHarnessRegistry(agyACPAdapter{cfg: cfg})
	if err != nil {
		return nil, err
	}
	managed, err := registry.Start(ctx, client, "agy", NativeWorkspaceConfig{Workspace: cfg.Workspace, Mountpoint: cfg.Mountpoint, Approve: cfg.Approve, ExecStateDir: cfg.ExecStateDir, RecoverJobs: cfg.RecoverJobs})
	if err != nil {
		return nil, err
	}
	adapter, ok := managed.Handle().(*acpAdapterSession)
	if !ok {
		return nil, errors.Join(errors.New("invalid ACP adapter session"), managed.Close())
	}
	return &NativeSession{Agent: adapter.Agent, Watch: managed.Workspace().WatchStatus(), managed: managed}, nil
}
func (s *NativeSession) Close() error { return s.managed.Close() }

func startACPOnWorkspace(ctx context.Context, workspace *NativeWorkspace, cfg NativeACPConfig) (session *acpAdapterSession, retErr error) {
	if workspace == nil || workspace.Terminals() == nil || workspace.ID() != cfg.Workspace || cfg.Agent.Command == "" || cfg.Agent.Permissions == nil {
		return nil, errors.New("explicit native mount, agent and approval brokers required")
	}
	accountHome, err := validateACPAccountHome(workspace.Root(), cfg.AccountHome)
	if err != nil {
		return nil, err
	}
	env := make([]string, 0, len(cfg.Agent.Env)+1)
	for _, item := range cfg.Agent.Env {
		key, _, _ := strings.Cut(item, "=")
		if key == "HOME" {
			continue
		}
		env = append(env, item)
	}
	cfg.Agent.Env = append(env, "HOME="+accountHome)
	lifetime, cancel := context.WithCancel(ctx)
	s := &acpAdapterSession{cancel: cancel}
	success := false
	defer func() {
		if !success {
			retErr = errors.Join(retErr, s.Close())
		}
	}()
	host, err := acpclient.NewLocalWorkspaceHost(workspace.Root())
	if err != nil {
		return nil, err
	}
	if host.Root() != workspace.Root() {
		return nil, errors.New("mounted workspace identity differs")
	}
	terminals := workspace.Terminals()
	if cfg.Isolation != nil && cfg.CommandBridge == nil {
		return nil, errors.New("strict agent isolation requires the managed command bridge")
	}
	if cfg.CommandBridge != nil {
		if cfg.CommandBridge.Install == nil {
			return nil, errors.New("explicit workspace hook installer required")
		}
		s.bridge, err = startNativeCommandBridge(lifetime, host.Root(), cfg.CommandBridge.Binary, terminals, workspace.PTYs())
		if err != nil {
			return nil, err
		}
		var raw []byte
		if cfg.Isolation != nil {
			raw, err = s.bridge.hookConfigurationAt(strictHelper, strictSocket)
		} else {
			raw, err = s.bridge.HookConfiguration()
		}
		if err != nil {
			return nil, err
		}
		s.cleanupHook = cfg.CommandBridge.Cleanup
		if err = cfg.CommandBridge.Install(lifetime, raw, workspace.watchEndpoint.ConnectorID, workspace.watchEndpoint.RootIdentity); err != nil {
			return nil, err
		}
	}
	// The Hub is also the FUSE server. Forking a child with Cmd.Dir on
	// that mount can block Start before exec, outside the ACP timeout.
	// Pass the mounted directory to ACP separately from the OS process cwd.
	binary, err := exec.LookPath(cfg.Agent.Command)
	if err != nil {
		return nil, err
	}
	binary, err = filepath.Abs(binary)
	if err != nil {
		return nil, err
	}
	if cfg.Isolation != nil {
		s.egress, err = prepareStrictAgent(lifetime, &cfg.Agent, host.Root(), accountHome, binary, s.bridge, *cfg.Isolation)
		if err != nil {
			return nil, err
		}
	} else {
		// Keep the AGY process on the local filesystem. The Mac workspace is
		// supplied separately as ACP session/new Cwd (cfg.Agent.Dir below).
		// Even an already-exec'd env -C launcher can block while chdir'ing
		// into a FUSE mount; the ACP session contract does not require the
		// agent process itself to have that mount as its OS working directory.
		cfg.Agent.Command = binary
		cfg.Agent.ProcessDir = "/"
	}
	// Remote metadata probes (e.g. Git + workspace customization discovery over
	// WAN zero-TTL FUSE) can require many sequential round trips. Keep the
	// ordinary local ACP timeout unchanged and respect an explicit caller budget;
	// only native sessions need a larger default.
	if cfg.Agent.Handshake <= 0 {
		cfg.Agent.Handshake = 300 * time.Second
	}
	cfg.Agent.Dir = host.Root()
	cfg.Agent.Files = host
	cfg.Agent.Terminals = terminals
	s.Agent, err = acpclient.Start(lifetime, cfg.Agent)
	if err != nil {
		return nil, err
	}
	success = true
	return s, nil
}
func (s *acpAdapterSession) Close() error {
	s.once.Do(func() {
		s.cancel()
		if s.Agent != nil {
			s.closeErr = errors.Join(s.closeErr, s.Agent.Close())
		}
		if s.egress != nil {
			s.closeErr = errors.Join(s.closeErr, s.egress.Close())
		}
		if s.bridge != nil {
			s.bridge.Close()
		}
		if s.cleanupHook != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			s.closeErr = errors.Join(s.closeErr, s.cleanupHook(ctx))
			cancel()
		}

	})
	return s.closeErr
}
