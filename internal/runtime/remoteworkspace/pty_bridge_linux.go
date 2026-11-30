//go:build linux

package remoteworkspace

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/madou1217/ai_home/internal/contracts/workspaceexec"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
	"golang.org/x/term"
)

type bridgePTYInput struct {
	Data []byte `json:"data,omitempty"`
	Rows uint16 `json:"rows,omitempty"`
	Cols uint16 `json:"cols,omitempty"`
}
type bridgePTYOutput struct {
	Ready    bool   `json:"ready,omitempty"`
	Data     []byte `json:"data,omitempty"`
	Dropped  bool   `json:"dropped,omitempty"`
	Done     bool   `json:"done,omitempty"`
	ExitCode int    `json:"exitCode,omitempty"`
	Error    string `json:"error,omitempty"`
}

func validBridgePTYSize(rows, cols uint16) bool {
	return rows >= 1 && rows <= 200 && cols >= 2 && cols <= 500
}
func readPTYFrame(reader *bufio.Reader, limit int, dst any) error {
	raw, err := reader.ReadSlice('\n')
	if err != nil {
		return err
	}
	if len(raw) > limit {
		return errors.New("PTY frame exceeds limit")
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err = d.Decode(dst); err != nil {
		return err
	}
	if d.Decode(new(any)) != io.EOF {
		return errors.New("invalid trailing PTY frame")
	}
	return nil
}
func (b *NativeCommandBridge) servePTY(parent context.Context, c *net.UnixConn, reader *bufio.Reader, req bridgeRequest) {
	b.run.Add(1)
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	send := func(f bridgePTYOutput) error {
		_ = c.SetWriteDeadline(time.Now().Add(5 * time.Second))
		return json.NewEncoder(c).Encode(f)
	}
	fail := func(reason string) { _ = send(bridgePTYOutput{Done: true, ExitCode: 1, Error: reason}) }
	ticket, ok := b.consumeTicket(req.Ticket)
	if !ok || !ticket.persistent || b.pty == nil || !validBridgePTYSize(req.Rows, req.Cols) {
		fail("invalid isolated PTY ticket or size")
		return
	}
	// Begin watching the connection before waiting for human approval.
	// The client sends no input until the ready frame; a bounded queue
	// also prevents a malformed client from flooding the bridge.
	inputs := make(chan bridgePTYInput, 8)
	go func() {
		defer cancel()
		for {
			var f bridgePTYInput
			if readPTYFrame(reader, 16*1024, &f) != nil {
				return
			}
			if len(f.Data) > 0 {
				if len(f.Data) > p.PTYInputLimit || f.Rows != 0 || f.Cols != 0 {
					return
				}
			} else if !validBridgePTYSize(f.Rows, f.Cols) {
				return
			}
			select {
			case inputs <- f:
			case <-ctx.Done():
				return
			default:
				return
			}
		}
	}()
	terminal, err := b.pty.OpenTerminal(ctx, workspaceexec.TerminalSpec{Command: "sh", Args: []string{"-c", ticket.command}, Cwd: ticket.cwd}, workspaceexec.PTYSize{Rows: req.Rows, Cols: req.Cols}, int(bridgeStreamLifetime.Milliseconds()))
	if err != nil {
		fail("Mac isolated PTY launch rejected or unresolved (" + p.ErrorCode(err) + ")")
		return
	}
	released := false
	release := func() error {
		cleanup, stop := context.WithTimeout(context.Background(), 15*time.Second)
		defer stop()
		return terminal.Close(cleanup)
	}
	defer func() {
		if !released {
			_ = release()
		}
	}()
	if err = send(bridgePTYOutput{Ready: true}); err != nil {
		return
	}
	inputErr := make(chan error, 1)
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case f := <-inputs:
				var e error
				if len(f.Data) > 0 {
					e = terminal.Write(ctx, f.Data)
				} else {
					e = terminal.Resize(ctx, workspaceexec.PTYSize{Rows: f.Rows, Cols: f.Cols})
				}
				if e != nil {
					inputErr <- e
					cancel()
					return
				}
			}
		}
	}()
	total := 0
	for ctx.Err() == nil {
		out, e := terminal.Read(ctx, time.Second)
		if e != nil {
			err = e
			break
		}
		total += len(out.Data)
		if total > bridgeStreamLimit {
			fail("isolated PTY output limit exceeded")
			return
		}
		if out.Incomplete || out.Dropped {
			// A partial interactive stream cannot safely continue because
			// terminal state and previous input effects may be unknown.
			fail("isolated PTY output lost or incomplete")
			return
		}
		if ctx.Err() != nil {
			break
		}
		if len(out.Data) > 0 {
			if err = send(bridgePTYOutput{Data: out.Data}); err != nil {
				return
			}
		}
		if out.Exited {
			cancel()
			if err = release(); err != nil {
				fail("isolated PTY termination or ownership release unconfirmed")
				return
			}
			released = true
			_ = send(bridgePTYOutput{Done: true, ExitCode: out.ExitCode})
			return
		}
	}
	select {
	case <-inputErr:
		fail("isolated PTY input acknowledgement uncertain")
	default:
		fail("isolated PTY interrupted or unavailable")
	}
}
func localPTYSize(in *os.File) (uint16, uint16) {
	if cols, rows, err := term.GetSize(int(in.Fd())); err == nil && rows >= 1 && rows <= 200 && cols >= 2 && cols <= 500 {
		return uint16(rows), uint16(cols)
	}
	return 24, 80
}

// RunBridgedPTY binds the provider's new persistent task to a Mac terminal.
// The existing provider task manager can read output, send bytes or kill the
// helper. A reused native terminal ID is deliberately not remapped.
func RunBridgedPTY(parent context.Context, socket, ticket string, in, out, stderr *os.File) int {
	u, err := uuid.Parse(ticket)
	if err != nil || u == uuid.Nil || u.String() != ticket {
		return 1
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", socket)
	if err != nil {
		fmt.Fprintln(stderr, "isolated PTY bridge unavailable")
		return 1
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	rows, cols := localPTYSize(in)
	if err = json.NewEncoder(conn).Encode(bridgeRequest{Action: "pty", Ticket: ticket, Rows: rows, Cols: cols}); err != nil {
		return 1
	}
	reader := bufio.NewReaderSize(conn, bridgeFrameLimit+1)
	var mu sync.Mutex
	send := func(f bridgePTYInput) error {
		mu.Lock()
		defer mu.Unlock()
		_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
		return json.NewEncoder(conn).Encode(f)
	}
	ready := false
	total := 0
	for {
		var frame bridgePTYOutput
		if err = readPTYFrame(reader, bridgeFrameLimit, &frame); err != nil {
			fmt.Fprintln(stderr, "isolated PTY ended without confirmed exit")
			return 1
		}
		if frame.Ready {
			if ready || frame.Done || len(frame.Data) != 0 || frame.Error != "" {
				return 1
			}
			ready = true
			if term.IsTerminal(int(in.Fd())) {
				old, e := term.MakeRaw(int(in.Fd()))
				if e != nil {
					return 1
				}
				defer term.Restore(int(in.Fd()), old)
				wins := make(chan os.Signal, 1)
				signal.Notify(wins, syscall.SIGWINCH)
				defer signal.Stop(wins)
				go func() {
					for {
						select {
						case <-ctx.Done():
							return
						case <-wins:
							r, c := localPTYSize(in)
							if send(bridgePTYInput{Rows: r, Cols: c}) != nil {
								cancel()
								return
							}
						}
					}
				}()
			}
			go func() {
				buf := make([]byte, p.PTYInputLimit)
				for {
					n, e := in.Read(buf)
					if n > 0 && send(bridgePTYInput{Data: buf[:n]}) != nil {
						cancel()
						return
					}
					// stdin EOF alone is not a command or an interrupt.
					if e != nil {
						return
					}
				}
			}()
			continue
		}
		if !ready && !frame.Done {
			return 1
		}
		if len(frame.Data) > p.PTYChunkLimit || frame.Dropped || (!frame.Done && frame.Error != "") {
			return 1
		}
		total += len(frame.Data)
		if total > bridgeStreamLimit {
			return 1
		}
		if len(frame.Data) > 0 {
			n, e := out.Write(frame.Data)
			if e != nil || n != len(frame.Data) {
				return 1
			}
		}
		if frame.Done {
			if frame.Error != "" {
				fmt.Fprintln(stderr, frame.Error)
				return 1
			}
			if !ready || frame.ExitCode < 0 || frame.ExitCode > 255 {
				return 1
			}
			return frame.ExitCode
		}
	}
}
