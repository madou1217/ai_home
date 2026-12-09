package accountprojection

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	appprojection "github.com/madou1217/ai_home/application/accountprojection"
)

// localDirectoryMu 串行化本地目录修复：多个会话同时 Prepare 同一账号时，
// 替换历史共享链接与建立真实目录必须成对完成。
var localDirectoryMu sync.Mutex

// isNativeRootMapping 判断投影映射是否落在 Provider 原生根上；LocalDirectories
// 只对这一层生效，避免在 $HOME 命名空间的映射里重复创建同名目录。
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

// ensureLocalProjectionDirectory 保证投影内的本地目录是真实目录。
//
// 历史投影把 agy 的 bin 链接到宿主同名目录；宿主目录被升级/清理删除后链接
// 悬空，CLI 自己的 MkdirAll 会拿到 EEXIST（file exists），run_command 永久阻塞。
// 这里只处理策略声明为 LocalDirectories 的条目：
//   - 缺失或已是真实目录：幂等补齐 / 保持；
//   - 指向宿主同名目录的托管链接：删除链接并建立真实目录；
//   - 其它非目录形态：改名保留现场（*.conflict-<unixnano>）后再建目录。
//
// 不删除任何已有内容，也不改写真实目录里的文件。
func ensureLocalProjectionDirectory(
	linker appprojection.Linker,
	sourceRoot string,
	hostRoot string,
	name string,
) error {
	localDirectoryMu.Lock()
	defer localDirectoryMu.Unlock()

	path := filepath.Join(sourceRoot, name)
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return os.MkdirAll(path, 0o700)
	}
	if err != nil {
		return err
	}
	if info.IsDir() && info.Mode()&os.ModeSymlink == 0 {
		return nil
	}
	if info.Mode()&os.ModeSymlink != 0 {
		target := filepath.Join(hostRoot, name)
		if linker.IsManaged(path, target) {
			if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			return os.MkdirAll(path, 0o700)
		}
	}
	quarantine := path + ".conflict-" + strconv.FormatInt(time.Now().UnixNano(), 10)
	if err := os.Rename(path, quarantine); err != nil {
		return fmt.Errorf("move conflicting local entry %s aside: %w", path, err)
	}
	if err := os.MkdirAll(path, 0o700); err != nil {
		return err
	}
	return nil
}

// ensureProjectionLocalDirectories 对原生根投影执行 LocalDirectories 修复。
func ensureProjectionLocalDirectories(
	linker appprojection.Linker,
	policy appprojection.Policy,
	sourceRoot string,
	hostRoot string,
	mapping appprojection.Mapping,
) error {
	if !isNativeRootMapping(policy, mapping) {
		return nil
	}
	for _, name := range policy.LocalDirectories {
		if err := ensureLocalProjectionDirectory(linker, sourceRoot, hostRoot, name); err != nil {
			return err
		}
	}
	return nil
}
