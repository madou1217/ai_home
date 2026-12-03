package providercli

import (
	"bytes"
	"context"
	"io"
	"os"
	"runtime"
	"strings"

	"github.com/madou1217/ai_home/contracts/chatattachments"
	"github.com/madou1217/ai_home/internal/runtime/attachmentruntime"
	"github.com/madou1217/ai_home/internal/runtime/clipboardio"
)

const agyPasteStart = "\x1b[200~"
const agyPasteEnd = "\x1b[201~"

// shouldBridgeAGYClipboard uses the real parent environment to distinguish a
// local macOS session from a real SSH session. The child may have different
// environment markers. Never change authentication or remote-session settings.
func shouldBridgeAGYClipboard(providerID string, childEnv []string) bool {
	if runtime.GOOS != "darwin" || providerID != "agy" {
		return false
	}
	for _, key := range []string{"SSH_CONNECTION", "SSH_CLIENT", "SSH_TTY"} {
		if strings.TrimSpace(os.Getenv(key)) != "" {
			return false
		}
	}
	value, _ := environmentValue(childEnv, "SSH_CONNECTION")
	return strings.TrimSpace(value) != ""
}

// agyClipboardInput adapts explicit image-paste gestures to AGY's documented
// file-drop input. It never polls the clipboard or submits a prompt. A private
// directory is created only after a successful read and lives until TUI exit.
type agyClipboardInput struct {
	ctx     context.Context
	source  clipboardio.Reader
	target  io.Writer
	store   *attachmentruntime.SessionStore
	inPaste bool
	match   int
	closing bool
}

func newAGYClipboardInput(ctx context.Context) *agyClipboardInput {
	return &agyClipboardInput{ctx: ctx, source: clipboardio.NewSystem(), store: attachmentruntime.NewSessionStore("aih-agy-image-")}
}

func (b *agyClipboardInput) wrap(target io.Writer) io.Writer {
	b.target = target
	return b
}

func (b *agyClipboardInput) close() {
	_ = b.store.Close()
}

func (b *agyClipboardInput) Write(p []byte) (int, error) {
	// An isolated Ctrl+V, or an explicitly empty bracketed paste, is the
	// only gesture we intercept. Text, partial escape sequences and control
	// characters inside an existing bracketed paste stay byte-for-byte intact.
	gesture := !b.inPaste && b.match == 0 &&
		(bytes.Equal(p, []byte{0x16}) || bytes.Equal(p, []byte(agyPasteStart+agyPasteEnd)))
	if gesture {
		if path := b.capture(); path != "" {
			payload := []byte(agyPasteStart + path + agyPasteEnd)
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
func (b *agyClipboardInput) trackPaste(p []byte) {
	for _, c := range p {
		switch b.match {
		case 0:
			if c == 0x1b {
				b.match = 1
			}
		case 1, 2, 3:
			if c == agyPasteStart[b.match] {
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

func (b *agyClipboardInput) capture() string {
	if b.ctx.Err() != nil {
		return ""
	}
	data, mime, ok, err := b.source.ReadImage(b.ctx, chatattachments.MaxImageBytes)
	if err != nil || !ok {
		return ""
	}
	path, err := b.store.PutImage(data, mime)
	if err != nil {
		return ""
	}
	// AGY accepts a native file-drop path; never inject control characters
	// or shell quoting into its input. The private store is cleaned on exit.
	if strings.ContainsAny(path, " \t\r\n\x1b'\"\\") {
		return ""
	}
	return path
}
