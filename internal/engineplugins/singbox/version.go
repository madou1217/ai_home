package singbox

import (
	"debug/buildinfo"
	"path/filepath"
	"time"

	"github.com/madou1217/ai_home/application/egressengine"
	"github.com/madou1217/ai_home/internal/runtime/proxykit"
)

// 只复用托管原生内核的成功实测值。显式命令、PATH 中的包装器、身份
// 不确定的平台仍逐次执行 version；不缓存节点、可编译数量或启动结果。
func resolveVersion(binary *proxykit.ResolvedKernelBinary, previous *egressengine.VersionProbe) (string, *egressengine.VersionProbe) {
	spec := proxykit.SingBoxKernelSpec
	if binary.Source != "managed" || !filepath.IsAbs(binary.Path) {
		return proxykit.ReadKernelVersion(spec, binary.Path), nil
	}
	key := versionFingerprint(binary.Path, spec.VersionArgs)
	if key != "" && previous != nil && previous.Fingerprint == key && previous.Version != "" {
		age := time.Since(time.UnixMilli(previous.CheckedAtMS))
		if age >= 0 && age < 30*time.Minute {
			return previous.Version, previous // 命中不能延长探测有效期。
		}
	}
	version := proxykit.ReadKernelVersion(spec, binary.Path)
	if version == "" || key == "" {
		return version, nil
	}
	// 构建信息仅用来排除脚本或版本不一致的包装器，不能替代真实 version。
	info, err := buildinfo.ReadFile(binary.Path)
	if err != nil || info.Path != "github.com/sagernet/sing-box/cmd/sing-box" || info.Main.Version != "v"+version ||
		versionFingerprint(binary.Path, spec.VersionArgs) != key {
		return version, nil
	}
	return version, &egressengine.VersionProbe{Fingerprint: key, Version: version, CheckedAtMS: time.Now().UnixMilli()}
}
