//go:build !windows

package distributioninstall

import (
	"os"
	"strings"
)

// resolveInstallNodeBinary 返回安装期固定给服务的 node 路径；非 Windows 平台
// 只接受显式 AIH_NODE_BIN，其余交给服务 PATH。
func resolveInstallNodeBinary() string {
	return strings.TrimSpace(os.Getenv("AIH_NODE_BIN"))
}
