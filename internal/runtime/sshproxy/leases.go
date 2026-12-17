package sshproxy

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/egress"
	"github.com/madou1217/ai_home/internal/runtime/managedproxy"
	"github.com/madou1217/ai_home/internal/runtime/proxypoollease"
	"github.com/madou1217/ai_home/internal/runtime/updateproxy"
)

// LeaseTTL 是单次任务代理租约的默认有效期；客户端应在到期前续租。
const LeaseTTL = 3 * time.Hour

// LeaseManager owns task ingress, never changes a pool's selected global node.
type LeaseManager struct {
	ssh        *Supervisor
	home       string
	pool       *egress.Manager
	mu         sync.Mutex
	leases     map[string]*lease
	closed     bool
	root       context.Context
	cancel     context.CancelFunc
	pending    map[uint64]context.CancelFunc
	pendingSSH map[uint64]sshLeaseIdentity
	sequence   uint64
}
type LeaseView struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	ProxyURL string `json:"proxyUrl"`
	// AnonymousProxyURL 是不要求 Proxy-Authorization 的 loopback 入口。
	//
	// 一部分客户端（winget 的 --proxy 已实测）会把代理 URL 里的 userinfo 丢掉，
	// 又不支持显式凭据，对认证入口一律 407。给它们一个裸 host:port 才能走代理。
	// 只监听 127.0.0.1，作用域与系统代理入口相同。
	AnonymousProxyURL string `json:"-"`
}
type sshLeaseIdentity struct {
	connectionID string
	generation   uint64
}
type lease struct {
	view     LeaseView
	listener net.Listener
	server   *http.Server
	// 匿名入口与认证入口共享同一个 dial，只是不做 Token 校验。
	anonListener net.Listener
	anonServer   *http.Server
	sockets      map[net.Conn]bool
	timer        *time.Timer
	cleanup      func()
	target       *leaseTarget
	expires      time.Time
	closing      bool
}

// engineProvider 只在池管理器真实存在时暴露插件集合，避免 typed-nil 进入接口。
func (m *LeaseManager) engineProvider() proxypoollease.EngineProvider {
	if m == nil || m.pool == nil {
		return nil
	}
	return m.pool
}

func NewLeaseManager(ssh *Supervisor, home string, pool *egress.Manager) *LeaseManager {
	root, cancel := context.WithCancel(context.Background())
	manager := &LeaseManager{ssh: ssh, home: home, pool: pool, leases: map[string]*lease{}, root: root, cancel: cancel, pending: map[uint64]context.CancelFunc{}, pendingSSH: map[uint64]sshLeaseIdentity{}}
	if ssh != nil {
		// Outlets can finish connecting before runtime composition reaches the
		// pool. Read this binding under the supervisor lock on every check.
		if pool != nil {
			ssh.mu.Lock()
			ssh.pool = pool
			ssh.mu.Unlock()
		}
		ssh.onOutletClose(manager.releaseSSHConnection)
		ssh.onClose(manager.Close)
	}
	return manager
}

// Rotation 用当前候选顺序装配自动出口轮换器（进程内，不经管理面 HTTP）。
//
// WebUI 安装作业与 CLI 自动代理共用同一份 updateproxy 状态机，只是取租约的
// 入口不同：这里直接用本进程的 LeaseManager，因此不需要管理密钥。
func (m *LeaseManager) Rotation(notify func(string)) *updateproxy.EgressRotation {
	if m == nil {
		return nil
	}
	return updateproxy.NewEgressRotation(
		func(ctx context.Context) ([]string, error) {
			// 只轮换有可用入口的候选；服务端排序（含健康账本）即优先级。
			ids := make([]string, 0, 8)
			for _, candidate := range m.CandidatesContext(ctx) {
				if candidate.Available && candidate.ID != "" {
					ids = append(ids, candidate.ID)
				}
			}
			if len(ids) == 0 {
				return nil, errors.New("没有可用的受管代理出口")
			}
			return ids, nil
		},
		func(ctx context.Context, selector string) (updateproxy.EgressLease, error) {
			view, err := m.Acquire(ctx, selector)
			if err != nil {
				return updateproxy.EgressLease{}, err
			}
			id := view.ID
			identity := selector
			if selector == "pool" {
				identity = ""
			}
			return updateproxy.EgressLease{
				ID:           selector,
				URL:          view.ProxyURL,
				AnonymousURL: view.AnonymousProxyURL,
				Name:         view.Name,
				Identity:     identity,
				Release: func() {
					m.Release(id)
				},
			}, nil
		},
		notify,
	)
}

// RecordOutcome prefers the source node ID. Legacy callers may still pass
// an exit identity, or only a name if they have no stable selector.
func (m *LeaseManager) RecordOutcome(name string, identity string, ok bool, reason string) {
	if m == nil || m.pool == nil {
		return
	}
	if strings.TrimSpace(identity) != "" {
		m.pool.RecordEgressOutcomeByIdentity(identity, ok, reason)
		return
	}
	m.recordOutcome(name, ok, reason)
}

// recordOutcome 把任务级出口结果写回健康账本（没有池管理器时安全跳过）。
func (m *LeaseManager) recordOutcome(name string, ok bool, reason string) {
	if m == nil || m.pool == nil || strings.TrimSpace(name) == "" {
		return
	}
	m.pool.RecordEgressOutcome(name, ok, reason)
}

func (m *LeaseManager) Acquire(ctx context.Context, selector string) (LeaseView, error) {
	m.mu.Lock()
	if m.closed || len(m.leases)+len(m.pending) >= 64 {
		m.mu.Unlock()
		return LeaseView{}, fmt.Errorf("代理任务已满或管理器已关闭")
	}
	lifetime, cancel := context.WithCancel(m.root)
	m.sequence++
	reservation := m.sequence
	m.pending[reservation] = cancel
	m.pendingSSH[reservation] = sshLeaseIdentity{}
	m.mu.Unlock()
	stopRequestCancellation := context.AfterFunc(ctx, cancel)
	accepted := false
	defer func() {
		stopRequestCancellation()
		m.mu.Lock()
		delete(m.pending, reservation)
		delete(m.pendingSSH, reservation)
		m.mu.Unlock()
		if !accepted {
			cancel()
		}
	}()
	target, err := m.dialer(lifetime, selector)
	if err != nil {
		return LeaseView{}, err
	}
	m.mu.Lock()
	m.pendingSSH[reservation] = target.ssh
	m.mu.Unlock()
	retained := false
	defer func() {
		if !retained {
			target.cleanup()
		}
	}()
	if err = ctx.Err(); err != nil {
		return LeaseView{}, err
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return LeaseView{}, err
	}
	token := make([]byte, 24)
	if _, err = rand.Read(token); err != nil {
		listener.Close()
		return LeaseView{}, err
	}
	id := hex.EncodeToString(token)
	entry := &lease{
		cleanup: func() { cancel(); target.cleanup() }, target: target,
		view: LeaseView{ID: id, Name: target.name}, listener: listener, sockets: map[net.Conn]bool{},
	}
	// Local, anonymous and Upgrade clients share the same source checks,
	// including DNS connections made by the outlet resolver.
	dial := func(ctx context.Context, network, address string) (net.Conn, error) {
		if err := m.validate(ctx, entry, validateDial); err != nil {
			return nil, err
		}
		return target.dial(ctx, network, address)
	}
	// A random Proxy-Authorization token also protects same-host local access.
	ingressToken := id
	entry.view.ProxyURL = "http://aih:" + ingressToken + "@" + listener.Addr().String()
	resolver := managedproxy.NewResolver(dial)
	trackSockets := func(c net.Conn, state http.ConnState) {
		m.mu.Lock()
		defer m.mu.Unlock()
		if state == http.StateClosed {
			delete(entry.sockets, c)
		} else if !entry.closing {
			entry.sockets[c] = true
		} else {
			_ = c.Close()
		}
	}
	entry.server = &http.Server{Handler: managedproxy.Handler{Dial: dial, Resolve: resolver.Resolve, Token: ingressToken, OnTunnelClosed: func(c net.Conn) { m.mu.Lock(); delete(entry.sockets, c); m.mu.Unlock() }}, ReadHeaderTimeout: 10 * time.Second, MaxHeaderBytes: 16 * 1024, ConnState: trackSockets}

	// 匿名入口：与认证入口共享 dial，但 Token 留空（不校验 Proxy-Authorization）。
	// 供那些无法携带代理凭据的客户端使用（winget --proxy 已实测）。
	anonListener, anonErr := net.Listen("tcp", "127.0.0.1:0")
	if anonErr == nil {
		entry.anonListener = anonListener
		entry.anonServer = &http.Server{Handler: managedproxy.Handler{Dial: dial, Resolve: resolver.Resolve, OnTunnelClosed: func(c net.Conn) { m.mu.Lock(); delete(entry.sockets, c); m.mu.Unlock() }}, ReadHeaderTimeout: 10 * time.Second, MaxHeaderBytes: 16 * 1024, ConnState: trackSockets}
		entry.view.AnonymousProxyURL = "http://" + anonListener.Addr().String()
	}
	if err := target.check(lifetime, validateRefresh); err != nil {
		_ = listener.Close()
		if anonListener != nil {
			_ = anonListener.Close()
		}
		return LeaseView{}, err
	}
	m.mu.Lock()
	if m.closed || ctx.Err() != nil || lifetime.Err() != nil || !stopRequestCancellation() || (target.ssh.connectionID != "" && !m.ssh.IsReadyGeneration(target.ssh.connectionID, target.ssh.generation)) {
		m.mu.Unlock()
		_ = listener.Close()
		if anonListener != nil {
			_ = anonListener.Close()
		}
		return LeaseView{}, fmt.Errorf("代理任务已取消或 SSH 出口已撤销")
	}
	delete(m.pending, reservation)
	delete(m.pendingSSH, reservation)
	m.leases[id] = entry
	entry.expires = time.Now().Add(LeaseTTL)
	entry.timer = time.AfterFunc(LeaseTTL, func() { m.Release(id) })
	// Ownership has transferred to the lease map. A concurrent outlet
	// revocation now performs the one authoritative cleanup through Release.
	retained = true
	m.mu.Unlock()
	serve := func(server *http.Server, listener net.Listener) {
		if err := server.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
			m.Release(id)
		}
	}
	go serve(entry.server, listener)
	if entry.anonServer != nil && entry.anonListener != nil {
		go serve(entry.anonServer, entry.anonListener)
	}
	m.mu.Lock()
	active := m.leases[id] == entry && !entry.closing
	m.mu.Unlock()
	if !active {
		return LeaseView{}, fmt.Errorf("代理入口在租约建立期间已撤销")
	}
	accepted = true
	return entry.view, nil
}

func (m *LeaseManager) activeLocked(entry *lease) bool {
	return !m.closed && entry != nil && m.leases[entry.view.ID] == entry && time.Now().Before(entry.expires)
}

func (m *LeaseManager) validate(ctx context.Context, entry *lease, mode validationMode) error {
	m.mu.Lock()
	active := m.activeLocked(entry)
	m.mu.Unlock()
	if !active {
		return errRevoked
	}
	err := entry.target.check(ctx, mode)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, errRevoked) {
		m.Release(entry.view.ID)
	}
	m.mu.Lock()
	active = m.activeLocked(entry)
	m.mu.Unlock()
	if !active {
		return errRevoked
	}
	return err
}

func (m *LeaseManager) Connect(ctx context.Context, id string) (net.Conn, error) {
	m.mu.Lock()
	entry := m.leases[id]
	m.mu.Unlock()
	if err := m.validate(ctx, entry, validateUpgrade); err != nil {
		return nil, err
	}
	conn, err := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "tcp", entry.listener.Addr().String())
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	active := m.activeLocked(entry)
	m.mu.Unlock()
	if !active {
		_ = conn.Close()
		return nil, errRevoked
	}
	return conn, nil
}

func (m *LeaseManager) Renew(id string) bool {
	return m.RenewContext(context.Background(), id) == nil
}

// Only a successful Stop transfers ownership from the old expiry callback.
// Never extend an already expired lease, even when the callback is queued.
func (m *LeaseManager) RenewContext(ctx context.Context, id string) error {
	if m == nil {
		return errRevoked
	}
	m.mu.Lock()
	entry := m.leases[id]
	m.mu.Unlock()
	if err := m.validate(ctx, entry, validateRefresh); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.activeLocked(entry) || !entry.timer.Stop() {
		return errRevoked
	}
	entry.expires = time.Now().Add(LeaseTTL)
	entry.timer.Reset(LeaseTTL)
	return nil
}

func (m *LeaseManager) Release(id string) bool {
	m.mu.Lock()
	entry := m.leases[id]
	if entry == nil {
		m.mu.Unlock()
		return false
	}
	delete(m.leases, id)
	entry.closing = true
	entry.timer.Stop()
	sockets := make([]net.Conn, 0, len(entry.sockets))
	for c := range entry.sockets {
		sockets = append(sockets, c)
	}
	m.mu.Unlock()
	_ = entry.listener.Close()
	_ = entry.server.Close()
	if entry.anonListener != nil {
		_ = entry.anonListener.Close()
	}
	if entry.anonServer != nil {
		_ = entry.anonServer.Close()
	}
	if entry.cleanup != nil {
		entry.cleanup()
	}
	for _, c := range sockets {
		c.Close()
	}
	return true
}

// releaseSSHConnection invalidates all task leases and in-flight acquisitions
// tied to a removed or replaced SSH connection. A transient transport
// disconnect does not call this hook; the outlet may reconnect under the same
// configured identity.
func (m *LeaseManager) releaseSSHConnection(connectionID string, generation uint64) {
	if m == nil || connectionID == "" {
		return
	}
	m.mu.Lock()
	ids := make([]string, 0)
	for id, entry := range m.leases {
		if entry.target.ssh == (sshLeaseIdentity{connectionID, generation}) {
			ids = append(ids, id)
		}
	}
	for reservation, selected := range m.pendingSSH {
		if selected == (sshLeaseIdentity{connectionID, generation}) {
			if cancel := m.pending[reservation]; cancel != nil {
				cancel()
			}
		}
	}
	m.mu.Unlock()
	for _, id := range ids {
		m.Release(id)
	}
}

func (m *LeaseManager) Close() {
	m.mu.Lock()
	m.closed = true
	m.cancel()
	for _, cancel := range m.pending {
		cancel()
	}
	ids := make([]string, 0, len(m.leases))
	for id := range m.leases {
		ids = append(ids, id)
	}
	m.mu.Unlock()
	for _, id := range ids {
		m.Release(id)
	}
}
