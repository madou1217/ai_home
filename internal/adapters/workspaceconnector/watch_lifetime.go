package workspaceconnector

import (
	"context"
	"errors"
	"sync"

	"github.com/madou1217/ai_home/internal/adapters/remotefs"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

type watchPlane interface {
	Poll(context.Context, p.MountWatchRequest) (p.MountWatchResult, error)
	Close()
}

func openBoundWatch(root, identity string) (*remotefs.Watch, error) {
	w, err := remotefs.NewWatch(root)
	if err != nil {
		return nil, err
	}
	if err = w.ValidateAuthority(identity); err != nil {
		w.Close()
		return nil, errors.Join(errWriteAuthorityChanged, err)
	}
	return w, nil
}

// Watch survives a socket replacement. The bounded native event ring keeps
// the same generation and sequence while the connector is offline; overflow
// or topology gaps still produce an explicit reset rather than silent loss.
type watchLifetime struct {
	mu                        sync.Mutex
	source                    *remotefs.Watch
	root, workspace, identity string
	closed                    bool
}

func (l *watchLifetime) bind(root, workspace, identity string) (watchPlane, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return nil, errWriteAuthorityChanged
	}
	if l.source == nil {
		w, err := openBoundWatch(root, identity)
		if err != nil {
			return nil, err
		}
		l.source = w
		l.root, l.workspace, l.identity = root, workspace, identity
	} else {
		if l.root != root || l.workspace != workspace || l.identity != identity {
			return nil, errWriteAuthorityChanged
		}
		if err := l.source.ValidateAuthority(identity); err != nil {
			return nil, errors.Join(errWriteAuthorityChanged, err)
		}
	}
	return sessionWatch{l.source}, nil
}
func (l *watchLifetime) Close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return
	}
	l.closed = true
	if l.source != nil {
		l.source.Close()
		l.source = nil
	}
}

type sessionWatch struct{ *remotefs.Watch }

// Request workers are joined before the connector closes its borrowed watch.
func (sessionWatch) Close() {}
