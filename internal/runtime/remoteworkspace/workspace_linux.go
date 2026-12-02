//go:build linux

package remoteworkspace

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"time"

	"github.com/hanwen/go-fuse/v2/fuse"
	"github.com/madou1217/ai_home/internal/adapters/remotefsmount"
)

type NativeClient interface {
	RPC
	remotefsmount.WriteClient
}

// NativeWorkspaceConfig selects the authority, not a provider, model,
// account, agent binary or harness. The caller owns provider configuration.
type NativeWorkspaceConfig struct {
	Workspace  string
	Mountpoint string
	Approve    Approve
	EnablePTY  bool
	// FilesOnly deliberately exposes no command/PTY host.
	FilesOnly    bool
	ExecStateDir string
	RecoverJobs  bool
}

// NativeWorkspace is the provider-neutral infrastructure owned by a
// trusted host supervisor. Do not expose NativeClient or approval callbacks
// to an agent process. An adapter must stop its agent before calling Close.
// Context cancellation signals shutdown, and the owner must call Close.
type NativeWorkspace struct {
	workspace, root string
	ctx             context.Context
	cancel          context.CancelFunc
	server          *fuse.Server
	terminals       *AuthorityTerminalHost
	ptys            *AuthorityPTYHost
	watch           *remotefsmount.WatchStatus
	watchEndpoint   remotefsmount.ManagedWatch
	watchSlots      chan struct{}
	once            sync.Once
	closeErr        error
}

func OpenNativeWorkspace(ctx context.Context, client NativeClient, cfg NativeWorkspaceConfig) (*NativeWorkspace, error) {
	if ctx == nil || client == nil || cfg.Workspace == "" || !filepath.IsAbs(cfg.Mountpoint) || (!cfg.FilesOnly && cfg.Approve == nil) || (cfg.FilesOnly && cfg.EnablePTY) {
		return nil, errors.New("explicit authority, absolute mount and approval broker required")
	}
	if !cfg.FilesOnly && cfg.ExecStateDir == "" {
		return nil, errors.New("native authority execution requires private persistent execution state")
	}
	root, err := filepath.EvalSymlinks(cfg.Mountpoint)
	if err != nil {
		return nil, err
	}
	root = filepath.Clean(root)
	if cfg.RecoverJobs && cfg.ExecStateDir == "" {
		return nil, errors.New("recovery requires private execution state")
	}
	if cfg.ExecStateDir != "" {
		if cfg.FilesOnly {
			return nil, errors.New("files-only workspace cannot own execution state")
		}
		state, err := filepath.EvalSymlinks(cfg.ExecStateDir)
		if err != nil || !filepath.IsAbs(cfg.ExecStateDir) || pathsOverlap(root, state) {
			return nil, errors.New("private execution state must be outside mount")
		}
		cfg.ExecStateDir = state
	}
	lifetime, cancel := context.WithCancel(ctx)
	watch := &remotefsmount.WatchStatus{}
	// Construct command admission before mounting; no remote command is
	// issued at this stage, and no fallback local process host is created.
	var terminals *AuthorityTerminalHost
	if !cfg.FilesOnly {
		terminals, err = NewAuthorityTerminalHost(root, cfg.Workspace, client, cfg.Approve)
		if err != nil {
			cancel()
			return nil, err
		}
	}
	var ptys *AuthorityPTYHost
	cleanupHosts := func(cause error) error {
		cancel()
		cleanup, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		if ptys != nil {
			cause = errors.Join(cause, ptys.Close(cleanup))
		}
		if terminals != nil {
			cause = errors.Join(cause, terminals.Close(cleanup))
		}
		return cause
	}
	if cfg.EnablePTY {
		transport, ok := client.(PTYRPC)
		if !ok {
			return nil, cleanupHosts(errors.New("explicit isolated PTY transport required"))
		}
		ptys, err = NewAuthorityPTYHost(lifetime, terminals, transport)
		if err != nil {
			return nil, cleanupHosts(err)
		}
	}
	server, endpoint, err := remotefsmount.MountManagedWithWatch(lifetime, client, cfg.Workspace, root, watch)
	if err != nil {
		return nil, cleanupHosts(err)
	}
	if terminals != nil {
		inspector, ok := client.(AuthorityInspector)
		if !ok {
			cleanupErr := cleanupHosts(errors.New("live authority identity required"))
			return nil, errors.Join(cleanupErr, closeManagedMount(server, endpoint))
		}
		view, e := inspector.InspectAuthority(ctx, cfg.Workspace)
		if e == nil && (view.WorkspaceID != cfg.Workspace || view.ConnectorID == "" || view.SessionID == "" || view.ConnectorID != endpoint.ConnectorID) {
			e = errors.New("connector identity changed while binding native execution authority")
		}
		if e == nil {
			e = terminals.attachExecOwnership(ctx, cfg.ExecStateDir, view.ConnectorID, endpoint.RootIdentity, cfg.RecoverJobs)
		}
		if e == nil {
			e = attachPTYOwnership(ctx, terminals, ptys, cfg.RecoverJobs)
		}
		if e != nil {
			// Do not issue implicit recovery after failed admission.
			// Retain unresolved records and release every host-owned lock.
			return nil, errors.Join(cleanupHosts(e), closeManagedMount(server, endpoint))
		}
	}
	w := &NativeWorkspace{workspace: cfg.Workspace, root: root, ctx: lifetime, cancel: cancel, server: server, terminals: terminals, ptys: ptys, watch: watch, watchEndpoint: endpoint, watchSlots: make(chan struct{}, 8)}
	// A terminal lease/authority mismatch must stop the whole workspace,
	// not leave a mounted FUSE shell whose every request is doomed.
	go func() {
		select {
		case <-endpoint.Done:
			cancel()
		case <-lifetime.Done():
		}
	}()
	// Unexpected unmount must signal the harness supervisor too.
	go func() { server.Wait(); cancel() }()
	return w, nil
}
func (w *NativeWorkspace) ID() string                              { return w.workspace }
func (w *NativeWorkspace) Root() string                            { return w.root }
func (w *NativeWorkspace) Context() context.Context                { return w.ctx }
func (w *NativeWorkspace) Terminals() *AuthorityTerminalHost       { return w.terminals }
func (w *NativeWorkspace) PTYs() *AuthorityPTYHost                 { return w.ptys }
func (w *NativeWorkspace) WatchStatus() *remotefsmount.WatchStatus { return w.watch }
func (w *NativeWorkspace) Close() error {
	w.once.Do(func() {
		w.cancel()
		cleanup, stop := context.WithTimeout(context.Background(), 15*time.Second)
		if w.ptys != nil {
			w.closeErr = errors.Join(w.closeErr, w.ptys.Close(cleanup))
		}
		stop()
		cleanup, stop = context.WithTimeout(context.Background(), 15*time.Second)
		if w.terminals != nil {
			w.closeErr = errors.Join(w.closeErr, w.terminals.Close(cleanup))
		}
		stop()
		w.closeErr = errors.Join(w.closeErr, closeManagedMount(w.server, w.watchEndpoint))
	})
	return w.closeErr
}

// The transport must outlive lease retirement. The caller has already
// canceled the managed workspace; wait for its final close RPC even when
// unmount fails so a normal return cannot race transport shutdown.
func closeManagedMount(server *fuse.Server, endpoint remotefsmount.ManagedWatch) error {
	err := server.Unmount()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return errors.Join(err, endpoint.WaitClosed(ctx))
}

// SubscribeWatch opens an independent, acknowledged event cursor on the
// exact managed mount lease. At most eight concurrent subscribers; no
// background queue or separate provider credentials are created.
func (w *NativeWorkspace) SubscribeWatch(resume *WatchCursor, requiredSource string) (*WatchSubscription, error) {
	if err := w.ctx.Err(); err != nil {
		return nil, err
	}
	select {
	case w.watchSlots <- struct{}{}:
	default:
		return nil, errors.New("native workspace watch subscriber limit")
	}
	release := func() { <-w.watchSlots }
	return newWatchSubscription(w.ctx, WatchScope{WorkspaceID: w.workspace, RootIdentity: w.watchEndpoint.RootIdentity}, resume, requiredSource, w.watchEndpoint.Poll, release)
}
