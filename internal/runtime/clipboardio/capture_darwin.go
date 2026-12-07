//go:build darwin

package clipboardio

import (
	"bufio"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"io"
	"os/exec"
	"strconv"
	"time"

	"github.com/madou1217/ai_home/application/clipboard"
)

//go:embed capture_darwin.js
var captureScript string

// Only Capture.Run owns this reader. Short-lived, on-demand clipboard commands
// elsewhere do not participate in its lifetime.
func (*darwinIO) NewCaptureSession() CaptureSession { return &darwinCapture{} }

type darwinCapture struct {
	cmd       *exec.Cmd
	in        io.WriteCloser
	out       *bufio.Scanner
	nextStart time.Time
}

func (r *darwinCapture) start() error {
	cmd := exec.Command("/usr/bin/osascript", "-l", "JavaScript", "-e", captureScript,
		strconv.Itoa(clipboard.MaxTextBytes), strconv.Itoa(clipboard.MaxImageBytes), strconv.Itoa(clipboard.MaxImagePixels))
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		in.Close()
		return err
	}
	if err := cmd.Start(); err != nil {
		in.Close()
		out.Close()
		return err
	}
	r.cmd, r.in, r.out = cmd, in, bufio.NewScanner(out)
	// JSON base64 for an 8 MiB image, or escaped UTF-8 text.
	r.out.Buffer(make([]byte, 4096), clipboard.MaxRequestBytes)
	return nil
}

func (r *darwinCapture) ReadChange(ctx context.Context) (Snapshot, bool, error) {
	if r.cmd == nil {
		if time.Now().Before(r.nextStart) {
			return Snapshot{}, false, nil
		}
		if err := r.start(); err != nil {
			r.nextStart = time.Now().Add(time.Minute)
			return Snapshot{}, false, err
		}
	}
	readCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	proc := r.cmd.Process
	stop := context.AfterFunc(readCtx, func() { _ = proc.Kill() })
	defer stop()
	var result struct {
		Snapshot
		Changed bool
	}
	_, err := r.in.Write([]byte{'?'})
	if err == nil {
		if r.out.Scan() {
			err = json.Unmarshal(r.out.Bytes(), &result)
		} else if err = r.out.Err(); err == nil {
			err = errors.New("clipboard capture helper closed its output")
		}
	}
	if err != nil {
		r.Close()
		r.nextStart = time.Now().Add(time.Minute)
	}
	return result.Snapshot, result.Changed, err
}

func (r *darwinCapture) Close() {
	if r.cmd == nil {
		return
	}
	_ = r.in.Close()
	_ = r.cmd.Process.Kill()
	_ = r.cmd.Wait()
	r.cmd = nil
	r.in = nil
	r.out = nil
}
