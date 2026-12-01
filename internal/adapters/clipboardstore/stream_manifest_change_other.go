//go:build !darwin && !linux

package clipboardstore

import "os"

// streamManifestChange reports an observable filesystem change timestamp for
// the given file. This is a change-detection signal only; it is not an
// absolute security guarantee. No portable change time is available on this
// platform, so the signal is unavailable.
func streamManifestChange(info os.FileInfo) (stamp string, ok bool) {
	return "", false
}
