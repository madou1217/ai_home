package accountprojection

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"

	appprojection "github.com/madou1217/ai_home/application/accountprojection"
)

// sharedAnchorMu 串行化本进程内的锚点收敛：多个会话同时 Prepare 同一 Provider
// 时，宿主别名与投影链接必须成对改写，避免互相把刚建好的链接删掉。
var sharedAnchorMu sync.Mutex

// isNativeRootMapping 判断投影映射是否落在 Provider 原生根上；共享锚点只对
// 这一层生效，避免在 $HOME 命名空间的映射里重复处理。
func isNativeRootMapping(policy appprojection.Policy, mapping appprojection.Mapping) bool {
	if len(policy.NativeRoot) == 0 || len(mapping.From) != len(policy.NativeRoot) {
		return false
	}
	for index, segment := range policy.NativeRoot {
		if mapping.From[index] != segment {
			return false
		}
	}
	return true
}

// anchorFor 返回条目对应的共享锚点。
func anchorFor(policy appprojection.Policy, entry string) (appprojection.SharedAnchor, bool) {
	for _, anchor := range policy.SharedAnchors {
		if anchor.Entry == entry {
			return anchor, true
		}
	}
	return appprojection.SharedAnchor{}, false
}

// sharedAnchorTarget 返回锚点在 AIH 数据根下的稳定目录。
func sharedAnchorTarget(aiHomeDir string, anchor appprojection.SharedAnchor) (string, error) {
	return joinUnder(aiHomeDir, anchor.Path)
}

// ensureSharedAnchors 把共享条目锚定到 AIH 数据根下的稳定目录。
//
// 条目仍然共享：宿主原生位置（如 ~/.gemini/antigravity-cli/bin）与每个账号
// 的投影都指向同一份稳定数据。区别只是物理副本不再位于第三方 CLI 的安装根；
// 安装根被升级/清理删除时，投影链接不会悬空，CLI 的 MkdirAll 不会拿到 EEXIST。
//
// host 别名先收敛（宿主已有内容并入稳定目录），再收敛投影链接：
//   - 历史投影里的 bin 是真实目录：内容并入稳定目录后换成链接；
//   - 历史投影里的 bin 是指向宿主安装目录的托管链接：改指稳定目录；
//   - 已经是稳定链接：幂等通过。
func ensureSharedAnchors(
	linker appprojection.Linker,
	aiHomeDir string,
	policy appprojection.Policy,
	mapping appprojection.Mapping,
	sourceRoot string,
	hostRoot string,
	hostHome string,
) error {
	if len(policy.SharedAnchors) == 0 || !isNativeRootMapping(policy, mapping) {
		return nil
	}
	sharedAnchorMu.Lock()
	defer sharedAnchorMu.Unlock()
	for _, anchor := range policy.SharedAnchors {
		stable, err := sharedAnchorTarget(aiHomeDir, anchor)
		if err != nil {
			return err
		}
		if err := ensurePrecreatedDirectory(stable); err != nil {
			return err
		}
		hostPath := filepath.Join(hostRoot, anchor.Entry)
		// The host anchor may be re-pointed when it is only a link, but a real
		// host directory is never deleted to make room for the shared link.
		if err := ensureDirectSharedLink(linker, hostPath, stable, sourceRoot, hostHome); err != nil {
			return err
		}
		projectionPath := filepath.Join(sourceRoot, anchor.Entry)
		if err := ensureDirectSharedLink(linker, projectionPath, stable, sourceRoot, hostHome); err != nil {
			return err
		}
	}
	return nil
}

// ensureDirectSharedLink 让 source 自己直接指向 target。
//
// 不能用 IsManaged 的物理同一判断：projection -> 宿主安装目录 -> 稳定目录
// 虽然最终解析一致，但中间那段仍会被第三方升级删除，投影随之悬空。
func ensureDirectSharedLink(linker appprojection.Linker, source, target, ownedRoot, hostHome string) error {
	if samePhysicalLocation(source, target) {
		return nil
	}
	info, err := os.Lstat(source)
	if errors.Is(err, fs.ErrNotExist) {
		if err := os.MkdirAll(filepath.Dir(source), 0o700); err != nil {
			return err
		}
		return linkSharedWith(linker, source, target, true)
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		destination, readErr := os.Readlink(source)
		if readErr == nil {
			if !filepath.IsAbs(destination) {
				destination = filepath.Join(filepath.Dir(source), destination)
			}
			if filepath.Clean(destination) == filepath.Clean(target) {
				return nil
			}
		}
		// 旧别名或悬空链接：先把它仍然可达的内容并入稳定目录，再改成直接链接。
		if err := adoptIntoHost(source, target, true); err != nil {
			return err
		}
		if err := removeOwnedPath(source, ownedRoot, hostHome); err != nil {
			if errors.Is(err, errHostPathDeleteRefused) {
				return nil
			}
			return err
		}
		return linkSharedWith(linker, source, target, true)
	}
	if !info.IsDir() {
		return fmt.Errorf("%w: %s is not a directory", appprojection.ErrProjectionConflict, source)
	}
	if err := adoptIntoHost(source, target, false); err != nil {
		return err
	}
	if err := removeOwnedPath(source, ownedRoot, hostHome); err != nil {
		if errors.Is(err, errHostPathDeleteRefused) {
			// A real host directory keeps its data; the caller links the
			// projection side directly to the stable anchor instead.
			return nil
		}
		return err
	}
	return linkSharedWith(linker, source, target, true)
}
