package workspaceconnector

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sync"

	"github.com/madou1217/ai_home/internal/adapters/remotefs/journal"
	"github.com/madou1217/ai_home/internal/runtime/pty"
)

// isolatedPTYStarter applies exactly the structured-command sandbox policy
// before creating a terminal. In particular, terminalsession's merged host
// environment is discarded; no provider or host credentials are inherited.
// Linux uses bubblewrap's separate session to block cross-session tty injection.
// This intentionally does not promise full shell job-control semantics.
type isolatedPTYStarter struct {
	root, identity, state string
	underlying            pty.Starter
}

func newIsolatedPTYStarter(root, identity, state string) (pty.Starter, error) {
	if _, err := sandboxLauncher(); err != nil {
		return nil, err
	}
	if !filepath.IsAbs(root) || !filepath.IsAbs(state) || identity == "" || within(root, state) {
		return nil, errors.New("invalid isolated PTY authority")
	}
	dir := filepath.Join(state, "pty-scratch")
	if err := os.Mkdir(dir, 0700); err != nil && !os.IsExist(err) {
		return nil, err
	}
	if err := journal.ValidatePrivateDirectory(dir); err != nil {
		return nil, err
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil || resolved != dir {
		return nil, errors.New("unsafe isolated PTY scratch directory")
	}
	return &isolatedPTYStarter{root: root, identity: identity, state: dir, underlying: pty.NewStarter()}, nil
}

func (s *isolatedPTYStarter) Start(ctx context.Context, spec pty.Spec) (pty.Session, error) {
	if err := journal.ValidatePrivateDirectory(s.state); err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp(s.state, "terminal-")
	if err != nil {
		return nil, err
	}
	launched := false
	defer func() {
		if !launched {
			_ = os.RemoveAll(dir)
		}
	}()
	meta := jobMeta{Executable: spec.Path, Args: spec.Args, Cwd: spec.Dir, IsolationRoot: s.root, IsolationIdentity: s.identity}
	cmd, err := isolatedCommand(ctx, meta, dir, true)
	if err != nil {
		return nil, err
	}
	// Do not call terminalEnvironment again. It merges os.Environ.
	session, err := s.underlying.Start(ctx, pty.Spec{Identity: spec.Identity, TimeoutMS: spec.TimeoutMS, Path: cmd.Path, Args: cmd.Args[1:], Dir: cmd.Dir, Env: cmd.Env, Size: spec.Size})
	if err != nil {
		return nil, err
	}
	launched = true
	return &isolatedPTYSession{Session: session, dir: dir}, nil
}

type isolatedPTYSession struct {
	pty.Session
	dir     string
	once    sync.Once
	waitErr error
}

func (s *isolatedPTYSession) Wait() error {
	s.once.Do(func() {
		s.waitErr = s.Session.Wait()
		// On macOS a sandboxed process can fork/setsid and outlive its
		// immediate parent. Retain scratch for explicit inspection instead
		// of removing files under a potentially live descendant.
		if runtime.GOOS == "linux" {
			_ = os.RemoveAll(s.dir)
		}
	})
	return s.waitErr
}
func (s *isolatedPTYSession) Kill() error {
	if k, ok := s.Session.(interface{ Kill() error }); ok {
		return k.Kill()
	}
	return errors.New("isolated PTY termination unavailable")
}
func (s *isolatedPTYSession) ProcessID() int {
	if p, ok := s.Session.(interface{ ProcessID() int }); ok {
		return p.ProcessID()
	}
	return 0
}
