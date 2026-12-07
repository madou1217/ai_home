// Package clipboardio provides zero-cgo OS clipboard read/write primitives and capability detection.
package clipboardio

import (
	"bytes"
	"context"
	"errors"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf16"

	_ "golang.org/x/image/webp"

	"github.com/madou1217/ai_home/application/clipboard"
	"github.com/madou1217/ai_home/internal/runtime/attachmentruntime"
	"github.com/madou1217/ai_home/internal/runtime/clipboardsource"
)

// ErrUnsupported indicates that the current host environment cannot access an OS clipboard.
var ErrUnsupported = errors.New("clipboard_io_unsupported")

// Capability reports whether OS clipboard access is available on this host.
type Capability struct {
	Supported bool   `json:"supported"`
	Reason    string `json:"reason,omitempty"`
}

// Snapshot is a single read of the OS clipboard.
type Snapshot struct {
	Source *clipboardsource.App
	Kind   clipboard.Kind
	MIME   string
	Text   string
	Data   []byte
	Files  []string
	Width  int
	Height int
}

// CaptureSession reuses one OS connection and returns a zero snapshot when
// the clipboard has not changed. Its caller serializes reads and Close.
type CaptureSession interface {
	ReadChange(context.Context) (Snapshot, bool, error)
	Close()
}

type CaptureSessionProvider interface {
	NewCaptureSession() CaptureSession
}

// Reader reads content from the OS clipboard.
type Reader interface {
	Probe() Capability
	ReadText(ctx context.Context, maxBytes int) (string, bool, error)
	ReadFiles(ctx context.Context) ([]string, bool, error)
	ReadImage(ctx context.Context, maxBytes int) (data []byte, mime string, ok bool, err error)
}

// Writer writes content to the OS clipboard.
type Writer interface {
	Probe() Capability
	WriteText(ctx context.Context, text string) error
	WriteImage(ctx context.Context, data []byte, mime string) error
	WriteFiles(ctx context.Context, files []string) error
}

// IO combines Reader and Writer for the local OS clipboard.
type IO interface {
	Reader
	Writer
}

// NewSystem returns the platform OS clipboard IO adapter.
func NewSystem() IO {
	return newSystemIO()
}

// DetectImageMIME inspects magic bytes to detect common image formats.
func DetectImageMIME(data []byte) (ext string, mime string, ok bool) {
	if len(data) < 4 {
		return "", "", false
	}
	if ext, mime, ok := attachmentruntime.DetectImageSignature(data); ok {
		return ext, mime, true
	}
	detected := http.DetectContentType(data)
	if strings.HasPrefix(detected, "image/") {
		return strings.TrimPrefix(detected, "image/"), detected, true
	}
	return "", "", false
}

// utf16LE encodes UTF-8 text into UTF-16LE bytes for PowerShell -EncodedCommand.
func utf16LE(text string) []byte {
	units := utf16.Encode([]rune(text))
	out := make([]byte, 0, len(units)*2)
	for _, unit := range units {
		out = append(out, byte(unit), byte(unit>>8))
	}
	return out
}

func tempClipboardFile(ext string) (string, func(), error) {
	dir, err := os.MkdirTemp("", "aih-clipboard-io-")
	if err != nil {
		return "", func() {}, err
	}
	name := "payload"
	if strings.TrimSpace(ext) != "" {
		name += "." + strings.TrimPrefix(strings.TrimSpace(ext), ".")
	}
	return filepath.Join(dir, name), func() { _ = os.RemoveAll(dir) }, nil
}

func ensurePNG(data []byte) ([]byte, error) {
	if _, mime, ok := DetectImageMIME(data); ok && mime == "image/png" {
		return data, nil
	}
	config, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if config.Width <= 0 || config.Height <= 0 || int64(config.Width)*int64(config.Height) > clipboard.MaxImagePixels {
		return nil, clipboard.ErrItemTooLarge
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func parseURIList(raw string) []string {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	files := make([]string, 0, len(lines))
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		parsed, err := url.Parse(trimmed)
		if err != nil || !strings.EqualFold(parsed.Scheme, "file") {
			continue
		}
		path := parsed.Path
		if path == "" {
			continue
		}
		files = append(files, filepath.Clean(path))
	}
	return files
}

func formatURIList(files []string) string {
	var b strings.Builder
	for _, f := range files {
		abs, err := filepath.Abs(strings.TrimSpace(f))
		if err != nil || abs == "" {
			continue
		}
		u := url.URL{Scheme: "file", Path: filepath.ToSlash(abs)}
		b.WriteString(u.String())
		b.WriteString("\r\n")
	}
	return b.String()
}
