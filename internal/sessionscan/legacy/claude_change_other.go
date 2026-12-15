//go:build !linux && !darwin

package legacy

import "os"

// Without a change stamp, keep inspecting the actual transcript.
func sameClaudeChangeTime(os.FileInfo, os.FileInfo) bool { return false }
