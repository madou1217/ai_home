package sshproxy

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/egress"
	"github.com/madou1217/ai_home/internal/runtime/managedproxy"
	"github.com/madou1217/ai_home/internal/runtime/proxykit"
	"github.com/madou1217/ai_home/internal/runtime/proxypoollease"
)

// Temporary failures must not be reported as an expired lease. In particular
// a same-generation SSH reconnect can recover without changing the task URL.
var (
	ErrOutletUnavailable = errors.New("代理出口暂时不可用")
	errRevoked           = errors.New("代理出口已撤销或已更换")
)

type validationMode uint8

const (
	validateDial    validationMode = iota // The real proxy dial checks the listener.
	validateUpgrade                       // Verify local listeners before sending 101.
	validateRefresh                       // Acquisition and renewal bypass source caches.
)

type leaseTarget struct {
	name    string
	ssh     sshLeaseIdentity
	dial    managedproxy.Dialer
	cleanup func()
	check   func(ctx context.Context, mode validationMode) error
}

func (m *LeaseManager) dialer(ctx context.Context, selector string) (*leaseTarget, error) {
	order, nodes := m.candidateSnapshot(ctx)
	auto := selector == "" || selector == "auto"
	var lastErr error
	for _, item := range order {
		if !item.Available || (!auto && item.ID != selector) {
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		// A prior core startup may have taken seconds. Re-read the selected
		// source rather than reusing credentials after a subscription change.
		if lastErr != nil {
			item.Available = false
			fresh, current := m.candidateSnapshot(ctx)
			nodes = current
			for _, next := range fresh {
				if next.ID == item.ID {
					item = next
					break
				}
			}
		}
		target, err := m.dialCandidate(ctx, item, nodes[item.ID])
		if err == nil {
			return target, nil
		}
		if !auto {
			return nil, err
		}
		lastErr = err
	}
	if lastErr != nil {
		return nil, fmt.Errorf("没有成功建立的可用出口（最后一次失败：%w）", lastErr)
	}
	return nil, errors.New("所选代理不存在或未就绪")
}

func (m *LeaseManager) dialCandidate(ctx context.Context, item Candidate, node egress.ProxyNode) (*leaseTarget, error) {
	if !item.Available || (item.ID != "pool" && node.ID != item.ID) {
		return nil, errRevoked
	}
	t := &leaseTarget{name: item.Name, cleanup: func() {}}
	var proxy *url.URL
	switch {
	case item.Source == "ssh":
		id, generation := strings.TrimPrefix(item.ID, "ssh:"), item.Generation
		if !m.ssh.IsReadyGeneration(id, generation) {
			return nil, ErrOutletUnavailable
		}
		t.ssh = sshLeaseIdentity{id, generation}
		t.check = func(ctx context.Context, mode validationMode) error {
			return m.ssh.checkSource(ctx, id, generation, mode == validateRefresh)
		}
		t.dial = func(ctx context.Context, _, address string) (net.Conn, error) {
			return m.ssh.dialOutlet(ctx, id, generation, nil, address)
		}
		return t, nil
	case item.ID == "pool":
		state := m.livePool()
		if state == nil {
			return nil, errRevoked
		}
		proxy, _ = url.Parse(state.ProxyURL)
		if proxy == nil || !loopback(proxy.Hostname()) {
			return nil, errRevoked
		}
		guard := &sourceGuard{id: item.ID}
		t.cleanup = m.pool.RetainPoolLease(state)
		if t.cleanup == nil {
			return nil, errRevoked
		}
		t.check = func(ctx context.Context, mode validationMode) error {
			live := m.livePool()
			if live == nil || live.OwnerPID != state.OwnerPID || live.CorePID != state.CorePID || live.StartedAt != state.StartedAt || live.ProxyURL != state.ProxyURL {
				return errRevoked
			}
			if err := guard.check(ctx, m.home, m.pool, live, mode == validateRefresh); err != nil {
				return err
			}
			if mode != validateDial {
				return checkListener(ctx, proxy)
			}
			return nil
		}
	default:
		guard := &sourceGuard{id: node.ID, connection: connectionKey(node)}
		var core *proxypoollease.Runtime
		if directProtocol(node.Protocol) {
			proxy = &url.URL{Scheme: node.Protocol, Host: net.JoinHostPort(egress.NormalizeServer(node.Server), strconv.Itoa(node.Port))}
			if node.Username != "" || node.Password != "" {
				proxy.User = url.UserPassword(node.Username, node.Password)
			}
		} else {
			var err error
			core, err = proxypoollease.Start(ctx, m.home, node, m.engineProvider())
			if err != nil {
				return nil, errors.New("所选代理内核启动失败")
			}
			proxy, _ = url.Parse(core.ProxyURL())
			t.cleanup = func() { _ = core.Close() }
		}
		t.check = func(ctx context.Context, mode validationMode) error {
			if core != nil && core.ProxyURL() == "" {
				return errRevoked
			}
			if err := guard.check(ctx, m.home, m.pool, nil, mode == validateRefresh); err != nil {
				return err
			}
			if mode != validateDial && loopback(proxy.Hostname()) {
				return checkListener(ctx, proxy)
			}
			return nil
		}
	}
	if proxy == nil || proxy.Host == "" || proxy.Port() == "" {
		t.cleanup()
		return nil, errRevoked
	}
	// Only an explicitly selected / attempted remote endpoint is probed.
	// The public route is still established through the real proxy protocol.
	if !loopback(proxy.Hostname()) {
		if err := checkListener(ctx, proxy); err != nil {
			t.cleanup()
			return nil, err
		}
	}
	t.dial = func(ctx context.Context, _, address string) (net.Conn, error) {
		if proxy.Scheme == "socks5" || proxy.Scheme == "socks5h" {
			return managedproxy.SOCKSDial(ctx, proxy, address)
		}
		return managedproxy.ProxyDial(ctx, proxy, address)
	}
	return t, nil
}

func checkListener(ctx context.Context, proxy *url.URL) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if !listening(ctx, proxy.Hostname(), proxy.Port()) {
		return ErrOutletUnavailable
	}
	return nil
}

// Only compare configuration within an already selected source ID. Do not
// keep a subscription snapshot (or other nodes' credentials) on a lease.
func connectionKey(node egress.ProxyNode) string {
	return digest(strings.Join([]string{node.SubscriptionID, node.Protocol, node.Username, node.Password, proxykit.BuildProxyNodeConnectionKey(proxykit.ProxyNode(node.Raw))}, "\x00"))
}

type sourceGuard struct {
	id, connection string
	pool           *egress.Manager
	revision       uint64
	generation     uint64
	mu             sync.Mutex
	file           os.FileInfo
	checked        time.Time
}

// Pool updates are atomic replacements. Recheck changes immediately; coalesce
// the DB / JSON reads for a burst of Upgrade, DoH and actual proxy dials.
func (g *sourceGuard) check(ctx context.Context, home string, pool *egress.Manager, state *egress.PoolStateFile, refresh bool) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	info, err := os.Stat(filepath.Join(home, "proxy-pool.json"))
	if err != nil {
		if os.IsNotExist(err) {
			return errRevoked
		}
		return ErrOutletUnavailable
	}
	// Policy lives in SQLite, not proxy-pool.json. A committed disable
	// must invalidate the fast path before the very next CONNECT.
	revision := egress.NodePolicyRevision()
	var generation uint64
	if pool != nil {
		generation = pool.ViewGeneration()
	}
	if !refresh && g.file != nil && g.pool == pool && g.revision == revision && g.generation == generation &&
		time.Since(g.checked) < time.Second && os.SameFile(g.file, info) &&
		info.Size() == g.file.Size() && info.ModTime().Equal(g.file.ModTime()) {
		return nil
	}
	g.file = nil // A failed revalidation must invalidate the last positive check.
	nodes, err := egress.ReadProxyPoolNodes(home)
	if err != nil && err.Error() != "egress_pool_no_nodes" {
		return ErrOutletUnavailable
	}
	id := g.id
	if state != nil {
		id, err = pool.TaskPoolNodeID(ctx, state, nodes)
		if err != nil {
			return ErrOutletUnavailable
		}
		if id == "" {
			return errRevoked
		}
	}
	for _, node := range nodes {
		if node.ID != id {
			continue
		}
		policy, policyErr := egress.ReadNodePolicyStrict(ctx, home)
		if policyErr != nil {
			return ErrOutletUnavailable
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if !nodeAvailable(node) || pool.TaskNodeBlocked(policy, node) {
			return errRevoked
		}
		if state == nil && g.connection == "" {
			// The SSH listener may rotate, but the managed source may not.
			if node.SubscriptionID != managedSourceID || node.Raw["managedBy"] != "sshproxy" {
				return errRevoked
			}
		} else if state == nil && connectionKey(node) != g.connection {
			return errRevoked
		}
		g.file, g.checked, g.pool = info, time.Now(), pool
		g.revision, g.generation = revision, generation
		return nil
	}
	return errRevoked
}
