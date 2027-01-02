package pluginhost

import (
	"bytes"
	"context"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

// Pending dials, relays, native Close and UNKNOWN owners all retain capacity.
var processBridgeClients = struct {
	sync.Mutex
	owners [32]*processBridgeClient
}{}

type processBridgeClient struct {
	mu              sync.Mutex
	ctx             context.Context
	cancel          context.CancelFunc
	done            chan struct{}
	cancelDone      chan struct{}
	slot            int
	admission       *processBridgeAdmission
	admitted        func() bool // Actual serving generation, NOT the ended start RPC.
	onDone          func(*processBridgeClient)
	input           *processBridgeSocket
	output          *processBridgeSocket
	priorOutput     *processBridgeSocket
	entry           *processBridgeEntryRead
	priorEntry      *processBridgeEntryRead
	probeTarget     *processBridgeTarget
	err             error
	firstAttemptErr error // Preserved even when one real managed rotation succeeds.
	phase           string
	raw             [processBridgeHeaderLimit]byte
	header          [processBridgeHeaderLimit]byte
	responseHeader  [processBridgeHeaderLimit]byte
	control         [768]byte
	relay           [2][32768]byte
	bytesUp         atomic.Uint64
	bytesDown       atomic.Uint64
}

// On error the accept owner still owns conn, including its original Close.
// Success transfers conn into this finite original client owner exactly once.
func beginProcessBridgeClient(ctx context.Context, input *processBridgeSocket, admission *processBridgeAdmission, admitted func() bool, onDone func(*processBridgeClient)) (*processBridgeClient, error) {
	return reserveProcessBridgeClient(ctx, input, nil, admission, admitted, onDone)
}

func reserveProcessBridgeClient(ctx context.Context, input *processBridgeSocket, probe *processBridgeTarget, admission *processBridgeAdmission, admitted func() bool, onDone func(*processBridgeClient)) (*processBridgeClient, error) {
	if ctx == nil || ctx.Err() != nil || (probe == nil && (input == nil || input.conn == nil)) || admission == nil || admitted == nil || !admitted() {
		return nil, brokerError("plugin_host_parent_expired")
	}
	processBridgeClients.Lock()
	slot := -1
	for i, original := range processBridgeClients.owners {
		if original == nil {
			slot = i
			break
		}
	}
	if slot < 0 {
		processBridgeClients.Unlock()
		return nil, brokerError("plugin_host_broker_busy")
	}
	clientCtx, cancel := context.WithCancel(ctx)
	a := &processBridgeClient{ctx: clientCtx, cancel: cancel, done: make(chan struct{}), cancelDone: make(chan struct{}), slot: slot,
		admission: admission, admitted: admitted, onDone: onDone, input: input, probeTarget: probe, phase: "header"}
	processBridgeClients.owners[slot] = a
	processBridgeClients.Unlock()
	context.AfterFunc(clientCtx, func() {
		a.stop()
		close(a.cancelDone)
	})
	// Caller registers this exact owner before starting a.run().
	return a, nil
}

func (a *processBridgeClient) allowed(target processBridgeTarget) bool {
	return a.ctx.Err() == nil && a.admitted() && a.admission.ceiling.AllowsTarget(target.host, target.port)
}

func (a *processBridgeClient) stop() {
	a.cancel()
	a.input.beginClose()
	a.mu.Lock()
	output, prior := a.output, a.priorOutput
	a.mu.Unlock()
	prior.beginClose()
	output.beginClose() // Late original dial result is separately retained by run.
}

func (a *processBridgeClient) collected() bool {
	return channelDone(a.done) && a.input.collected() && a.output.collected() && a.priorOutput.collected() && (a.entry == nil || a.entry.collected()) && (a.priorEntry == nil || a.priorEntry.collected())
}

func (a *processBridgeClient) recordError(err error) {
	if err == nil {
		return
	}
	a.mu.Lock()
	if a.err == nil {
		a.err = err
	}
	a.mu.Unlock()
}

func (a *processBridgeClient) run() {
	if a.probeTarget != nil {
		ctx, cancel := context.WithTimeout(a.ctx, 15*time.Second)
		err := a.connectUpstream(ctx, *a.probeTarget)
		cancel()
		a.recordError(err)
	} else {
		a.recordError(a.serve())
	}
	a.stop()
	// Bounded callers may already have returned UNKNOWN; the same worker still
	// waits for the original file read, socket closes and original relay joins.
	if a.entry != nil {
		<-a.entry.done
	}
	if a.priorEntry != nil {
		<-a.priorEntry.done
	}
	if a.input != nil {
		<-a.input.done
	}
	if a.output != nil {
		<-a.output.done
	}
	if a.priorOutput != nil {
		<-a.priorOutput.done
	}
	<-a.cancelDone // Join the same context-cancellation callback too.
	clear(a.control[:])
	confirmed := a.input.collected() && a.output.collected() && a.priorOutput.collected() && (a.entry == nil || a.entry.collected()) && (a.priorEntry == nil || a.priorEntry.collected())
	a.mu.Lock()
	a.phase = "closed"
	if !confirmed {
		a.phase = "unknown"
		a.err = brokerError("plugin_host_broker_retirement_unknown")
	}
	a.mu.Unlock()
	close(a.done)
	if a.onDone != nil {
		a.onDone(a) // No client/registry/runtime/host mutex is held.
	}
	if confirmed {
		processBridgeClients.Lock()
		if processBridgeClients.owners[a.slot] == a {
			processBridgeClients.owners[a.slot] = nil
		}
		processBridgeClients.Unlock()
	}
}

func (a *processBridgeClient) serve() error {
	if a.input.conn.SetReadDeadline(time.Now().Add(10*time.Second)) != nil {
		return brokerError("plugin_proxy_bridge_request_failed")
	}
	used := 0
	for used < len(a.raw) {
		n, err := a.input.conn.Read(a.raw[used:])
		used += n
		if bytes.Contains(a.raw[:used], []byte("\r\n\r\n")) {
			break
		}
		if err != nil || n == 0 || a.ctx.Err() != nil {
			return brokerError("plugin_proxy_bridge_request_failed")
		}
	}
	request, err := parseProcessBridgeRequest(a.raw[:used], a.header[:])
	if err != nil {
		a.failureResponse(400)
		return brokerError("plugin_proxy_bridge_request_failed")
	}
	if !a.allowed(request.target) {
		a.failureResponse(403)
		return brokerError("plugin_host_permission_denied")
	}
	dialCtx, cancel := context.WithTimeout(a.ctx, 15*time.Second)
	defer cancel()
	if err := a.connectUpstream(dialCtx, request.target); err != nil {
		a.failureResponse(502)
		return err
	}
	if !a.allowed(request.target) {
		return brokerError("plugin_host_parent_expired")
	}
	if a.input.conn.SetReadDeadline(time.Time{}) != nil {
		return brokerError("plugin_proxy_bridge_request_failed")
	}
	if request.connect {
		if a.input.conn.SetWriteDeadline(time.Now().Add(5*time.Second)) != nil ||
			writeBridgeBytes(a.input.conn, []byte("HTTP/1.1 200 Connection Established\r\n\r\n")) != nil ||
			a.input.conn.SetWriteDeadline(time.Time{}) != nil {
			return brokerError("plugin_proxy_bridge_request_failed")
		}
	} else {
		if a.output.conn.SetWriteDeadline(time.Now().Add(5*time.Second)) != nil || writeBridgeBytes(a.output.conn, request.header) != nil {
			return brokerError("plugin_proxy_bridge_upstream_failed")
		}
	}
	if !request.connect {
		if a.output.conn.SetDeadline(time.Time{}) != nil {
			return brokerError("plugin_proxy_bridge_upstream_failed")
		}
		return a.serveOrdinaryHTTP(request)
	}
	if len(request.body) > 0 {
		if a.output.conn.SetWriteDeadline(time.Now().Add(5*time.Second)) != nil || writeBridgeBytes(a.output.conn, request.body) != nil {
			return brokerError("plugin_proxy_bridge_upstream_failed")
		}
		a.bytesUp.Add(uint64(len(request.body)))
	}
	if a.output.conn.SetDeadline(time.Time{}) != nil {
		return brokerError("plugin_proxy_bridge_upstream_failed")
	}
	a.mu.Lock()
	a.phase = "relay"
	a.mu.Unlock()
	// No short tunnel lifetime or idle timeout is used to replace long-lived
	// business. Actual stop/revocation closes the same original sockets.
	joined := [2]chan struct{}{make(chan struct{}), make(chan struct{})}
	go a.pump(a.input.conn, a.output.conn, a.relay[0][:], &a.bytesUp, joined[0])
	go a.pump(a.output.conn, a.input.conn, a.relay[1][:], &a.bytesDown, joined[1])
	<-joined[0]
	<-joined[1]
	return nil
}

func (a *processBridgeClient) failureResponse(status int) {
	if a.ctx.Err() != nil || !a.admitted() {
		return
	}
	response := "HTTP/1.1 502 Bad Gateway\r\nConnection: close\r\nContent-Length: 0\r\n\r\n"
	if status == 400 {
		response = "HTTP/1.1 400 Bad Request\r\nConnection: close\r\nContent-Length: 0\r\n\r\n"
	} else if status == 403 {
		response = "HTTP/1.1 403 Forbidden\r\nConnection: close\r\nContent-Length: 0\r\n\r\n"
	}
	if a.input.conn.SetWriteDeadline(time.Now().Add(5*time.Second)) == nil {
		_ = writeBridgeBytes(a.input.conn, []byte(response))
	}
}

func (a *processBridgeClient) pump(source io.Reader, destination net.Conn, buffer []byte, count *atomic.Uint64, done chan struct{}) {
	defer close(done)
	for {
		n, err := source.Read(buffer)
		if n > 0 {
			if writeBridgeBytes(destination, buffer[:n]) != nil {
				a.recordError(brokerError("plugin_proxy_bridge_relay_failed"))
				a.stop()
				return
			}
			count.Add(uint64(n))
		}
		if err == io.EOF {
			if closer, ok := destination.(interface{ CloseWrite() error }); ok && closer.CloseWrite() == nil {
				return // Preserve the other original direction until actual EOF/stop.
			}
		}
		if err != nil || n == 0 {
			if a.ctx.Err() == nil {
				a.recordError(brokerError("plugin_proxy_bridge_relay_failed"))
			}
			a.stop()
			return
		}
	}
}

func (a *processBridgeClient) resolveUpstream(ctx context.Context, target processBridgeTarget) (processBridgeUpstream, error) {
	if !a.allowed(target) {
		return processBridgeUpstream{}, brokerError("plugin_host_permission_denied")
	}
	config := a.admission.config
	switch {
	case config.upstreamRef == "proxy.serve.current":
		var err error
		a.entry, err = beginProcessBridgeEntryRead(ctx, a.admission, func() bool { return a.allowed(target) })
		if err != nil {
			return processBridgeUpstream{}, err
		}
		return a.entry.wait(ctx)
	case config.static != nil && config.upstreamRef == "":
		return *config.static, nil
	default:
		return processBridgeUpstream{}, bridgePolicyError()
	}
}

// Exactly one bounded managed-rotation retry, and only after the first original
// read/socket Close is confirmed. No retry for a target rejection, static URL,
// unchanged entry, failed/UNKNOWN Close, expired owner or a third attempt.
func (a *processBridgeClient) connectUpstream(ctx context.Context, target processBridgeTarget) error {
	first, err := a.resolveUpstream(ctx, target)
	if err != nil {
		return err
	}
	err = a.dialSOCKS(ctx, first, target)
	a.firstAttemptErr = err
	if err == nil || a.admission.config.upstreamRef != "proxy.serve.current" ||
		bridgeErrorCode(err) != "plugin_proxy_bridge_upstream_failed" || !a.allowed(target) || ctx.Err() != nil {
		return err
	}
	a.mu.Lock()
	original := a.output
	a.mu.Unlock()
	if original != nil {
		original.beginClose()
		select {
		case <-original.done:
			if !original.collected() {
				return brokerError("plugin_host_broker_retirement_unknown")
			}
		case <-ctx.Done():
			return brokerError("plugin_host_broker_retirement_unknown")
		}
	}
	if a.entry == nil || !a.entry.collected() || !a.allowed(target) {
		return brokerError("plugin_host_broker_retirement_unknown")
	}
	a.mu.Lock()
	a.priorOutput, a.output = original, nil
	a.mu.Unlock()
	a.priorEntry, a.entry = a.entry, nil
	fresh, readErr := a.resolveUpstream(ctx, target)
	if readErr != nil {
		return readErr
	}
	if fresh == first {
		return err
	}
	return a.dialSOCKS(ctx, fresh, target)
}
