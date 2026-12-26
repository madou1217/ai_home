package distributioninstall

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// cleanupFailedPackage 删除失败安装解包出来的新版本目录：回滚成功后旧版本已在
// 运行，新目录只是本次尝试的残留；与当前生效目录相同的包（重复部署同一版本）
// 保持不动。
func cleanupFailedPackage(o Options, previousRoot string) {
	root := strings.TrimSpace(o.PackageRoot)
	if root == "" || !within(filepath.Join(o.Home, "pkg"), root) {
		return
	}
	if previousRoot != "" && sameInstallPath(previousRoot, root) {
		return
	}
	cleaned, trashed := discardFailedPackage(root)
	switch {
	case cleaned:
		fmt.Fprintln(o.Output, "[aih] 已清理本次安装失败留下的新版本目录")
	case trashed:
		fmt.Fprintln(o.Output, "[aih] 本次安装失败的新版本目录已移入回收区，残留文件将在下次安装时回收")
	}
}

// discardFailedPackage 删除失败安装的新版本目录。安装程序可能正从该目录里的
// CLI 运行，Windows 不允许删除正在执行的 exe；此时先原子改名进 .trash-*，
// 让目录从 pkg/ 消失，剩余文件留给下次安装前的 GC 回收。
func discardFailedPackage(root string) (cleaned bool, trashed bool) {
	if strings.TrimSpace(root) == "" {
		return false, false
	}
	if err := os.RemoveAll(root); err == nil {
		return true, false
	}
	trash := filepath.Join(filepath.Dir(root), ".trash-"+filepath.Base(root)+"-"+strconv.FormatInt(time.Now().UnixNano(), 10))
	if err := os.Rename(root, trash); err != nil {
		return false, false
	}
	// 把回收区目录的时间戳拨到 1 小时前：下次安装（或周期 GC）会立即删除它，
	// 不必等 10 分钟冷置期。
	past := time.Now().Add(-time.Hour)
	_ = os.Chtimes(trash, past, past)
	if err := os.RemoveAll(trash); err == nil {
		return true, false
	}
	return false, true
}

// cleanupRolledBackAttempt 在回滚并验证旧版本已恢复后，删除本次失败安装的
// 事务目录（备份已不需要）与新版本解包目录，避免失败安装留下残留。
func cleanupRolledBackAttempt(o Options, transactionPath string, previousRoot string) {
	cleaned := false
	if strings.TrimSpace(transactionPath) != "" {
		if err := os.RemoveAll(transactionPath); err == nil {
			cleaned = true
		}
	}
	if root := strings.TrimSpace(o.PackageRoot); root != "" && within(filepath.Join(o.Home, "pkg"), root) && (previousRoot == "" || !sameInstallPath(previousRoot, root)) {
		if removed, _ := discardFailedPackage(root); removed {
			cleaned = true
		}
	}
	if cleaned {
		fmt.Fprintln(o.Output, "[aih] 已清理本次失败安装的残留文件")
	}
}
