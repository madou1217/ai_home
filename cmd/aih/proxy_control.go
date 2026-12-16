package main

import (
	"context"
	"errors"
	"os"
	"sync"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/appsessions"
	"github.com/madou1217/ai_home/internal/runtime/proxycontrol"
)

type proxyControlAction struct {
	kind  string
	reply chan proxyControlResult
}

type proxyControlResult struct {
	status proxycontrol.Status
	err    error
}

// proxyControlHub relays dashboard/WebUI commands into the serve loop.
type proxyControlHub struct {
	commands chan proxyControlAction
	inPlace  bool

	mu     sync.RWMutex
	status proxycontrol.Status
}

func newProxyControlHub(inPlace bool) *proxyControlHub {
	return &proxyControlHub{
		commands: make(chan proxyControlAction, 4),
		inPlace:  inPlace,
		status: proxycontrol.Status{
			Running:     true,
			PID:         os.Getpid(),
			InPlace:     inPlace,
			UpdatedAtMs: time.Now().UnixMilli(),
		},
	}
}

func (hub *proxyControlHub) setStatus(status proxycontrol.Status) {
	if hub == nil {
		return
	}
	status.PID = os.Getpid()
	status.Running = true
	status.InPlace = hub.inPlace
	status.UpdatedAtMs = time.Now().UnixMilli()
	hub.mu.Lock()
	hub.status = status
	hub.mu.Unlock()
}

func (hub *proxyControlHub) snapshot() proxycontrol.Status {
	if hub == nil {
		return proxycontrol.Status{}
	}
	hub.mu.RLock()
	defer hub.mu.RUnlock()
	status := hub.status
	status.InPlace = hub.inPlace
	return status
}

func (hub *proxyControlHub) request(ctx context.Context, kind string) (proxycontrol.Status, error) {
	if hub == nil {
		return proxycontrol.Status{}, errors.New("代理控制未启用")
	}
	reply := make(chan proxyControlResult, 1)
	select {
	case hub.commands <- proxyControlAction{kind: kind, reply: reply}:
	case <-ctx.Done():
		return hub.snapshot(), ctx.Err()
	case <-time.After(5 * time.Second):
		return hub.snapshot(), errors.New("代理控制通道繁忙")
	}
	select {
	case result := <-reply:
		return result.status, result.err
	case <-ctx.Done():
		return hub.snapshot(), ctx.Err()
	case <-time.After(30 * time.Second):
		return hub.snapshot(), errors.New("代理操作超时")
	}
}

func proxyInPlaceAvailable(options proxyServeOptions) bool {
	// Authenticated client URLs embed the lease token; swapping it would leave
	// existing clients presenting the old one. TUN owns its own upstream.
	return options.anonymous && !options.tun
}

// The child can outlive a CLI or a server restart. Check only registered
// processes; never enumerate the host on a timer. Give the initial launch,
// and a fast relaunch after window close, time to register in the ledger.
func watchAppConsumers(ctx context.Context, home string, stop context.CancelFunc) {
	store := appsessions.New(home)
	ticker := time.NewTicker(4 * time.Second)
	defer ticker.Stop()
	deadline := time.Now().Add(2 * time.Minute)
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			rows, err := store.Snapshot(ctx)
			if err != nil {
				continue
			}
			for _, row := range rows {
				if row.ProxyPID != os.Getpid() {
					continue
				}
				if !row.ActiveNow() {
					if until := time.UnixMilli(row.ExitedAtMs).Add(10 * time.Second); until.Before(deadline) {
						deadline = until
					}
					continue
				}
				deadline = now.Add(10 * time.Second)
				break
			}
			if now.After(deadline) {
				stop()
				return
			}
		}
	}
}
