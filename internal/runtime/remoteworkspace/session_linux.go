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

	"github.com/hanwen/go-fuse/v2/fuse"
	"github.com/madou1217/ai_home/internal/adapters/agy/acpclient"
	"github.com/madou1217/ai_home/internal/adapters/remotefsmount"
)

type NativeClient interface {
	RPC
	remotefsmount.WriteClient
}
type NativeACPConfig struct {
	Workspace  string
	Mountpoint string
	Agent      acpclient.Config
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
	Install   func(context.Context, []byte) error
	Cleanup   func(context.Context) error
}
type NativeSession struct {
	bridge      *NativeCommandBridge
	egress      *agentEgress
	cleanupHook func(context.Context) error
	Agent       *acpclient.Session
	Watch       *remotefsmount.WatchStatus
	terminals   *MacTerminalHost
	server      *fuse.Server
	cancel      context.CancelFunc
	once        sync.Once
	closeErr    error
}

// StartNativeACP owns a real recovering FUSE mount plus an AWS-local agent.
// File callbacks use the mounted native filesystem; terminal callbacks route
// to Mac. No shadow directory or fallback local terminal is created.
// The caller owns the agent lifetime and must close the session.
func StartNativeACP(ctx context.Context, client NativeClient, cfg NativeACPConfig) (*NativeSession, error) {
	if client == nil || !filepath.IsAbs(cfg.Mountpoint) || cfg.Workspace == "" || cfg.Approve == nil || cfg.Agent.Command == "" || cfg.Agent.Permissions == nil {
		return nil, errors.New("explicit native mount, agent and approval brokers required")
	}
	if !filepath.IsAbs(cfg.AccountHome) {
		return nil, errors.New("explicit authorized AGY account home required")
	}
	accountHome, err := filepath.EvalSymlinks(cfg.AccountHome)
	if err != nil {
		return nil, err
	}
	profile, err := os.Stat(accountHome)
	if err != nil || !profile.IsDir() {
		return nil, errors.New("AGY account home is not a directory")
	}
	mountRoot, err := filepath.EvalSymlinks(cfg.Mountpoint)
	if err != nil {
		return nil, err
	}
	if _, err := relative(mountRoot, accountHome); err == nil {
		return nil, errors.New("AGY account home must be outside workspace")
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
	if _, err := os.Lstat(cfg.Mountpoint); err != nil {
		return nil, err
	}
	lifetime, cancel := context.WithCancel(ctx)
	watch := &remotefsmount.WatchStatus{}
	server, err := remotefsmount.MountExperimentalRecovering(lifetime, client, cfg.Workspace, cfg.Mountpoint, watch)
	if err != nil {
		cancel()
		return nil, err
	}
	s := &NativeSession{server: server, Watch: watch, cancel: cancel}
	success := false
	defer func() {
		if !success {
			_ = s.Close()
		}
	}()
	host, err := acpclient.NewLocalWorkspaceHost(cfg.Mountpoint)
	if err != nil {
		return nil, err
	}
	terminals, err := NewMacTerminalHost(host.Root(), cfg.Workspace, client, cfg.Approve)
	if err != nil {
		return nil, err
	}
	s.terminals = terminals
	if cfg.Isolation != nil && cfg.CommandBridge == nil {
		return nil, errors.New("strict agent isolation requires the managed command bridge")
	}
	if cfg.CommandBridge != nil {
		if cfg.CommandBridge.Install == nil {
			return nil, errors.New("explicit workspace hook installer required")
		}
		var interactive []PTYRPC
		if cfg.CommandBridge.EnablePTY {
			transport, ok := client.(PTYRPC)
			if !ok {
				return nil, errors.New("explicit isolated PTY transport required")
			}
			interactive = append(interactive, transport)
		}
		s.bridge, err = StartNativeCommandBridge(lifetime, host.Root(), cfg.CommandBridge.Binary, terminals, interactive...)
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
		if err = cfg.CommandBridge.Install(lifetime, raw); err != nil {
			return nil, err
		}
	}
	// The Hub is also the FUSE server. Forking a child with Cmd.Dir on
	// that mount can block Start before exec, outside the ACP timeout.
	// Enter the mount from an already executed process, with literal argv.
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
		cfg.Agent.Args = append([]string{"-C", host.Root(), "--", binary}, cfg.Agent.Args...)
		cfg.Agent.Command = "/usr/bin/env"
		cfg.Agent.ProcessDir = "/"
	}
	cfg.Agent.Dir = host.Root()
	cfg.Agent.Files = host
	cfg.Agent.Terminals = terminals
	s.Agent, err = acpclient.Start(lifetime, cfg.Agent)
	if err != nil {
		return nil, err
	}
	success = true
	go func() { <-lifetime.Done(); _ = s.Close() }()
	return s, nil
}
func (s *NativeSession) Close() error {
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
		if s.terminals != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			s.closeErr = errors.Join(s.closeErr, s.terminals.Close(ctx))
			cancel()
		}
		if s.cleanupHook != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			s.closeErr = errors.Join(s.closeErr, s.cleanupHook(ctx))
			cancel()
		}
		if s.server != nil {
			s.closeErr = errors.Join(s.closeErr, s.server.Unmount())
		}
	})
	return s.closeErr
}
