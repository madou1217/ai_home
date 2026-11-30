package workspaceconnector

import (
	"context"
	"errors"
	"sync"
)

var errWriteAuthorityChanged = errors.New("native write authority changed; offline reconciliation required")

// writeLifetime belongs to Supervise, never to a socket. It holds the kernel
// root lease through reconnect backoff and preserves an in-memory poison gate.
// Each socket still receives fresh handles; old handles can never be rebound
// without the mount's independent version checks.
type writeLifetime struct {
	mu             sync.Mutex
	plane          writePlane
	scope          struct{ root, state, workspace, identity string }
	active, closed bool
	resetErr       error
}

func (l *writeLifetime) bind(ctx context.Context, root, state, workspace, identity string) (writePlane, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed || l.active || l.resetErr != nil {
		return nil, errors.Join(errWriteAuthorityChanged, l.resetErr)
	}
	if identity == "" {
		return nil, errWriteAuthorityChanged
	}
	if l.plane == nil {
		p, err := newWritePlane(ctx, root, state, workspace)
		if err != nil {
			return nil, err
		}
		if err = p.ValidateAuthority(identity); err != nil {
			_ = p.Close()
			return nil, errors.Join(errWriteAuthorityChanged, err)
		}
		l.plane = p
		l.scope.root, l.scope.state, l.scope.workspace, l.scope.identity = root, state, workspace, identity
	} else {
		if l.scope.root != root || l.scope.state != state || l.scope.workspace != workspace || l.scope.identity != identity {
			return nil, errWriteAuthorityChanged
		}
		if err := l.plane.ValidateAuthority(identity); err != nil {
			return nil, errors.Join(errWriteAuthorityChanged, err)
		}
	}
	l.active = true
	return &sessionWritePlane{writePlane: l.plane, owner: l}, nil
}

func (l *writeLifetime) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return nil
	}
	l.closed = true
	if l.plane == nil {
		return nil
	}
	err := l.plane.Close()
	l.plane = nil
	l.active = false
	return errors.Join(l.resetErr, err)
}

// Only Supervise uses this adapter, and Serve waits for all request workers
// before invoking Close. Repeated Connector.Close is idempotent.
type sessionWritePlane struct {
	writePlane
	owner *writeLifetime
	once  sync.Once
	err   error
}

func (s *sessionWritePlane) Close() error {
	s.once.Do(func() {
		l := s.owner
		l.mu.Lock()
		defer l.mu.Unlock()
		if l.closed {
			return
		}
		s.err = l.plane.ResetSession()
		l.resetErr = errors.Join(l.resetErr, s.err)
		l.active = false
	})
	return s.err
}
