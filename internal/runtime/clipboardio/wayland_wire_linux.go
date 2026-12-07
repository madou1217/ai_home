//go:build linux

package clipboardio

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"time"
)

// Only the read-only data-control protocol is used here. Requests and events
// are native-endian, four-byte aligned. Only offer.receive sends a descriptor.
type waylandWire struct {
	*net.UnixConn
	input *bufio.Reader
}

func dialWayland(ctx context.Context) (*waylandWire, error) {
	path := os.Getenv("WAYLAND_DISPLAY")
	if !filepath.IsAbs(path) {
		dir := os.Getenv("XDG_RUNTIME_DIR")
		if dir == "" {
			return nil, errors.New("missing XDG_RUNTIME_DIR")
		}
		path = filepath.Join(dir, path)
	}
	dialer := net.Dialer{Timeout: linuxCommandTimeout}
	conn, err := dialer.DialContext(ctx, "unix", path)
	if err != nil {
		return nil, err
	}
	return &waylandWire{conn.(*net.UnixConn), bufio.NewReader(conn)}, nil
}

func wlUint(v uint32) []byte { return binary.NativeEndian.AppendUint32(nil, v) }
func wlString(s string) []byte {
	buf := make([]byte, 4+((len(s)+1+3)&^3))
	binary.NativeEndian.PutUint32(buf, uint32(len(s)+1))
	copy(buf[4:], s)
	return buf
}
func wlReadString(p []byte) string {
	if len(p) < 4 {
		return ""
	}
	n := int(binary.NativeEndian.Uint32(p))
	if n < 1 || n > len(p)-4 {
		return ""
	}
	return string(p[4 : 4+n-1])
}

func (w *waylandWire) request(id uint32, op uint16, data, rights []byte) error {
	msg := append(wlUint(id), wlUint(uint32(8+len(data))<<16|uint32(op))...)
	msg = append(msg, data...)
	w.SetWriteDeadline(time.Now().Add(linuxCommandTimeout))
	n, _, err := w.WriteMsgUnix(msg, rights, nil)
	if err == nil && n != len(msg) {
		return io.ErrShortWrite
	}
	return err
}

type wlEvent struct {
	id   uint32
	op   uint16
	data []byte
}

func (w *waylandWire) event() (wlEvent, error) {
	var hdr [8]byte
	if _, err := io.ReadFull(w.input, hdr[:]); err != nil {
		return wlEvent{}, err
	}
	id := binary.NativeEndian.Uint32(hdr[:])
	h := binary.NativeEndian.Uint32(hdr[4:])
	size := int(h >> 16)
	if size < 8 || size%4 != 0 {
		return wlEvent{}, errors.New("invalid Wayland event size")
	}
	e := wlEvent{id: id, op: uint16(h), data: make([]byte, size-8)}
	_, err := io.ReadFull(w.input, e.data)
	if err == nil && id == 1 && e.op == 0 {
		return e, errors.New("Wayland display reported a protocol error")
	}
	return e, err
}

const (
	wlRegistry    = 2
	wlInitialSync = 3
	wlSeat        = 4
	wlManager     = 5
	wlDevice      = 6
)

func (w *waylandWire) subscribe() error {
	w.SetReadDeadline(time.Now().Add(linuxCommandTimeout))
	defer w.SetReadDeadline(time.Time{})
	if err := w.request(1, 1, wlUint(wlRegistry), nil); err != nil {
		return err
	} // get_registry
	if err := w.request(1, 0, wlUint(wlInitialSync), nil); err != nil {
		return err
	} // sync
	globals := map[string]uint32{}
	for {
		e, err := w.event()
		if err != nil {
			return err
		}
		if e.id == wlInitialSync {
			break
		}
		if e.id == wlRegistry && e.op == 0 && len(e.data) >= 12 {
			name := wlReadString(e.data[4:])
			if _, ok := globals[name]; !ok {
				globals[name] = binary.NativeEndian.Uint32(e.data)
			}
		}
	}
	manager := "ext_data_control_manager_v1"
	if globals[manager] == 0 {
		manager = "zwlr_data_control_manager_v1"
	}
	if globals[manager] == 0 || globals["wl_seat"] == 0 {
		return fmt.Errorf("Wayland clipboard: no data-control manager or seat: %w", ErrUnsupported)
	}
	bind := func(iface string, id uint32) error {
		args := append(wlUint(globals[iface]), wlString(iface)...)
		args = append(args, wlUint(1)...)
		args = append(args, wlUint(id)...)
		return w.request(wlRegistry, 0, args, nil)
	}
	if err := bind("wl_seat", wlSeat); err != nil {
		return err
	}
	if err := bind(manager, wlManager); err != nil {
		return err
	}
	return w.request(wlManager, 1, append(wlUint(wlDevice), wlUint(wlSeat)...), nil)
}
