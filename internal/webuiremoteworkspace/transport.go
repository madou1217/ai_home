package webuiremoteworkspace

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/appstate"
	"github.com/madou1217/ai_home/internal/adapters/sshhost"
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
	ready   chan struct{}
	cancel  context.CancelFunc
	runner  SessionRunner
	err     error
	users   int
	stalled int
	idle    *time.Timer
	last    *channelLease
	dialect string
}

func NewTransports(aiHome string) *Transports {
	return &Transports{home: aiHome, links: make(map[[32]byte]*link)}
}

// Include the jump chain, credentials, key file changes and trust ledger.
// Do not retain any of the underlying data in the pool key.
func (p *Transports) key(ctx context.Context, c Connection, home string) ([32]byte, error) {
	var key [32]byte
	db, err := appstate.DatabasePath(p.home)
	if err != nil {
		return key, err
	}
	pins, _, err := appstate.ReadKV(ctx, db, "ssh_known_hosts")
	if err != nil {
		return key, err
	}
	h := sha256.New()
	enc := json.NewEncoder(h)
	if err := enc.Encode([]any{home, pins, c}); err != nil {
		return key, err
	}
	for hop := &c; hop != nil; hop = hop.Jump {
		if hop.AuthType != sshremote.AuthKeyFile {
			continue
		}
		path, err := sshhost.ResolveIdentityFilePath(hop.IdentityFile, sshhost.IdentityOptions{HomeDir: home})
		if err != nil {
			return key, err
		}
		// A rotated key can have the same path, length and timestamps.
		file, err := os.Open(path)
		if err != nil {
			return key, err
		}
		const maxKeyBytes = 1 << 20
		digest := sha256.New()
		n, err := io.Copy(digest, io.LimitReader(file, maxKeyBytes+1))
		_ = file.Close()
		if err != nil || n == 0 || n > maxKeyBytes {
			return key, fmt.Errorf("invalid SSH identity file")
		}
		fmt.Fprintf(h, "%q %x\n", path, digest.Sum(nil))
	}
	h.Sum(key[:0])
	return key, nil
}

func (p *Transports) Dial(ctx context.Context, c Connection, home string) (SessionRunner, error) {
	key, err := p.key(ctx, c, home)
	if err != nil {
		return nil, &RemoteError{Status: http.StatusBadGateway, Code: "ssh_config_unavailable", Message: "无法验证 SSH 连接配置"}
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil, context.Canceled
	}
	l := p.links[key]
	var evicted SessionRunner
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
		dialCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		l = &link{ready: make(chan struct{}), cancel: cancel}
		p.links[key] = l
		go func() {
			defer cancel()
			runner, e := ManagedDial(p.home)(dialCtx, c, home)
			if e == nil {
				r := runner
				stop := context.AfterFunc(dialCtx, func() { _ = r.Close() })
				l.dialect, e = detectDialect(dialCtx, runner)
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
			l.runner, l.err = runner, e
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
		l.idle = time.AfterFunc(45*time.Second, func() { p.retire(s.key, l, s) })
	}
	p.mu.Unlock()
	if runner != nil {
		_ = runner.Close()
	}
}

func (s *channelLease) Run(ctx context.Context, command string, limit int) (sshremote.Result, error) {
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
	return s.link.runner.Run(ctx, command, limit)
}
