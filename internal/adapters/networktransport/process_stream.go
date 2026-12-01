package networktransport

import (
	"context"
	"net"
	"os/exec"
	"sync"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/processpipe"
)

type streamAddress string

func (a streamAddress) Network() string { return "tailscale-stream" }
func (a streamAddress) String() string  { return string(a) }

type processStream struct {
	in, out processpipe.Parent
	cmd     *exec.Cmd
	remote  string
	once    sync.Once
}

func startStream(ctx context.Context, binary, remote string, args ...string) (net.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	in, childIn, e := processpipe.New(false)
	if e != nil {
		return nil, e
	}
	out, childOut, e := processpipe.New(true)
	if e != nil {
		childIn.Close()
		in.Close()
		return nil, e
	}
	cmd := exec.Command(binary, args...)
	cmd.Stdin = childIn
	cmd.Stdout = childOut
	e = cmd.Start()
	childIn.Close()
	childOut.Close()
	if e != nil {
		in.Close()
		out.Close()
		return nil, e
	}
	s := &processStream{in: in, out: out, cmd: cmd, remote: remote}
	// Preserve buffered stdout until the caller reads EOF or closes the stream.
	go func() { _ = cmd.Wait(); _ = s.in.Close() }()
	if e = ctx.Err(); e != nil {
		s.Close()
		return nil, e
	}
	return s, nil
}
func (s *processStream) Read(b []byte) (int, error)  { return s.out.Read(b) }
func (s *processStream) Write(b []byte) (int, error) { return s.in.Write(b) }
func (s *processStream) Close() error {
	s.once.Do(func() { _ = s.in.Close(); _ = s.out.Close(); _ = s.cmd.Process.Kill() })
	return nil
}
func (s *processStream) LocalAddr() net.Addr  { return streamAddress("local-daemon") }
func (s *processStream) RemoteAddr() net.Addr { return streamAddress(s.remote) }
func (s *processStream) SetDeadline(t time.Time) error {
	if e := s.SetReadDeadline(t); e != nil {
		return e
	}
	return s.SetWriteDeadline(t)
}
func (s *processStream) SetReadDeadline(t time.Time) error  { return s.out.SetReadDeadline(t) }
func (s *processStream) SetWriteDeadline(t time.Time) error { return s.in.SetWriteDeadline(t) }

var _ net.Conn = (*processStream)(nil)
