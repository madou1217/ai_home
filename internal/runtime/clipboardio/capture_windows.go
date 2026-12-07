//go:build windows

package clipboardio

import (
	"context"
	"errors"
	"time"

	"github.com/madou1217/ai_home/application/clipboard"
	"golang.org/x/sys/windows"
)

var (
	clipboardDLL      = windows.NewLazySystemDLL("user32.dll")
	clipboardSequence = clipboardDLL.NewProc("GetClipboardSequenceNumber")
	formatAvailable   = clipboardDLL.NewProc("IsClipboardFormatAvailable")
)

type windowsCapture struct {
	io         *windowsIO
	seen       uintptr
	haveSeen   bool
	retryAfter time.Time
	attempts   int
}

func (w *windowsIO) NewCaptureSession() CaptureSession { return &windowsCapture{io: w} }
func (*windowsCapture) Close()                         {}

func hasClipboardFormat(format uintptr) bool {
	ok, _, _ := formatAvailable.Call(format)
	return ok != 0
}

func (w *windowsCapture) ReadChange(ctx context.Context) (Snapshot, bool, error) {
	if err := ctx.Err(); err != nil {
		return Snapshot{}, false, err
	}
	version, _, _ := clipboardSequence.Call()
	// A service in a window station without clipboard access gets zero.
	if version == 0 || (w.haveSeen && version == w.seen) {
		return Snapshot{}, false, nil
	}
	if w.seen == version && time.Now().Before(w.retryAfter) {
		return Snapshot{}, false, nil
	}
	if version != w.seen {
		w.attempts = 0
	}
	w.seen, w.haveSeen = version, false
	w.attempts++
	item, ok, err := w.readOffered(ctx)
	after, _, _ := clipboardSequence.Call()
	if version != after {
		return Snapshot{}, false, nil
	}
	if errors.Is(err, clipboard.ErrItemTooLarge) {
		ok, err = true, nil
	}
	if !ok || err != nil {
		// Delayed-rendering owners can be briefly busy. Retry transient failures
		// at a bounded rate, without rereading every format on each idle tick.
		w.retryAfter = time.Now().Add(time.Second)
		w.haveSeen = w.attempts >= 3
		return Snapshot{}, false, err
	}
	w.haveSeen = true
	return item, true, nil
}

func (w *windowsCapture) readOffered(ctx context.Context) (Snapshot, bool, error) {
	advertised := false
	if hasClipboardFormat(15) { // CF_HDROP
		advertised = true
		if files, ok, err := w.io.ReadFiles(ctx); ok || err != nil {
			return Snapshot{Kind: clipboard.KindFile, Files: files}, ok, err
		}
	}
	if hasClipboardFormat(8) || hasClipboardFormat(17) || hasClipboardFormat(2) { // DIB, DIBV5, bitmap
		advertised = true
		if data, mime, ok, err := w.io.ReadImage(ctx, clipboard.MaxImageBytes); ok || err != nil {
			return Snapshot{Kind: clipboard.KindImage, Data: data, MIME: mime}, ok, err
		}
	}
	if hasClipboardFormat(13) { // CF_UNICODETEXT (also synthesized for CF_TEXT)
		text, ok, err := w.io.ReadText(ctx, clipboard.MaxTextBytes)
		return Snapshot{Kind: clipboard.KindText, Text: text}, ok, err
	}
	// An unsupported or empty selection is a completed observation.
	return Snapshot{}, !advertised, nil
}
