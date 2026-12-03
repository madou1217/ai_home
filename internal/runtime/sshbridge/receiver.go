package sshbridge

import (
	"context"
	"errors"
	"io"

	"github.com/madou1217/ai_home/internal/runtime/attachmentruntime"
)

// FrameReceiver is the explicitly enabled remote PTY input transport. It
// accepts checksum-verified image frames, materializes them in a private
// session store, and invokes the registered provider's attachment adapter.
// It never forwards protocol payloads, automatically submits, or reads the
// remote host clipboard.
type FrameReceiver struct {
	ctx         context.Context
	parser      *FrameParser
	store       *attachmentruntime.SessionStore
	adapter     attachmentruntime.ImageInputAdapter
	target      io.Writer
	diagnostic  func(error)
	readyOutput io.Writer
}

func NewFrameReceiver(ctx context.Context, adapter attachmentruntime.ImageInputAdapter, prefix string, diagnostic func(error)) *FrameReceiver {
	return &FrameReceiver{ctx: ctx, parser: NewFrameParser(DefaultMaxBytes, 0, 0, 0), store: attachmentruntime.NewSessionStore(prefix), adapter: adapter, diagnostic: diagnostic}
}

// SetReadyOutput is configured by the remote launch path before PTY startup.
func (r *FrameReceiver) SetReadyOutput(output io.Writer) { r.readyOutput = output }

func (r *FrameReceiver) Wrap(target io.Writer) io.Writer {
	r.target = target
	if r.readyOutput != nil {
		if _, err := io.WriteString(r.readyOutput, FrameReadyMarker); err != nil {
			r.report(err)
		}
	}
	return r
}

func (r *FrameReceiver) Close() error { return r.store.Close() }

func (r *FrameReceiver) report(err error) {
	if r.diagnostic != nil {
		r.diagnostic(err)
	}
}

func (r *FrameReceiver) forward(data []byte) error {
	if len(data) == 0 {
		return nil
	}
	n, err := r.target.Write(data)
	if err != nil {
		return err
	}
	if n != len(data) {
		return io.ErrShortWrite
	}
	return nil
}

// FlushInputIdle is called only by the terminal's cancellable idle-aware
// input pump. Ordinary Escape keys must not remain trapped in a parser.
func (r *FrameReceiver) FlushInputIdle() error { return r.forward(r.parser.TakeIdlePrefix()) }

func (r *FrameReceiver) Write(data []byte) (int, error) {
	result := r.parser.Consume(data)
	for _, err := range result.Errors {
		r.report(err)
	}
	for _, event := range result.Events {
		if event.Image == nil {
			if err := r.forward(event.Bytes); err != nil {
				return 0, err
			}
			continue
		}
		img := event.Image
		// The client sends the full image on every explicit paste. Watch
		// frames do not create attachments or accumulate private files.
		if img.Action != "paste" {
			continue
		}
		if r.ctx.Err() != nil {
			return 0, r.ctx.Err()
		}
		path, err := r.store.PutImage(img.Buffer, img.MimeType)
		if err != nil {
			r.report(err)
			continue
		}
		payload, ok := r.adapter.EncodeImagePath(path)
		if !ok || len(payload) == 0 {
			r.report(errors.New("attachment_input_unsupported"))
			continue
		}
		if err := r.forward(payload); err != nil {
			return 0, err
		}
	}
	return len(data), nil
}
