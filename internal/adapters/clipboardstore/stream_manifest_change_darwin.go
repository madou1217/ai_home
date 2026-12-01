//go:build darwin

package clipboardstore

import (
	"os"
	"strconv"
	"syscall"
)

// streamManifestChange reports an observable filesystem change timestamp for
// the given file. This is a change-detection signal only; it is not an
// absolute security guarantee.
func streamManifestChange(info os.FileInfo) (stamp string, ok bool) {
	if info == nil || (!info.Mode().IsRegular() && !info.IsDir()) {
		return "", false
	}
	st, valid := info.Sys().(*syscall.Stat_t)
	if !valid || st == nil {
		return "", false
	}
	ts := st.Ctimespec
	if (ts.Sec == 0 && ts.Nsec == 0) || ts.Nsec < 0 || ts.Nsec >= 1_000_000_000 {
		return "", false
	}
	return strconv.FormatInt(int64(ts.Sec), 10) + ":" + strconv.FormatInt(int64(ts.Nsec), 10), true
}
