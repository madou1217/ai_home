//go:build darwin

package mackeychain

import (
	"os"
	"syscall"
)

// acquireKeychainLock 获取账号隔离钥匙串目录内的独占文件锁，
// 防止并发进程同时执行 create-keychain / ImportSnapshot / set-keychain-settings 导致钥匙串损坏。
func acquireKeychainLock(lockPath string) func() {
	if lockPath == "" {
		return func() {}
	}
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return func() {}
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		_ = f.Close()
		return func() {}
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}
}
