package attachmentruntime

import (
	"bytes"
	"context"
	"io"

	"github.com/madou1217/ai_home/contracts/chatattachments"
)

const bracketedPasteStart = "\x1b[200~"
const bracketedPasteEnd = "\x1b[201~"

// ImageSource is the narrow, user-gesture-driven clipboard read contract.
// Existing native clipboardio.Reader implementations satisfy it directly.
type ImageSource interface {
	ReadImage(context.Context, int) ([]byte, string, bool, error)
}

// ImageInputAdapter encodes a validated, locally accessible attachment into
// the provider's supported input contract. It must not submit a prompt.
type ImageInputAdapter interface {
	EncodeImagePath(path string) ([]byte, bool)
}

// InputBridge decorates the child PTY writer. Ordinary input is unchanged;
// only isolated image-paste gestures trigger capture. Each bridge owns a
// private session store, and Close releases that session's files.
type InputBridge struct {
	ctx     context.Context
	source  ImageSource
	adapter ImageInputAdapter
	target  io.Writer
	store   *SessionStore
	inPaste bool
	match   int
	closing bool
}

// NewInputBridge composes an explicit image source with the provider's input
// contract; no provider identity or platform policy is inferred here.
func NewInputBridge(ctx context.Context, source ImageSource, adapter ImageInputAdapter, prefix string) *InputBridge {
	return &InputBridge{ctx: ctx, source: source, adapter: adapter, store: NewSessionStore(prefix)}
}

func (b *InputBridge) Wrap(target io.Writer) io.Writer {
	b.target = target
	return b
}

func (b *InputBridge) Close() error {
	return b.store.Close()
}

func (b *InputBridge) Write(p []byte) (int, error) {
	// An isolated Ctrl+V, or an explicitly empty bracketed paste, is the
	// only gesture we intercept. Text, partial escape sequences and control
	// characters inside an existing bracketed paste stay byte-for-byte intact.
	gesture := !b.inPaste && b.match == 0 &&
		(bytes.Equal(p, []byte{0x16}) || bytes.Equal(p, []byte(bracketedPasteStart+bracketedPasteEnd)))
	if gesture {
		if payload := b.capture(); len(payload) != 0 {
			n, err := b.target.Write(payload)
			if err != nil {
				return 0, err
			}
			if n != len(payload) {
				return 0, io.ErrShortWrite
			}
			return len(p), nil
		}
	}
	b.trackPaste(p)
	return b.target.Write(p)
}

// Track bracketed-paste boundaries even when their escape sequences straddle
// input reads. This does not buffer or delay any of the original bytes.
func (b *InputBridge) trackPaste(p []byte) {
	for _, c := range p {
		switch b.match {
		case 0:
			if c == 0x1b {
				b.match = 1
			}
		case 1, 2, 3:
			if c == bracketedPasteStart[b.match] {
				b.match++
			} else if c == 0x1b {
				b.match = 1
			} else {
				b.match = 0
			}
		case 4:
			if c == '0' || c == '1' {
				b.closing = c == '1'
				b.match = 5
			} else if c == 0x1b {
				b.match = 1
			} else {
				b.match = 0
			}
		case 5:
			if c == '~' {
				b.inPaste = !b.closing
			}
			b.match = 0
			if c == 0x1b {
				b.match = 1
			}
		}
	}
}

func (b *InputBridge) capture() []byte {
	if b.ctx == nil || b.ctx.Err() != nil || b.source == nil || b.adapter == nil {
		return nil
	}
	data, mime, ok, err := b.source.ReadImage(b.ctx, chatattachments.MaxImageBytes)
	if err != nil || !ok {
		return nil
	}
	path, err := b.store.PutImage(data, mime)
	if err != nil {
		return nil
	}
	payload, ok := b.adapter.EncodeImagePath(path)
	if !ok {
		return nil
	}
	return payload
}
