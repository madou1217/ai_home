// Package sshproxy owns authenticated, loopback-only SSH network outlets.
package sshproxy

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sort"
	"sync"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/sshremote"
	"github.com/madou1217/ai_home/internal/runtime/egress"
	"github.com/madou1217/ai_home/internal/runtime/managedproxy"
	"golang.org/x/crypto/ssh"
)

const (
	probeInterval       = 25 * time.Second
	egressProbeInterval = 90 * time.Second
	// Allow one complete probe plus scheduling slack, but not a suspended
	// machine or a stuck probe to keep advertising the previous success.
	egressMaxAge = egressProbeInterval + egressProbeTimeout + 15*time.Second
)

type Candidate struct {
	Selector      string `json:"selector,omitempty"` // Tagged only when a legacy ID can be mistaken for a name or region.
	ID            string `json:"id"`
	Name          string `json:"name"`
	Source        string `json:"source"`
	Available     bool   `json:"available"`
	Error         string `json:"error,omitempty"`
	Health        string `json:"health,omitempty"`
	CooldownUntil int64  `json:"cooldownUntil,omitempty"`
	// Country/City/CityCode 是代理解析出的地区，供 --proxy 范围筛选与补全。
	// Country 为 ISO alpha-2；CityCode 为 IATA 3 字码；未知时为空。
	Country   string `json:"country,omitempty"`
	City      string `json:"city,omitempty"`
	CityCode  string `json:"cityCode,omitempty"`
	Region    string `json:"region,omitempty"`
	GeoSource string `json:"geoSource,omitempty"`
	// Identity 是健康账本使用的源节点 ID，不是可复用的 endpoint。
	// 不对外序列化：它是内部对账用的，不属于给用户/客户端的候选契约。
	Identity   string `json:"-"`
	Generation uint64 `json:"-"`
}
type outlet struct {
	spec       spec
	generation uint64
	cancel     context.CancelFunc
	client     *sshremote.Client
	listener   net.Listener
	server     *http.Server
	token      string
	port       int
	checkedAt  time.Time
	source     *sourceGuard
	err        string
	sockets    map[net.Conn]bool
}
type Supervisor struct {
	home, aiHome     string
	known            map[string]string
	hostKeyPolicy    ssh.HostKeyCallback
	mu               sync.Mutex
	entries          map[string]*outlet
	pool             *egress.Manager
	closed           bool
	publishMu        sync.Mutex
	closeHooks       []func()
	outletCloseHooks []func(string, uint64)
	nextGeneration   uint64
}

func New(aiHome, home string, known map[string]string) *Supervisor {
	return &Supervisor{home: home, aiHome: aiHome, known: known, entries: map[string]*outlet{}}
}

// NewWithHostKeyPolicy verifies the current durable policy on every handshake.
func NewWithHostKeyPolicy(aiHome, home string, policy ssh.HostKeyCallback) *Supervisor {
	s := New(aiHome, home, nil)
	s.hostKeyPolicy = policy
	return s
}

func (s *Supervisor) Reconcile(raw []byte) error {
	items, err := specs(raw, s.home, s.known)
	if err != nil {
		return err
	}
	wanted := map[string]spec{}
	for _, item := range items {
		item.Config = sshremote.WithHostKeyPolicy(item.Config, s.hostKeyPolicy)
		wanted[item.ID] = item
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return fmt.Errorf("SSH proxy supervisor closed")
	}
	var closing []*outlet
	type pendingStart struct {
		ctx   context.Context
		entry *outlet
	}
	var starting []pendingStart
	for id, current := range s.entries {
		next, ok := wanted[id]
		if !ok || !sameSpec(current.spec, next) {
			closing = append(closing, current)
			delete(s.entries, id)
		} else {
			// Display labels are not part of the transport identity. Renaming a
			// host must not close its live sockets or rotate its credentials.
			current.spec.Name = next.Name
		}
	}
	for id, item := range wanted {
		if _, ok := s.entries[id]; ok {
			continue
		}
		ctx, cancel := context.WithCancel(context.Background())
		s.nextGeneration++
		if s.nextGeneration == 0 {
			s.nextGeneration++
		}
		entry := &outlet{spec: item, generation: s.nextGeneration, cancel: cancel, err: item.Error, sockets: map[net.Conn]bool{}}
		s.entries[id] = entry
		if item.Error == "" {
			starting = append(starting, pendingStart{ctx: ctx, entry: entry})
		}
	}
	s.mu.Unlock()
	// Revoke old-generation leases before a replacement with the same stable
	// connection ID can become ready and accept a new lease.
	for _, entry := range closing {
		s.closeOutlet(entry)
		s.notifyOutletClosed(entry.spec.ID, entry.generation)
	}
	for _, item := range starting {
		go s.run(item.ctx, item.entry)
	}
	return s.publish()
}
func sameSpec(a, b spec) bool {
	aRaw, _ := json.Marshal(struct {
		ID, Error string
		Config    any
	}{a.ID, a.Error, configIdentity(a.Config)})
	bRaw, _ := json.Marshal(struct {
		ID, Error string
		Config    any
	}{b.ID, b.Error, configIdentity(b.Config)})
	return string(aRaw) == string(bRaw)
}
func configIdentity(c sshremote.Config) any {
	var jump any
	if c.Jump != nil {
		jump = configIdentity(*c.Jump)
	}
	return []any{c.Host, c.Port, c.User, c.AuthType, c.Password, c.PrivateKey, c.IdentityFile, jump}
}

func (s *Supervisor) run(ctx context.Context, entry *outlet) {
	attempt := 0
	for ctx.Err() == nil {
		client, err := sshremote.Dial(ctx, entry.spec.Config, 15*time.Second)
		if err == nil {
			err = s.serve(ctx, entry, client)
		}
		s.mu.Lock()
		if s.entries[entry.spec.ID] == entry && ctx.Err() == nil {
			entry.err = safeError(err)
		}
		s.mu.Unlock()
		_ = s.publish()
		attempt++
		delay := time.Duration(attempt*2) * time.Second
		if delay > 30*time.Second {
			delay = 30 * time.Second
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
	}
}
func safeError(err error) string {
	if err == nil {
		return "SSH connection closed"
	}
	if typed, ok := err.(*sshremote.Error); ok {
		return typed.Error()
	}
	return "SSH outlet unavailable"
}
func (s *Supervisor) serve(ctx context.Context, entry *outlet, client *sshremote.Client) error {
	defer client.Close()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer listener.Close()
	secret := make([]byte, 24)
	if _, err = rand.Read(secret); err != nil {
		return err
	}
	token := hex.EncodeToString(secret)
	// The published URL is also consumed directly, outside the lease API.
	dial := func(ctx context.Context, _, address string) (net.Conn, error) {
		return s.dialOutlet(ctx, entry.spec.ID, entry.generation, client, address)
	}
	resolver := managedproxy.NewResolver(dial)
	server := &http.Server{Handler: managedproxy.Handler{Dial: dial, Resolve: resolver.Resolve, Token: token, OnTunnelClosed: func(c net.Conn) { s.mu.Lock(); delete(entry.sockets, c); s.mu.Unlock() }}, ReadHeaderTimeout: 10 * time.Second, MaxHeaderBytes: 16 * 1024, ConnState: func(connection net.Conn, state http.ConnState) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if state == http.StateClosed {
			delete(entry.sockets, connection)
		} else if entry.client == client {
			entry.sockets[connection] = true
		} else {
			_ = connection.Close()
		}
	}}
	s.mu.Lock()
	if s.entries[entry.spec.ID] != entry || s.closed {
		s.mu.Unlock()
		return fmt.Errorf("outlet replaced")
	}
	entry.client = client
	entry.listener = listener
	entry.server = server
	entry.token = token
	entry.port = listener.Addr().(*net.TCPAddr).Port
	entry.err = ""
	s.mu.Unlock()
	done := make(chan error, 1)
	serverDone := make(chan error, 1)
	go func() { done <- client.Wait() }()
	go func() { serverDone <- server.Serve(listener) }()
	ticker := time.NewTicker(probeInterval)
	defer ticker.Stop()
	defer server.Close()
	probeCtx, stopProbes := context.WithCancel(ctx)
	go s.monitorEgress(probeCtx, entry, client)
	defer func() {
		stopProbes()
		s.mu.Lock()
		entry.client, entry.listener, entry.server = nil, nil, nil
		entry.port, entry.token, entry.checkedAt = 0, "", time.Time{}
		entry.source = nil
		sockets := entry.sockets
		entry.sockets = make(map[net.Conn]bool)
		s.mu.Unlock()
		for socket := range sockets {
			_ = socket.Close()
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-done:
			return err
		case err := <-serverDone:
			if errors.Is(err, http.ErrServerClosed) {
				return nil
			}
			return err
		case <-ticker.C:
			probe, cancel := context.WithTimeout(ctx, 10*time.Second)
			err := client.KeepAlive(probe)
			cancel()
			if err != nil {
				return err
			}
		}
	}
}

// Keep the HTTPS probe independent of transport liveness. A failed route
// need not tear down the SSH client or revoke same-generation task leases.
func (s *Supervisor) monitorEgress(ctx context.Context, entry *outlet, client *sshremote.Client) {
	ticker := time.NewTicker(egressProbeInterval)
	defer ticker.Stop()
	for ctx.Err() == nil {
		err := probeOutlet(ctx, client)
		s.mu.Lock()
		if ctx.Err() != nil || s.closed || s.entries[entry.spec.ID] != entry || entry.client != client {
			s.mu.Unlock()
			return
		}
		if err != nil || !entry.ready() {
			entry.source = nil
		}
		entry.checkedAt = time.Now().Round(0) // wall time also advances during sleep
		entry.err = ""
		if err != nil {
			entry.err = "SSH connected; public HTTPS egress unavailable"
		}
		s.mu.Unlock()
		if publishErr := s.publish(); publishErr == nil && err == nil {
			s.mu.Lock()
			if entry.client == client && entry.source == nil {
				entry.source = &sourceGuard{id: "ssh:" + entry.spec.ID}
			}
			s.mu.Unlock()
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Called with s.mu held. All consumers use the same freshness boundary.
func (entry *outlet) ready() bool {
	if entry == nil || entry.err != "" || entry.client == nil || entry.listener == nil || entry.server == nil || entry.port <= 0 || entry.token == "" {
		return false
	}
	age := time.Since(entry.checkedAt)
	return age >= 0 && age < egressMaxAge
}

func (entry *outlet) unavailableReason() string {
	if entry.err != "" {
		return entry.err
	}
	if entry.checkedAt.IsZero() {
		return "SSH 出口正在连接或验证"
	}
	return "SSH 出口探测已过期"
}

func (s *Supervisor) Candidates() []Candidate {
	s.mu.Lock()
	defer s.mu.Unlock()
	result := make([]Candidate, 0, len(s.entries))
	for id, entry := range s.entries {
		item := Candidate{ID: "ssh:" + id, Name: entry.spec.Name, Source: "ssh", Available: entry.ready(), Identity: "ssh:" + id, Generation: entry.generation}
		if !item.Available {
			item.Error = entry.unavailableReason()
		}
		result = append(result, item)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].ID < result[j].ID })
	return result
}
func (s *Supervisor) Dial(ctx context.Context, id, address string) (net.Conn, error) {
	return s.dialOutlet(ctx, id, 0, nil, address)
}

// Leases follow reconnects within their generation. Published HTTP listeners
// are tied more strictly to the exact SSH client which owns the listener.
func (s *Supervisor) dialOutlet(ctx context.Context, id string, generation uint64, owner *sshremote.Client, address string) (net.Conn, error) {
	s.mu.Lock()
	entry := s.entries[id]
	var client *sshremote.Client
	if !s.closed && entry.ready() && (generation == 0 || entry.generation == generation) && (owner == nil || entry.client == owner) {
		client = entry.client
	}
	s.mu.Unlock()
	if client == nil {
		return nil, fmt.Errorf("SSH proxy not ready or revoked")
	}
	if owner != nil || generation == 0 {
		if err := s.checkSource(ctx, id, entry.generation, false); err != nil {
			return nil, err
		}
	}
	conn, err := client.DialTCP(ctx, "tcp", address)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	valid := !s.closed && s.entries[id] == entry && entry.ready() && entry.client == client
	s.mu.Unlock()
	if !valid {
		_ = conn.Close()
		return nil, fmt.Errorf("SSH proxy replaced during dial")
	}
	return conn, nil
}
func (s *Supervisor) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	entries := make([]*outlet, 0, len(s.entries))
	for _, entry := range s.entries {
		entries = append(entries, entry)
	}
	s.entries = map[string]*outlet{}
	hooks := append([]func(){}, s.closeHooks...)
	s.mu.Unlock()
	for _, entry := range entries {
		s.closeOutlet(entry)
		s.notifyOutletClosed(entry.spec.ID, entry.generation)
	}
	for _, hook := range hooks {
		hook()
	}
	_ = s.publish()
}

func (s *Supervisor) closeOutlet(entry *outlet) {
	s.mu.Lock()
	entry.cancel()
	server, client, listener := entry.server, entry.client, entry.listener
	sockets := make([]net.Conn, 0, len(entry.sockets))
	for c := range entry.sockets {
		sockets = append(sockets, c)
	}
	s.mu.Unlock()
	if listener != nil {
		_ = listener.Close()
	}
	if server != nil {
		_ = server.Close()
	}
	if client != nil {
		_ = client.Close()
	}
	for _, c := range sockets {
		_ = c.Close()
	}
}

// A missing publication during a reconnect is transient. Configuration
// replacement and explicit source removal revoke the selected target.
func (s *Supervisor) checkSource(ctx context.Context, id string, generation uint64, refresh bool) error {
	s.mu.Lock()
	entry := s.entries[id]
	if s.closed || entry == nil || entry.generation != generation {
		s.mu.Unlock()
		return errRevoked
	}
	guard, ready, pool := entry.source, entry.ready(), s.pool
	s.mu.Unlock()
	if !ready || guard == nil {
		return ErrOutletUnavailable
	}
	err := guard.check(ctx, s.aiHome, pool, nil, refresh)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.entries[id] != entry {
		return errRevoked
	}
	if guard != entry.source || !entry.ready() {
		return ErrOutletUnavailable
	}
	return err
}

// IsReadyGeneration binds a lease acquisition to the exact outlet generation
// selected before any asynchronous reconnect or same-ID configuration replace.
func (s *Supervisor) IsReadyGeneration(id string, generation uint64) bool {
	if s == nil || generation == 0 {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.entries[id]
	return !s.closed && entry.ready() && entry.generation == generation
}

func (s *Supervisor) onOutletClose(hook func(string, uint64)) {
	if s == nil || hook == nil {
		return
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.outletCloseHooks = append(s.outletCloseHooks, hook)
	s.mu.Unlock()
}

func (s *Supervisor) notifyOutletClosed(id string, generation uint64) {
	if s == nil || id == "" {
		return
	}
	s.mu.Lock()
	hooks := append([]func(string, uint64){}, s.outletCloseHooks...)
	s.mu.Unlock()
	for _, hook := range hooks {
		hook(id, generation)
	}
}

func (s *Supervisor) onClose(hook func()) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		hook()
		return
	}
	s.closeHooks = append(s.closeHooks, hook)
	s.mu.Unlock()
}
