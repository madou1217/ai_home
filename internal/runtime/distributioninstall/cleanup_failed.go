package distributioninstall

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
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
	if err := os.RemoveAll(root); err == nil {
		fmt.Fprintln(o.Output, "[aih] 已清理本次安装失败留下的新版本目录")
	}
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
		if err := os.RemoveAll(root); err == nil {
			cleaned = true
		}
	}
	if cleaned {
		fmt.Fprintln(o.Output, "[aih] 已清理本次失败安装的残留文件")
	}
}
