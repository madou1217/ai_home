package providercli

import (
	"context"
	"os"
	"runtime"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/attachmentruntime"
	"github.com/madou1217/ai_home/internal/runtime/clipboardio"
)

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

// agyImageInput implements the verified AGY native file-drop contract. Other
// providers may register their own adapter without altering PTY lifecycle or
// the shared clipboard/attachment implementation.
type agyImageInput struct{}

func (agyImageInput) EncodeImagePath(path string) ([]byte, bool) {
	if path == "" || strings.ContainsAny(path, " \t\r\n\x1b'\"\\") {
		return nil, false
	}
	return []byte("\x1b[200~" + path + "\x1b[201~"), true
}

func newAGYClipboardInput(ctx context.Context) *attachmentruntime.InputBridge {
	return attachmentruntime.NewInputBridge(ctx, clipboardio.NewSystem(), agyImageInput{}, "aih-agy-image-")
}
