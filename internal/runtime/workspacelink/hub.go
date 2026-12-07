package workspacelink

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"
)

var (
	errRetiredController = errors.New("workspace SSH link: reject-retired-controller")
	errControllerLimit   = errors.New("workspace SSH link: reject-controller-limit")
)

// Reverse is one authenticated SSH connection, including its own atomic
// loopback allocation and its direct-streamlocal control channel.
type Reverse interface {
	DialStreamLocal(context.Context, string) (net.Conn, error)
	BoundRemoteAddress() string
	Done() <-chan struct{}
	Close() error
}

type Hub struct {
	ManagementKey string
	Address       string
	Socket        string
	Verify        VerifyHub
	Open          func(context.Context, int) (Reverse, error)
	Log           func(string)
}

func (h Hub) Run(ctx context.Context) error {
	if !ControlPath(h.Socket) {
		return errors.New("use the private control socket printed by workspace connect --ssh-link")
	}
	owner := rand.Text()
	delay := time.Second
	for seq := uint64(1); ctx.Err() == nil; seq++ {
		connected, err := h.attempt(ctx, owner, seq)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, errRetiredController) || errors.Is(err, errControllerLimit) {
			return err
		}
		if connected {
			delay = time.Second
		}
		h.Log(fmt.Sprintf("generation=%d disconnected: %v; retry in %s", seq, err, delay))
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
		delay = min(2*delay, 20*time.Second)
	}
	return ctx.Err()
}

func (h Hub) attempt(ctx context.Context, owner string, seq uint64) (bool, error) {
	admit, end := context.WithTimeout(ctx, admissionTimeout)
	defer end()
	hc := HTTPClient(h.Address, func(ctx context.Context) (net.Conn, error) { return dialLoopback(ctx, h.Address) })
	server, err := h.Verify(admit, hc, "", "")
	hc.CloseIdleConnections()
	if err != nil {
		return false, err
	}
	cert, err := certificate(hubName)
	if err != nil {
		return false, err
	}
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		return false, err
	}
	defer ln.Close()
	tunnel, err := h.Open(admit, ln.Addr().(*net.TCPAddr).Port)
	if err != nil {
		return false, err
	}
	defer tunnel.Close()
	ctrl, err := tunnel.DialStreamLocal(admit, h.Socket)
	if err != nil {
		return false, fmt.Errorf("open private connector socket: %w", err)
	}
	defer ctrl.Close()
	stopAdmission := context.AfterFunc(admit, func() { _ = ctrl.Close() })
	defer stopAdmission()
	offer := frame{Kind: "offer-v1", Owner: owner, Generation: seq, Address: tunnel.BoundRemoteAddress(), Server: server, Cert: cert.Certificate[0]}
	if err = writeFrame(ctrl, offer); err != nil {
		return false, err
	}
	reply, err := expect(ctrl, "authority-v1")
	if err != nil {
		return false, err
	}
	cfg, err := peerTLS(cert, reply.Cert, authorityName)
	if err != nil {
		return false, err
	}
	dataCtx, stopData := context.WithCancel(ctx)
	var data sync.WaitGroup
	data.Add(1)
	go func() { defer data.Done(); h.serveData(dataCtx, ln, cfg) }()
	defer func() { stopData(); _ = ln.Close(); data.Wait() }()
	ready, err := expect(ctrl, "ready")
	if err != nil {
		return false, err
	}
	if ready.Server != server {
		return false, errors.New("workspace Hub identity changed during admission")
	}
	if !stopAdmission() {
		return false, admit.Err()
	}
	end()
	h.Log(fmt.Sprintf("generation=%d ready hub=%q remote=%s", seq, server, offer.Address))
	tick := time.NewTicker(heartbeat)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return true, ctx.Err()
		case <-tunnel.Done():
			return true, errors.New("SSH connection closed")
		case <-tick.C:
			// SSH channels do not provide transport deadlines. Closing only this
			// control channel bounds a silent half-open connection.
			check, done := context.WithTimeout(ctx, idleTimeout-heartbeat)
			stop := context.AfterFunc(check, func() { _ = ctrl.Close() })
			err = writeFrame(ctrl, frame{Kind: "ping"})
			if err == nil {
				_, err = expect(ctrl, "pong")
			}
			stop()
			done()
			if err != nil {
				return true, err
			}
		}
	}
}

func (h Hub) serveData(ctx context.Context, ln net.Listener, cfg *tls.Config) {
	var sessions sync.WaitGroup
	defer sessions.Wait()
	slots := make(chan struct{}, 128)
	for {
		raw, err := ln.Accept()
		if err != nil {
			return
		}
		select {
		case slots <- struct{}{}:
		default:
			_ = raw.Close()
			continue
		}
		sessions.Add(1)
		go func() {
			defer sessions.Done()
			defer func() { <-slots }()
			defer raw.Close()
			stop := context.AfterFunc(ctx, func() { _ = raw.Close() })
			defer stop()
			peer := tls.Server(raw, cfg)
			setup, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			if err := peer.HandshakeContext(setup); err != nil {
				return
			}
			if err := authenticateProfile(setup, peer, h.ManagementKey, true); err != nil {
				return
			}
			dest, err := dialLoopback(setup, h.Address)
			if err != nil {
				return
			}
			defer dest.Close()
			drop := context.AfterFunc(ctx, func() { _ = dest.Close() })
			defer drop()
			cancel()
			relay(peer, dest)
		}()
	}
}
