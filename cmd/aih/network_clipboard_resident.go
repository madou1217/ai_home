package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"sync"

	ec "github.com/madou1217/ai_home/internal/runtime/clipboarde2eeclient"
	rt "github.com/madou1217/ai_home/internal/runtime/clipboarde2eeruntime"
)

type lockedLineWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lockedLineWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

func emitClipboardBridgeEvents(output io.Writer, role string) func(ec.BridgeEvent) {
	return func(ev ec.BridgeEvent) {
		line, err := json.Marshal(struct {
			Event     string `json:"event"`
			Role      string `json:"role"`
			Milestone string `json:"milestone,omitempty"`
			ec.BridgeEvent
		}{Event: "clipboard_e2ee_bridge", Role: role, Milestone: ev.Event, BridgeEvent: ev})
		if err != nil {
			return
		}
		line = append(line, '\n')
		_, _ = output.Write(line)
	}
}

// runClipboardResident owns and joins a status monitor and the selected
// foreground role. No secret-bearing console output passes through it.
func runClipboardResident(ctx context.Context, output io.Writer, certs *rt.Certificates, role string, work func(context.Context) error) error {
	life, cancel := context.WithCancel(ctx)
	defer cancel()
	monitor := make(chan error, 1)
	go func() {
		reloadCh := rt.NotifyRootReloadSignal(life)
		monitor <- certs.MonitorWithReload(life, rt.CertificateMonitorInterval, reloadCh, func(st rt.CertificateStatus) error {
			line, e := json.Marshal(struct {
				Event string `json:"event"`
				Role  string `json:"role"`
				rt.CertificateStatus
			}{"clipboard_e2ee_certificate", role, st})
			if e != nil {
				return e
			}
			line = append(line, '\n')
			n, e := output.Write(line)
			if e != nil {
				return e
			}
			if n != len(line) {
				return io.ErrShortWrite
			}
			// Relay must remain available for atomic leaf repair. Device roles
			// stop on invalid local credentials; operators inspect durable state.
			if role != "relay" && st.State == "invalid" {
				return rt.ErrCertificate
			}
			return nil
		})
	}()
	done := make(chan error, 1)
	go func() { done <- work(life) }()
	var primary, secondary error
	select {
	case primary = <-done:
		cancel()
		secondary = <-monitor
	case primary = <-monitor:
		cancel()
		secondary = <-done
	}
	if secondary == context.Canceled {
		secondary = nil
	}
	if ctx.Err() != nil {
		if primary == ctx.Err() {
			primary = nil
		}
		if secondary == ctx.Err() {
			secondary = nil
		}
		return errors.Join(primary, secondary)
	}
	if primary == nil {
		primary = errors.New("clipboard_e2ee_resident_stopped")
	}
	return errors.Join(primary, secondary)
}
