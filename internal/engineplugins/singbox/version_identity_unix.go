//go:build linux || darwin

package singbox

import (
	"crypto/sha256"
	"fmt"

	"golang.org/x/sys/unix"
)

// Stat 跟随软链。dev/inode 识别替换，ctime 可识别保留 mtime 的原地更新。
func versionFingerprint(path string, args []string) string {
	var st unix.Stat_t
	if unix.Stat(path, &st) != nil || st.Ino == 0 || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Size <= 0 {
		return ""
	}
	key := fmt.Sprintf("%q:%q:%d:%d:%d:%d:%d:%d", path, args, st.Dev, st.Ino, st.Mode, st.Size, st.Mtim.Nano(), st.Ctim.Nano())
	return fmt.Sprintf("%x", sha256.Sum256([]byte(key)))
}
