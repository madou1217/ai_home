package networktransport

import (
	"os"
	"path/filepath"
	"runtime"
)

// WindowsTailscaleSocket is the protected local endpoint of the official
// Windows system daemon. Do not accept an arbitrary, remotely hosted or
// user-created named pipe as an equivalent daemon selector.
const WindowsTailscaleSocket = `\\.\pipe\ProtectedPrefix\Administrators\Tailscale\tailscaled`

// TailscaleSocketSupported validates the local daemon selector, not its
// reachability or authorization. The Windows named pipe cannot be checked
// with os.Lstat; the explicit CLI status request is the live check.
func TailscaleSocketSupported(socket string) bool {
	switch runtime.GOOS {
	case "windows":
		return socket == WindowsTailscaleSocket
	case "darwin", "linux":
		if !filepath.IsAbs(socket) {
			return false
		}
		info, err := os.Lstat(socket)
		return err == nil && info.Mode()&os.ModeSocket != 0
	default:
		return false
	}
}
