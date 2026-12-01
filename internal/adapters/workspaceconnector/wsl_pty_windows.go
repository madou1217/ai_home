//go:build windows

package workspaceconnector

import (
	"context"
	"errors"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/pty"
	"github.com/madou1217/ai_home/internal/runtime/wslhost"
)

type wslPTYRecoveryCanceller struct {
	distribution string
	stateRoot    string
}

func newWSLPTYRecoveryCanceller(distribution, stateRoot string) (wslPTYCanceller, error) {
	if strings.TrimSpace(distribution) == "" || strings.ContainsAny(distribution, "\x00\r\n") ||
		!path.IsAbs(stateRoot) || path.Clean(stateRoot) != stateRoot || strings.ContainsRune(stateRoot, 0) {
		return nil, errors.New("invalid WSL PTY recovery authority")
	}
	return wslPTYRecoveryCanceller{distribution: distribution, stateRoot: stateRoot}, nil
}

func (c wslPTYRecoveryCanceller) CancelID(ctx context.Context, id string) error {
	if ctx == nil || id == "" {
		return errors.New("invalid WSL PTY recovery cancellation")
	}
	snapshot, err := wslhost.CancelPTYByID(ctx, c.distribution, c.stateRoot, id)
	if errors.Is(err, wslhost.ErrPTYStateNotFound) {
		return errWSLPTYStateAbsent
	}
	if err != nil || !snapshot.Confirmed {
		return errors.Join(pty.ErrTerminationUnconfirmed, err)
	}
	return nil
}

type wslPTYStarter struct {
	config wslPTYConfig
}

func (s *wslPTYStarter) Scope() string {
	if s == nil {
		return ""
	}
	return s.config.Distribution + "\x00" + s.config.StateRoot + "\x00" + s.config.WorkspaceRoot
}

func newWSLPTYStarter(config wslPTYConfig) (pty.Starter, error) {
	if strings.TrimSpace(config.Distribution) == "" ||
		!path.IsAbs(config.StateRoot) || path.Clean(config.StateRoot) != config.StateRoot ||
		!path.IsAbs(config.WorkspaceRoot) || path.Clean(config.WorkspaceRoot) != config.WorkspaceRoot ||
		!path.IsAbs(config.DrvFSRoot) || path.Clean(config.DrvFSRoot) != config.DrvFSRoot ||
		!path.IsAbs(config.StateDirLinux) || path.Clean(config.StateDirLinux) != config.StateDirLinux ||
		!filepath.IsAbs(config.WindowsRoot) || filepath.Clean(config.WindowsRoot) != config.WindowsRoot ||
		!filepath.IsAbs(config.WindowsState) || filepath.Clean(config.WindowsState) != config.WindowsState ||
		config.WorkspaceID == "" || config.AuthorityIdentity == "" ||
		path.Dir(config.WorkspaceRoot) != config.StateRoot ||
		!strings.HasPrefix(path.Base(config.WorkspaceRoot), "mount-") {
		return nil, errors.New("invalid WSL PTY authority configuration")
	}
	return &wslPTYStarter{config: config}, nil
}

// Cancel resolves an interrupted Start call by the immutable guest-side UUID.
// It does not need to re-resolve a cwd that may have been renamed or removed.
func (s *wslPTYStarter) Cancel(ctx context.Context, spec pty.Spec) error {
	return s.CancelID(ctx, spec.Identity)
}

func (s *wslPTYStarter) CancelID(ctx context.Context, id string) error {
	if s == nil {
		return errors.New("invalid WSL PTY cancellation request")
	}
	return (wslPTYRecoveryCanceller{distribution: s.config.Distribution, stateRoot: s.config.StateRoot}).CancelID(ctx, id)
}

func (s *wslPTYStarter) Start(ctx context.Context, spec pty.Spec) (pty.Session, error) {
	if s == nil || ctx == nil || spec.Identity == "" ||
		spec.Path == "" || strings.ContainsAny(spec.Path, "/\\") ||
		strings.ContainsRune(spec.Path, 0) || !filepath.IsAbs(spec.Dir) ||
		spec.Size.Rows < 1 || spec.Size.Rows > 200 ||
		spec.Size.Cols < 2 || spec.Size.Cols > 500 ||
		spec.TimeoutMS < 0 || len(spec.Args) > 256 {
		return nil, errors.Join(errWSLPTYStateAbsent, errors.New("invalid WSL PTY launch specification"))
	}
	config := s.config
	started, err := wslhost.StartPTY(ctx, wslhost.PTYExecutionSpec{
		Distribution:      config.Distribution,
		ID:                spec.Identity,
		StateRoot:         config.StateRoot,
		WorkspaceRoot:     config.WorkspaceRoot,
		DrvFSRoot:         config.DrvFSRoot,
		WorkspaceID:       config.WorkspaceID,
		WindowsRoot:       config.WindowsRoot,
		WindowsState:      config.WindowsState,
		StateDirLinux:     config.StateDirLinux,
		WindowsCwd:        spec.Dir,
		AuthorityIdentity: config.AuthorityIdentity,
		Executable:        spec.Path,
		Args:              append([]string(nil), spec.Args...),
		TimeoutMS:         spec.TimeoutMS,
		Rows:              spec.Size.Rows,
		Cols:              spec.Size.Cols,
	})
	if err == nil {
		return started, nil
	}
	cleanupCtx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	snapshot, cleanupErr := wslhost.CancelPTYByID(cleanupCtx, config.Distribution, config.StateRoot, spec.Identity)
	if errors.Is(cleanupErr, wslhost.ErrPTYStateNotFound) {
		return nil, errors.Join(errWSLPTYStateAbsent, err)
	}
	if cleanupErr != nil || !snapshot.Confirmed {
		return nil, errors.Join(pty.ErrTerminationUnconfirmed, err, cleanupErr)
	}
	return nil, errors.Join(errWSLPTYLaunchTerminated, err)
}
