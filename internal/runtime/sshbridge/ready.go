package sshbridge

import (
	"bytes"
	"io"
	"sync/atomic"
)

// FrameReadyMarker confirms the negotiated receiver is installed in the
// remote PTY, not just that an SSH server or a remote CLI exists.
const FrameReadyMarker = "\x1b]5379;aih-clip-ready;v=1\x07"

type frameReadyWriter struct {
	target  io.Writer
	pending []byte
	ready   atomic.Bool
	onReady func()
}

func newFrameReadyWriter(target io.Writer) *frameReadyWriter {
	return &frameReadyWriter{target: target}
}
func (w *frameReadyWriter) Ready() bool { return w.ready.Load() }

func (w *frameReadyWriter) forward(b []byte) error {
	if len(b) == 0 {
		return nil
	}
	n, err := w.target.Write(b)
	if err != nil {
		return err
	}
	if n != len(b) {
		return io.ErrShortWrite
	}
	return nil
}

// Only the reserved marker is consumed. The suffix buffer is bounded by
// marker length, including when the marker is split across SSH reads.
func (w *frameReadyWriter) Write(p []byte) (int, error) {
	if w.Ready() {
		return w.target.Write(p)
	}
	data := append(w.pending, p...)
	w.pending = nil
	marker := []byte(FrameReadyMarker)
	if i := bytes.Index(data, marker); i >= 0 {
		if err := w.forward(data[:i]); err != nil {
			return 0, err
		}
		w.ready.Store(true)
		if w.onReady != nil {
			w.onReady()
		}
		if err := w.forward(data[i+len(marker):]); err != nil {
			return 0, err
		}
		return len(p), nil
	}
	n := longestPrefixSuffix(string(data), FrameReadyMarker)
	if err := w.forward(data[:len(data)-n]); err != nil {
		return 0, err
	}
	w.pending = append([]byte(nil), data[len(data)-n:]...)
	return len(p), nil
}
func (w *frameReadyWriter) Flush() error {
	err := w.forward(w.pending)
	w.pending = nil
	return err
}
