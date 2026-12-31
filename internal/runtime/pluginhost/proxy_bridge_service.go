package pluginhost

import (
	"context"
	"net"
	"strconv"
	"sync"
	"time"
)

var processBridgeServices = struct {
	sync.Mutex
	owners [4]*processBridgeService
}{}

type processBridgeListener struct {
	listener net.Listener
	once     sync.Once
	done     chan struct{}
	err      error
}

func (l *processBridgeListener) beginClose() {
	if l != nil {
		l.once.Do(func() {
			go func() {
				l.err = l.listener.Close()
				close(l.done)
			}()
		})
	}
}

func (l *processBridgeListener) collected() bool {
	return l == nil || (channelDone(l.done) && l.err == nil)
}

type processBridgeService struct {
	mu          sync.Mutex
	slot        int
	admission   *processBridgeAdmission
	admitted    func() bool // Exact original generation + publication epoch.
	onDone      func(*processBridgeService)
	ctx         context.Context
	cancel      context.CancelFunc
	bindCtx     context.Context
	bindCancel  context.CancelFunc
	ready       chan struct{}
	done        chan struct{}
	monitorDone chan struct{}
	listener    *processBridgeListener
	pending     *processBridgeSocket // One overload/late accept owner per service.
	clients     [32]*processBridgeClient
	phase       string
	address     string
	err         error
}

// No listener is bound before an authorized published lifecycle/control call.
// The start parent bounds bind/ack only, not the lifetime of future clients.
func beginProcessBridgeService(parent context.Context, admission *processBridgeAdmission, admitted func() bool, onDone func(*processBridgeService)) (*processBridgeService, error) {
	if parent == nil || parent.Err() != nil || admission == nil || admitted == nil || !admitted() ||
		!admission.ceiling.AllowsListen(admission.config.listenHost, admission.config.listenPort) ||
		(admission.config.static == nil && admission.config.upstreamRef == "") {
		return nil, bridgePolicyError()
	}
	processBridgeServices.Lock()
	slot := -1
	for i, original := range processBridgeServices.owners {
		if original == nil {
			slot = i
			break
		}
	}
	if slot < 0 {
		processBridgeServices.Unlock()
		return nil, brokerError("plugin_host_broker_busy")
	}
	ctx, cancel := context.WithCancel(context.Background())
	bindCtx, bindCancel := context.WithCancel(parent)
	s := &processBridgeService{slot: slot, admission: admission, admitted: admitted, onDone: onDone,
		ctx: ctx, cancel: cancel, bindCtx: bindCtx, bindCancel: bindCancel,
		ready: make(chan struct{}), done: make(chan struct{}), monitorDone: make(chan struct{}), phase: "starting"}
	processBridgeServices.owners[slot] = s
	processBridgeServices.Unlock()
	// Caller publishes this exact original owner before starting s.run().
	return s, nil
}

func (s *processBridgeService) waitReady(ctx context.Context) error {
	select {
	case <-s.ready:
		s.mu.Lock()
		listening, err := s.phase == "listening", s.err
		s.mu.Unlock()
		if listening && s.ctx.Err() == nil && s.admitted() {
			return nil
		}
		if err != nil {
			return err
		}
		return brokerError("plugin_host_parent_expired")
	case <-ctx.Done():
		s.stop() // Late original Listen result remains with s.run().
		return brokerError("plugin_host_broker_retirement_unknown")
	}
}

func (s *processBridgeService) stop() {
	s.cancel()
	s.bindCancel()
	s.mu.Lock()
	listener, pending, clients := s.listener, s.pending, s.clients
	if s.phase != "stopped" && s.phase != "unknown" {
		s.phase = "stopping"
	}
	s.mu.Unlock()
	listener.beginClose()
	pending.beginClose()
	for _, client := range clients {
		if client != nil {
			client.stop()
		}
	}
}

func (s *processBridgeService) stopWait(ctx context.Context) error {
	s.stop()
	select {
	case <-s.done:
		if s.collected() {
			return nil
		}
	case <-ctx.Done():
	}
	return brokerError("plugin_host_broker_retirement_unknown")
}

func (s *processBridgeService) collected() bool {
	if !channelDone(s.done) {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.phase == "stopped"
}

func (s *processBridgeService) clientDone(client *processBridgeClient) {
	// Only a fresh same-original complete receipt can remove the reference.
	if !client.collected() {
		return
	}
	s.mu.Lock()
	if s.clients[client.slot] == client {
		s.clients[client.slot] = nil
	}
	s.mu.Unlock()
}

func (s *processBridgeService) run() {
	go s.monitor()
	ready := false
	defer func() {
		if !ready {
			close(s.ready)
		}
		s.finish()
	}()
	if s.ctx.Err() != nil || s.bindCtx.Err() != nil || !s.admitted() {
		return
	}
	address := net.JoinHostPort(s.admission.config.listenHost, strconv.Itoa(s.admission.config.listenPort))
	listener, err := (&net.ListenConfig{}).Listen(s.bindCtx, "tcp", address)
	if listener != nil {
		original := &processBridgeListener{listener: listener, done: make(chan struct{})}
		actualAddress := listener.Addr().String()
		s.mu.Lock()
		s.listener, s.address = original, actualAddress
		s.mu.Unlock()
	}
	if err != nil || listener == nil || s.ctx.Err() != nil || s.bindCtx.Err() != nil || !s.admitted() {
		s.mu.Lock()
		s.err = brokerError("plugin_proxy_bridge_listen_failed")
		s.mu.Unlock()
		return
	}
	s.mu.Lock()
	s.phase = "listening"
	s.mu.Unlock()
	close(s.ready)
	ready = true
	for {
		conn, acceptErr := listener.Accept()
		if conn != nil {
			// Store the original accepted socket before any policy callback,
			// client-slot admission or possible cancellation/late error.
			pending := ownProcessBridgeSocket(conn)
			s.mu.Lock()
			s.pending = pending
			s.mu.Unlock()
			if acceptErr != nil || s.ctx.Err() != nil || !s.admitted() {
				return
			}
			client, clientErr := beginProcessBridgeClient(s.ctx, pending, s.admission, s.admitted, s.clientDone)
			if clientErr != nil {
				// At most one blocked/UNKNOWN overload Close per service, four
				// globally. Never spawn unbounded rejected-client goroutines.
				pending.beginClose()
				<-pending.done
				if !pending.collected() {
					return
				}
				s.mu.Lock()
				if s.pending == pending {
					s.pending = nil
				}
				s.mu.Unlock()
			} else {
				s.mu.Lock()
				s.clients[client.slot] = client
				if s.pending == pending {
					s.pending = nil
				}
				s.mu.Unlock()
				go client.run() // Owner registered first; no completion race.
			}
		}
		if acceptErr != nil || s.ctx.Err() != nil {
			if acceptErr != nil && s.ctx.Err() == nil {
				s.mu.Lock()
				s.err = brokerError("plugin_proxy_bridge_accept_failed")
				s.mu.Unlock()
			}
			return
		}
	}
}

func (s *processBridgeService) finish() {
	s.stop()
	<-s.monitorDone
	s.mu.Lock()
	listener, pending, clients := s.listener, s.pending, s.clients
	s.mu.Unlock()
	if listener != nil {
		<-listener.done
	}
	if pending != nil {
		<-pending.done
	}
	confirmed := listener.collected() && pending.collected()
	for _, client := range clients {
		if client != nil {
			<-client.done
			confirmed = client.collected() && confirmed
		}
	}
	s.mu.Lock()
	s.phase = "stopped"
	if !confirmed {
		s.phase = "unknown"
		s.err = brokerError("plugin_host_broker_retirement_unknown")
	}
	s.mu.Unlock()
	close(s.done)
	if s.onDone != nil {
		s.onDone(s)
	}
	if confirmed {
		processBridgeServices.Lock()
		if processBridgeServices.owners[s.slot] == s {
			processBridgeServices.owners[s.slot] = nil
		}
		processBridgeServices.Unlock()
	}
}

func (s *processBridgeService) monitor() {
	defer close(s.monitorDone)
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-ticker.C:
			if !s.admitted() {
				s.stop() // Real revocation closes existing original long-lived sockets.
				return
			}
		}
	}
}
