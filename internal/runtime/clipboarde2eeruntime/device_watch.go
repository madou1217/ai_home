package clipboarde2eeruntime

import (
	"context"
	"errors"
	"fmt"
	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
	ui "github.com/madou1217/ai_home/internal/transport/http/clipboardlocalui"
	"time"
	"unicode/utf8"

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

// BridgeOptions enables optional OS clipboard auto-capture and/or auto-paste
// on a device watch owner. Both flags default to false (disabled).
type BridgeOptions struct {
	AutoCapture  bool
	AutoPaste    bool
	Recipients   []network.NodeID
	PollInterval time.Duration
	MaxTextBytes int
	OnEvent      func(ec.BridgeEvent)
}

func (o *BridgeOptions) enabled() bool {
	return o != nil && (o.AutoCapture || o.AutoPaste)
}

// RunDeviceWatch explicitly combines the durable outbox and independent
// inbox for one registered issuer under one device identity owner. A
// terminal error in either worker cancels and joins both. No implicit
// restart, cursor skip, queue reset, clipboard capture or legacy fallback.
func RunDeviceWatch(ctx context.Context, m *nf.Manager, s DeviceWatchStore, c *ec.Client) error {
	return runDeviceWatch(ctx, m, s, c, nil, nil)
}

// RunDeviceWatchWithBridge runs RunDeviceWatch with an explicit opt-in OS
// clipboard bridge joined under the same lifecycle owner.
func RunDeviceWatchWithBridge(ctx context.Context, m *nf.Manager, s DeviceWatchStore, c *ec.Client, bridge *BridgeOptions) error {
	return runDeviceWatch(ctx, m, s, c, nil, bridge)
}

type OnlineDeviceStore interface {
	DeviceWatchStore
	ClipboardOutboxStatus(context.Context, network.NodeID, string) (wire.OutboxStatus, error)
	ListClipboardOutboxByMessageID(context.Context, network.NodeID, string) (wire.OutboxPage, error)
	ClipboardIssuerCapacity(context.Context, network.NodeID) (wire.IssuerCapacitySnapshot, error)
}

// RunDeviceConsoleWatch keeps UI, sender and pull scheduler in one owner.
// It does not deliver the capability via any headless log or file.
func RunDeviceConsoleWatch(ctx context.Context, m *nf.Manager, s OnlineDeviceStore, c *ec.Client, show func(ui.Access) error) error {
	return RunDeviceConsoleWatchWithBridge(ctx, m, s, c, show, nil)
}

// RunDeviceConsoleWatchWithBridge runs RunDeviceConsoleWatch with an explicit
// opt-in OS clipboard bridge joined under the same lifecycle owner.
func RunDeviceConsoleWatchWithBridge(ctx context.Context, m *nf.Manager, s OnlineDeviceStore, c *ec.Client, show func(ui.Access) error, bridge *BridgeOptions) error {
	if show == nil {
		return wire.ErrEnvelope
	}
	return runDeviceWatch(ctx, m, s, c, func(life context.Context, recv *app.Receiver, codec *app.Codec, sender *ec.Sender) (*ui.Console, error) {
		console, access, e := ui.OpenOnline(life, recv, ui.OnlineActions{
			Enqueue: func(x context.Context, peer network.NodeID, id string, p []byte) (wire.OutboxStatus, error) {
				if len(p) == 0 || len(p) > wire.MaxPlaintext || !utf8.Valid(p) || peer == recv.Local() || peer == recv.Issuer() {
					return wire.OutboxStatus{}, wire.ErrEnvelope
				}
				var envelope wire.Envelope
				var e error
				if id == "" {
					envelope, e = codec.Seal(x, peer, p, time.Hour)
				} else {
					envelope, e = codec.SealWithMessageID(x, peer, id, p, time.Hour)
				}
				if e != nil {
					return wire.OutboxStatus{}, e
				}
				return sender.Enqueue(x, envelope)
			},
			Status: func(x context.Context, id string) (wire.OutboxStatus, error) {
				return s.ClipboardOutboxStatus(x, c.Issuer(), id)
			},
			List: func(x context.Context, before string) (wire.OutboxPage, error) {
				return s.ListClipboardOutboxByMessageID(x, c.Issuer(), before)
			},
			Capacity: func(x context.Context) (wire.IssuerCapacitySnapshot, error) {
				return s.ClipboardIssuerCapacity(x, c.Issuer())
			},
		})
		if e != nil {
			return nil, e
		}
		if e = show(access); e != nil {
			return nil, errors.Join(e, console.Close(context.Background()))
		}
		return console, nil
	}, bridge)
}

type openWatchConsole func(context.Context, *app.Receiver, *app.Codec, *ec.Sender) (*ui.Console, error)

func runDeviceWatch(ctx context.Context, m *nf.Manager, s DeviceWatchStore, c *ec.Client, openConsole openWatchConsole, bridgeOpts *BridgeOptions) error {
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
	var bridge *ec.OSBridge
	if bridgeOpts.enabled() {
		bridge, e = ec.NewOSBridge(ec.BridgeConfig{
			Sender:       sender,
			Codec:        codec,
			Receiver:     receiver,
			Recipients:   bridgeOpts.Recipients,
			AutoCapture:  bridgeOpts.AutoCapture,
			AutoPaste:    bridgeOpts.AutoPaste,
			PollInterval: bridgeOpts.PollInterval,
			MaxTextBytes: bridgeOpts.MaxTextBytes,
			OnEvent:      bridgeOpts.OnEvent,
		})
		if e != nil {
			return e
		}
	}
	pulls, e := ec.NewPullSupervisor(m.NodeID())
	if e != nil {
		return e
	}
	life, cancel := context.WithCancel(ctx)
	defer cancel()
	var console *ui.Console
	if openConsole != nil {
		console, e = openConsole(life, receiver, codec, sender)
		if e != nil {
			return e
		}
	}
	if e = pulls.Start(life, receiver, ec.DefaultPullPolicy()); e != nil {
		if console != nil {
			e = errors.Join(e, console.Close(context.Background()))
		}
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
	var consoleDone chan error
	if console != nil {
		consoleDone = make(chan error, 1)
		go func() { consoleDone <- console.Wait(life) }()
	}
	var bridgeDone chan error
	if bridge != nil {
		bridgeDone = make(chan error, 1)
		go func() { bridgeDone <- bridge.Run(life) }()
	}
	// Join every started component before the caller may release the owner.
	var primary error
	select {
	case primary = <-sendDone:
		sendDone = nil
	case primary = <-pullDone:
		pullDone = nil
	case primary = <-consoleDone:
		consoleDone = nil
	case primary = <-bridgeDone:
		bridgeDone = nil
	}
	if primary == nil && ctx.Err() == nil {
		primary = ErrDeviceWatchStopped
	}
	cancel()
	var failures []error
	add := func(e error) {
		if e != nil && e != context.Canceled && e != ctx.Err() {
			failures = append(failures, e)
		}
	}
	add(primary)
	if sendDone != nil {
		add(<-sendDone)
	}
	if pullDone != nil {
		add(<-pullDone)
	}
	if consoleDone != nil {
		add(<-consoleDone)
	}
	if bridgeDone != nil {
		add(<-bridgeDone)
	}
	add(pulls.Close(context.Background()))
	// Wait may observe cancellation instead of a concurrent terminal failure.
	if st, ok := pulls.Status(receiver.Issuer()); ok && st.State == ec.PullBlocked {
		add(fmt.Errorf("%w: %s", ErrDeviceWatchStopped, st.Reason))
	}
	if console != nil {
		add(console.Close(context.Background()))
	}
	if len(failures) > 0 {
		return errors.Join(append([]error{ErrDeviceWatchStopped}, failures...)...)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return ErrDeviceWatchStopped
}
