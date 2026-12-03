package clipboarde2eeruntime

import (
	"context"
	"errors"
	"fmt"

	app "github.com/madou1217/ai_home/application/clipboarde2ee"
	"github.com/madou1217/ai_home/core/network"
	ec "github.com/madou1217/ai_home/internal/runtime/clipboarde2eeclient"
	nf "github.com/madou1217/ai_home/internal/runtime/networkfabric"
)

var ErrDeviceWatchStopped = errors.New("clipboard_e2ee_device_watch_stopped")

type DeviceWatchStore interface {
	DeviceStore
	ec.OutboxStore
}

// RunDeviceWatch explicitly combines the durable outbox and independent
// inbox for one registered issuer under one device identity owner. A
// terminal error in either worker cancels and joins both. No implicit
// restart, cursor skip, queue reset, clipboard capture or legacy fallback.
func RunDeviceWatch(ctx context.Context, m *nf.Manager, s DeviceWatchStore, c *ec.Client) error {
	if m == nil || s == nil || c == nil || !c.OwnedBy(m) || !c.UsesRegisteredPaths() {
		return network.ErrPath
	}
	codec, e := app.New(m.NodeID(), s)
	if e != nil {
		return e
	}
	receiver, e := app.NewReceiver(c, s, codec)
	if e != nil {
		return e
	}
	sender, e := ec.NewSender(c, s)
	if e != nil {
		return e
	}
	pulls, e := ec.NewPullSupervisor(m.NodeID())
	if e != nil {
		return e
	}
	life, cancel := context.WithCancel(ctx)
	defer cancel()
	if e = pulls.Start(life, receiver, ec.DefaultPullPolicy()); e != nil {
		return e
	}
	sendDone := make(chan error, 1)
	pullDone := make(chan error, 1)
	go func() { sendDone <- sender.Run(life) }()
	go func() {
		status, e := pulls.Wait(life, receiver.Issuer())
		if e == nil {
			if status.State == ec.PullBlocked {
				e = fmt.Errorf("%w: %s", ErrDeviceWatchStopped, status.Reason)
			} else if life.Err() != nil {
				e = life.Err()
			} else {
				e = ErrDeviceWatchStopped
			}
		}
		pullDone <- e
	}()
	// Preserve the first terminal cause. A dependency returning Canceled
	// unexpectedly is not the same thing as an operator requesting shutdown.
	var primary, secondary error
	select {
	case primary = <-sendDone:
		cancel()
		secondary = <-pullDone
	case primary = <-pullDone:
		cancel()
		secondary = <-sendDone
	}
	closeErr := pulls.Close(context.Background())
	if ctx.Err() != nil && (primary == nil || primary == ctx.Err() || primary == context.Canceled) {
		if secondary != nil && secondary != ctx.Err() && secondary != context.Canceled {
			return errors.Join(secondary, closeErr)
		}
		if closeErr != nil {
			return closeErr
		}
		return ctx.Err()
	}
	if primary == nil {
		primary = ErrDeviceWatchStopped
	}
	if secondary == context.Canceled {
		secondary = nil
	}
	return errors.Join(ErrDeviceWatchStopped, primary, secondary, closeErr)
}
