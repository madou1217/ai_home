package webuiremoteworkspace

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/sshremote"
)

// Transports belongs to one server. Share only the authenticated connection
// and its shell dialect. Every operation opens its own channel and resolves
// its workspace and paths afresh. Never replay a command after a disconnect.
type Transports struct {
	home   string
	mu     sync.Mutex
	closed bool
	links  map[[32]byte]*link
}

type link struct {
	identity  transportIdentity // immutable once ready
	ready     chan struct{}
	cancel    context.CancelFunc
	runner    SessionRunner
	err       error
	users     int
	stalled   int
	retention time.Duration
	idle      *time.Timer
	last      *channelLease
	dialect   string
}

func NewTransports(aiHome string) *Transports {
	return &Transports{home: aiHome, links: make(map[[32]byte]*link)}
}

func (p *Transports) Dial(ctx context.Context, c Connection, home string) (SessionRunner, error) {
	return p.dial(ctx, c, home, nil)
}

func (p *Transports) dial(ctx context.Context, c Connection, home string, binding *transportIdentity) (SessionRunner, error) {
	identity, err := p.identity(ctx, c, home)
	if err != nil {
		return nil, configChanged()
	}
	key := identity.source
	p.mu.Lock()
	if binding != nil && identity != *binding {
		p.mu.Unlock()
		return nil, configChanged()
	}
	if p.closed {
		p.mu.Unlock()
		return nil, context.Canceled
	}
	l := p.links[key]
	var evicted SessionRunner
	// A trust change invalidates a ready link, even if every pin was removed.
	// A pending handshake can still be registering its first-use records.
	if l != nil && l.runner != nil && identity != l.identity {
		if l.users != 0 {
			p.mu.Unlock()
			return nil, configChanged()
		}
		evicted = p.detachLocked(key, l)
		l = nil
	}
	if l == nil && len(p.links) >= 8 {
		for otherKey, other := range p.links {
			if other.users == 0 {
				evicted = p.detachLocked(otherKey, other)
				break
			}
		}
	}
	if (l != nil && l.stalled > 0) || (l == nil && len(p.links) >= 8) {
		p.mu.Unlock()
		return nil, &RemoteError{Status: http.StatusTooManyRequests, Code: "ssh_busy", Message: "工作区连接繁忙，请稍后再试"}
	}
	if l == nil {
		dialCtx, cancel := context.WithTimeout(context.Background(), linkTimeout)
		l = &link{ready: make(chan struct{}), cancel: cancel, retention: 45 * time.Second}
		if c.AuthType == sshremote.AuthKeyFile && c.Jump == nil {
			l.retention = 2 * time.Minute
		}
		p.links[key] = l
		go func() {
			defer cancel()
			runner, verified, e := p.dialVerified(dialCtx, c, home, identity)
			if e == nil {
				r := runner
				stop := context.AfterFunc(dialCtx, func() { _ = r.Close() })
				started := time.Now()
				l.dialect, e = detectDialect(dialCtx, runner)
				// Only opt in on verified, high-latency POSIX workspace links.
				// Never open a shell or retain a command, permission or file.
				if client, ok := runner.(*sshremote.Client); ok && e == nil && l.dialect == DialectPOSIX && time.Since(started) >= 100*time.Millisecond {
					client.EnableSessionAhead()
				}
				if !stop() {
					e = dialCtx.Err()
					runner = nil
				}
			}
			p.mu.Lock()
			if p.links[key] != l {
				e = context.Canceled
			} else if e != nil {
				delete(p.links, key)
			}
			l.identity, l.runner, l.err = verified, runner, e
			close(l.ready)
			p.mu.Unlock()
			if runner == nil {
				return
			}
			if e != nil {
				_ = runner.Close()
				return
			}
			if client, ok := runner.(*sshremote.Client); ok {
				_ = client.Wait()
				p.retire(key, l, nil)
			}
		}()
	}
	if l.idle != nil {
		l.idle.Stop()
		l.idle = nil
	}
	connecting := l.runner == nil
	l.users++
	p.mu.Unlock()
	if evicted != nil {
		_ = evicted.Close()
	}
	lease := &channelLease{pool: p, key: key, link: l}
	select {
	case <-ctx.Done():
		_ = lease.Close()
		return nil, ctx.Err()
	case <-l.ready:
		if l.err != nil {
			return nil, l.err
		}
		// A caller that joined an in-flight handshake may have read an empty
		// ledger just after revocation, not just before first registration.
		// Check again after dialect discovery, outside the pool lock.
		if connecting {
			current, err := p.identity(ctx, c, home)
			if err != nil || current != l.identity {
				_ = lease.Close()
				return nil, configChanged()
			}
		}
		p.mu.Lock()
		valid := p.links[key] == l && identity.accepts(l.identity)
		if valid && binding != nil {
			valid = binding.accepts(l.identity)
			if valid {
				*binding = l.identity
			}
		}
		p.mu.Unlock()
		if !valid {
			_ = lease.Close()
			return nil, configChanged()
		}
		return lease, nil
	}
}

func (p *Transports) retire(key [32]byte, l *link, idle *channelLease) {
	p.mu.Lock()
	if p.links[key] != l || (idle != nil && (l.users != 0 || l.last != idle)) {
		p.mu.Unlock()
		return
	}
	runner := p.detachLocked(key, l)
	p.mu.Unlock()
	if runner != nil {
		_ = runner.Close()
	}
}

// The caller owns p.mu and has verified membership. Close network sockets
// outside the lock so other workspaces never queue behind a slow close.
func (p *Transports) detachLocked(key [32]byte, l *link) SessionRunner {
	delete(p.links, key)
	if l.idle != nil {
		l.idle.Stop()
	}
	l.cancel()
	return l.runner
}

func (p *Transports) Close() error {
	p.mu.Lock()
	p.closed = true
	links := p.links
	p.links = nil
	p.mu.Unlock()
	for _, l := range links {
		if l.idle != nil {
			l.idle.Stop()
		}
		l.cancel()
		<-l.ready
		if l.err == nil {
			_ = l.runner.Close()
		}
	}
	return nil
}

// A lease is one operation's sequential command stream. Parallel operations
// take independent leases and still share the underlying SSH connection.
type channelLease struct {
	runMu           sync.Mutex
	pool            *Transports
	key             [32]byte
	link            *link
	closed, stalled bool // guarded by pool.mu
}

func (s *channelLease) Close() error {
	s.runMu.Lock()
	defer s.runMu.Unlock()
	s.release(false)
	return nil
}

// Quarantine a stuck transport instead of interrupting sibling channels.
// Once only canceled channels remain, close it to unblock session setup.
func (s *channelLease) release(stalled bool) {
	p, l := s.pool, s.link
	p.mu.Lock()
	if s.closed || p.links[s.key] != l {
		p.mu.Unlock()
		return
	}
	if stalled {
		if !s.stalled {
			s.stalled = true
			l.stalled++
		}
	} else {
		s.closed = true
		l.users--
		if s.stalled {
			l.stalled--
		}
	}
	var runner SessionRunner
	if l.users == l.stalled && (l.runner == nil || l.stalled > 0 || s.stalled) {
		runner = p.detachLocked(s.key, l)
	} else if l.users == 0 {
		l.last = s
		// Leave time to read a reply and send the next turn. A key file and
		// the trust ledger are hashed again on every checkout. Keep the
		// shorter lifetime for agent-backed credentials and jump chains.
		l.idle = time.AfterFunc(l.retention, func() { p.retire(s.key, l, s) })
	}
	p.mu.Unlock()
	if runner != nil {
		_ = runner.Close()
	}
}

func (s *channelLease) Run(ctx context.Context, command string, limit int) (sshremote.Result, error) {
	return s.run(ctx, func() (sshremote.Result, error) {
		return s.link.runner.Run(ctx, command, limit)
	})
}

func (s *channelLease) RunWithInput(ctx context.Context, command string, input []byte, limit int) (sshremote.Result, error) {
	return s.run(ctx, func() (sshremote.Result, error) {
		runner, ok := s.link.runner.(ToolRunner)
		if !ok {
			return sshremote.Result{}, fmt.Errorf("SSH transport does not support stdin")
		}
		return runner.RunWithInput(ctx, command, input, limit)
	})
}

func (s *channelLease) run(ctx context.Context, execute func() (sshremote.Result, error)) (sshremote.Result, error) {
	if err := ctx.Err(); err != nil {
		return sshremote.Result{}, err
	}
	if !s.runMu.TryLock() {
		return sshremote.Result{}, &RemoteError{Status: http.StatusTooManyRequests, Code: "ssh_busy", Message: "工作区通道正在使用"}
	}
	defer s.runMu.Unlock()
	s.pool.mu.Lock()
	available := !s.closed && !s.stalled && s.pool.links[s.key] == s.link
	s.pool.mu.Unlock()
	if !available {
		return sshremote.Result{}, context.Canceled
	}
	// A canceled channel normally closes on its own. A half-open TCP socket
	// can also stall channel setup, before sshremote can signal the session.
	finished := make(chan struct{})
	watcherDone := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(watcherDone)
		select {
		case <-finished:
		case <-time.After(2 * time.Second):
			s.release(true)
		}
	})
	defer func() {
		close(finished)
		if !stop() {
			// The previous timeout must not quarantine the next command.
			<-watcherDone
		}
	}()
	return execute()
}
