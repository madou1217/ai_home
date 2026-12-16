package proxyserve

import (
	"context"
	"errors"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/managementproxy"
	"github.com/madou1217/ai_home/internal/runtime/proxycontrol"
	"github.com/madou1217/ai_home/internal/runtime/proxyregion"
)

// The server's own listener is managed through the same resident protocol as
// the CLI. Do not put credentials or a management key in the published file.
func (l *inProcessLease) control(view View) proxycontrol.Server {
	status := func() proxycontrol.Status {
		l.mu.Lock()
		name, id := l.name, l.id
		l.mu.Unlock()
		country, city := proxyregion.ParseNodeLabel(name)
		return proxycontrol.Status{
			Running: true, PID: view.PID, Selector: view.Selector,
			HTTPURL: view.HTTPURL, SOCKS5URL: view.SOCKS5URL,
			LeaseName: name, Region: proxyregion.RegionLabel(country, city),
			LeaseActive: id != "", InPlace: l.anonymous,
			UpdatedAtMs: time.Now().UnixMilli(), LastRenewAtMs: l.renewed.Load(),
		}
	}
	return proxycontrol.Server{Status: status, Renew: func(ctx context.Context) (proxycontrol.Status, error) {
		err := l.renew(ctx, true)
		return status(), err
	}}
}

func (l *inProcessLease) renew(ctx context.Context, manual bool) error {
	if manual {
		l.touch()
	}
	id := l.leaseID()
	if id != "" {
		err := l.client.Renew(ctx, id)
		if err == nil {
			l.renewed.Store(time.Now().UnixMilli())
			return nil
		}
		if !l.anonymous || !errors.Is(err, managementproxy.ErrLeaseLost) {
			return err
		}
		l.invalidate(id)
	}
	if !manual {
		return nil
	}
	return l.ensureActive(ctx)
}

func (l *inProcessLease) invalidate(id string) {
	l.ensureMu.Lock()
	defer l.ensureMu.Unlock()
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.id == id {
		l.id = ""
	}
}
