//go:build linux

package remoteworkspace

import (
	"context"
	"errors"
	"os"
	"path/filepath"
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
	Approve    Approve
}
type NativeSession struct {
	Agent     *acpclient.Session
	Watch     *remotefsmount.WatchStatus
	terminals *MacTerminalHost
	server    *fuse.Server
	cancel    context.CancelFunc
	once      sync.Once
	closeErr  error
}

// StartNativeACP owns a real recovering FUSE mount plus an AWS-local agent.
// File callbacks use the mounted native filesystem; terminal callbacks route
// to Mac. No shadow directory or fallback local terminal is created.
// The caller owns the agent lifetime and must close the session.
func StartNativeACP(ctx context.Context, client NativeClient, cfg NativeACPConfig) (*NativeSession, error) {
	if client == nil || !filepath.IsAbs(cfg.Mountpoint) || cfg.Workspace == "" || cfg.Approve == nil || cfg.Agent.Command == "" || cfg.Agent.Permissions == nil {
		return nil, errors.New("explicit native mount, agent and approval brokers required")
	}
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
		if s.terminals != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			s.closeErr = errors.Join(s.closeErr, s.terminals.Close(ctx))
			cancel()
		}
		if s.server != nil {
			s.closeErr = errors.Join(s.closeErr, s.server.Unmount())
		}
	})
	return s.closeErr
}
