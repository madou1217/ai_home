//go:build linux

package clipboardio

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"sync/atomic"

	"github.com/jezek/xgb"
	"github.com/jezek/xgb/xfixes"
	"github.com/jezek/xgb/xproto"
	"github.com/madou1217/ai_home/application/clipboard"
)

type x11Capture struct {
	conn     *xgb.Conn
	revision atomic.Uint64
	seen     uint64
	done     chan struct{}
}

func openX11Capture() (*x11Capture, error) {
	if !hasCommand("xclip") && !hasCommand("wl-paste") {
		return nil, errors.New("X11 clipboard capture requires xclip or wl-paste")
	}
	conn, err := xgb.NewConn()
	if err != nil {
		return nil, err
	}
	if err = subscribeClipboard(conn); err != nil {
		conn.Close()
		return nil, err
	}
	x := &x11Capture{conn: conn, done: make(chan struct{})}
	x.revision.Store(1) // Capture the current owner as well as future changes.
	go func() {
		defer close(x.done)
		for {
			event, xerr := conn.WaitForEvent()
			if event == nil {
				return
			}
			if xerr == nil {
				if _, ok := event.(xfixes.SelectionNotifyEvent); ok {
					x.revision.Add(1)
				}
			}
		}
	}()
	return x, nil
}

func subscribeClipboard(c *xgb.Conn) error {
	if err := xfixes.Init(c); err != nil {
		return err
	}
	if _, err := xfixes.QueryVersion(c, 1, 0).Reply(); err != nil {
		return err
	}
	atom, err := xproto.InternAtom(c, false, 9, "CLIPBOARD").Reply()
	if err != nil {
		return err
	}
	root := xproto.Setup(c).DefaultScreen(c).Root
	return xfixes.SelectSelectionInputChecked(c, root, atom.Atom, xfixes.SelectionEventMaskSetSelectionOwner|xfixes.SelectionEventMaskSelectionWindowDestroy|xfixes.SelectionEventMaskSelectionClientClose).Check()
}

func (x *x11Capture) ReadChange(ctx context.Context) (Snapshot, bool, error) {
	select {
	case <-x.done:
		return Snapshot{}, false, errors.New("X11 clipboard notification connection closed")
	default:
	}
	revision := x.revision.Load()
	if x.seen == revision {
		return Snapshot{}, false, nil
	}
	// Some Wayland desktops expose notifications through XWayland but ship
	// only wl-clipboard. Keep the existing read backend available there.
	var cmd string
	var formats []string
	xclip, err := exec.LookPath("xclip")
	if err == nil {
		cmd = xclip
		formats = []string{"-selection", "clipboard", "-o", "-t", "TARGETS"}
	} else {
		cmd = "wl-paste"
		formats = []string{"--list-types"}
	}
	raw, listed, err := runLinuxRead(ctx, cmd, formats, clipboard.MaxTextBytes)
	if err != nil && !errors.Is(err, clipboard.ErrItemTooLarge) {
		return Snapshot{}, false, err
	}
	types := rankedLinuxTypes(strings.Fields(string(raw)))
	if !listed {
		// Older selection owners can serve data but omit the ICCCM TARGETS
		// request. Probe their representations only on an ownership change.
		types = linuxClipboardTypes
	}
	var item Snapshot
	for _, t := range types {
		args := []string{"--no-newline", "--type", t}
		if xclip != "" {
			args = []string{"-selection", "clipboard", "-o", "-t", t}
		}
		data, ok, err := runLinuxRead(ctx, cmd, args, linuxDataLimit(t))
		if err != nil && !errors.Is(err, clipboard.ErrItemTooLarge) {
			return Snapshot{}, false, err
		}
		if ok {
			item = linuxSnapshot(t, data)
			if item.Kind != "" {
				break
			}
		}
	}
	if revision != x.revision.Load() {
		return Snapshot{}, false, nil
	}
	x.seen = revision
	return item, true, nil
}

func (x *x11Capture) Close() { x.conn.Close(); <-x.done }
