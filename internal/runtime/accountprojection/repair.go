package accountprojection

import (
	"os"
	"path/filepath"
	"strings"

	appprojection "github.com/madou1217/ai_home/application/accountprojection"
)

// EnsureProjectionTargets 只修复投影的结构：把宿主上被外部删除的映射根和
// 预创建目录补回来，让投影里的托管链接重新解析。
//
// 背景：fake HOME 的共享目录（如 agy 的 bin/log）是指向宿主的托管链接。
// 宿主目标被升级/清理删除后，链接变悬空；正在运行的 CLI 在自己的
// MkdirAll 上会拿到 EEXIST（file exists），run_command 之类的能力会永久阻塞，
// 直到重启 CLI 重新 Prepare。进入已有会话不会走 Prepare，所以这里补一层
// 幂等自愈。
//
// aiHomeDir 用于定位 SharedAnchors 的稳定共享目录：锚点仍跨账号/宿主共享同一份
// 数据，但物理副本不放在第三方 CLI 的安装根里，安装根被删除也不会让投影链接悬空。
//
// 不写凭据、不迁移或删除账号数据，也不碰非托管链接。
func EnsureProjectionTargets(policy appprojection.Policy, root string, hostHome string, aiHomeDir string) error {
	if policy.Mode != appprojection.ModeFakeHome ||
		strings.TrimSpace(root) == "" || strings.TrimSpace(hostHome) == "" {
		return nil
	}
	for _, mapping := range policy.ProjectionRoots {
		sourceRoot, err := joinUnder(root, mapping.From)
		if err != nil {
			return err
		}
		hostRoot, err := joinUnder(hostHome, mapping.To)
		if err != nil {
			return err
		}
		if err := prepareMappingRoot(sourceRoot, hostRoot); err != nil {
			return err
		}
		if err := os.MkdirAll(hostRoot, 0o700); err != nil {
			return err
		}
		for _, name := range policy.PrecreatedDirectories {
			if err := ensurePrecreatedDirectory(filepath.Join(hostRoot, name)); err != nil {
				return err
			}
		}
		if err := ensureSharedAnchors(
			NewLinker(),
			aiHomeDir,
			policy,
			mapping,
			sourceRoot,
			hostRoot,
			hostHome,
		); err != nil {
			return err
		}
	}
	return nil
}
