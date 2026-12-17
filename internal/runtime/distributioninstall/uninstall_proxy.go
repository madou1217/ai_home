package distributioninstall

import (
	"context"
	"errors"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/appsessions"
	"github.com/madou1217/ai_home/internal/runtime/proxycontrol"
	"github.com/madou1217/ai_home/internal/runtime/serveridentity"
)

func (p *removalPlan) proxyIdle(ctx context.Context, name string) error {
	if busy, err := appsessions.New(p.Home).HasProxyConsumers(ctx); err != nil || busy {
		return errors.New("仍有代理应用或无法核实其状态，请核对应用看台后再卸载")
	}
	if !p.managedProxy.Loaded {
		return nil
	}
	if p.managedProxy.PID <= 0 {
		return errors.New("无法确认已加载代理的进程身份，请先正常停止代理")
	}
	client, err := proxycontrol.Load(p.Home)
	if err != nil {
		return errors.New("代理控制状态不可用，请先正常停止代理")
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	return client.CheckIdle(ctx, func(pid int) bool { return p.managedProxy.OwnsProcess(ctx, pid) }, name)
}

func (p *removalPlan) checkProxyHold(ctx context.Context) error {
	if p.managedProxy.Loaded {
		info, ok := serveridentity.Reservation(p.Home, p.proxyProof)
		if !ok || time.Since(info.ModTime()) > serveridentity.ReservationTTL-3*time.Second {
			return errors.New("代理保护已过期，请重新预览")
		}
	}
	return p.proxyIdle(ctx, p.proxyProof)
}
