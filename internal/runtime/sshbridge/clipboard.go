package sshbridge

import (
	"context"
	"errors"
	"io"
	"os/exec"
	"runtime"
	"time"

	"github.com/madou1217/ai_home/application/clipboard"
	"github.com/madou1217/ai_home/internal/runtime/clipboardio"
)

type clipboardCandidate struct {
	command  string
	args     []string
	mimeType string
}

func readCommandClipboard(candidate clipboardCandidate, maxBytes int) (Image, bool) {
	contextValue, cancel := context.WithTimeout(context.Background(), 800*time.Millisecond)
	defer cancel()
	command := exec.CommandContext(contextValue, candidate.command, candidate.args...)
	pipe, err := command.StdoutPipe()
	if err != nil {
		return Image{}, false
	}
	command.Stderr = nil
	if err := command.Start(); err != nil {
		return Image{}, false
	}
	// 与历史实现一致：最多读 maxBytes+1，超限即当作无图片，绝不无界缓冲。
	output, readErr := io.ReadAll(io.LimitReader(pipe, int64(maxBytes)+1))
	if len(output) > maxBytes {
		cancel()
		_ = pipe.Close()
		_ = command.Wait()
		return Image{}, false
	}
	waitErr := command.Wait()
	if readErr != nil || waitErr != nil || len(output) == 0 {
		return Image{}, false
	}
	image, validateErr := ValidateImage(output, candidate.mimeType, maxBytes)
	if validateErr != nil {
		return Image{}, false
	}
	return image, true
}

func readLinuxClipboard(maxBytes int) (Image, bool) {
	candidates := []clipboardCandidate{
		{"wl-paste", []string{"--type", "image/png"}, "image/png"},
		{"wl-paste", []string{"--type", "image/jpeg"}, "image/jpeg"},
		{"wl-paste", []string{"--type", "image/webp"}, "image/webp"},
		{"wl-paste", []string{"--type", "image/gif"}, "image/gif"},
		{"wl-paste", []string{"--type", "image/tiff"}, "image/tiff"},
		{"xclip", []string{"-selection", "clipboard", "-t", "image/png", "-o"}, "image/png"},
		{"xclip", []string{"-selection", "clipboard", "-t", "image/jpeg", "-o"}, "image/jpeg"},
		{"xclip", []string{"-selection", "clipboard", "-t", "image/webp", "-o"}, "image/webp"},
		{"xclip", []string{"-selection", "clipboard", "-t", "image/gif", "-o"}, "image/gif"},
		{"xclip", []string{"-selection", "clipboard", "-t", "image/tiff", "-o"}, "image/tiff"},
	}
	for _, candidate := range candidates {
		if image, ok := readCommandClipboard(candidate, maxBytes); ok {
			return image, true
		}
	}
	return Image{}, false
}

// ReadClipboardImage shares native clipboard I/O with the local CLI runtime.
// Linux retains its legacy fallback for TIFF and read-only Wayland installations.
func ReadClipboardImage(maxBytes int) (Image, bool, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxBytes
	}
	data, mime, ok, err := clipboardio.NewSystem().ReadImage(context.Background(), maxBytes)
	if errors.Is(err, clipboard.ErrItemTooLarge) {
		return Image{}, false, nil
	}
	if err == nil && ok {
		img, validationErr := ValidateImage(data, mime, maxBytes)
		if validationErr != nil {
			return Image{}, false, validationErr
		}
		return img, true, nil
	}
	if runtime.GOOS != "darwin" && runtime.GOOS != "windows" {
		img, found := readLinuxClipboard(maxBytes)
		return img, found, nil
	}
	return Image{}, false, nil
}
