package codexruntime

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
)

// UninstallStandalone removes the vendor selection and its visible links.
// Previous releases and all other package roots are outside this operation.
func UninstallStandalone(entry, visibleBin string) error {
	payload, ok := ResolveStandaloneSelection(entry, "")
	if !ok || payload == "" {
		return errors.New("无法确认选定的 Codex 官方安装")
	}
	current := filepath.Dir(filepath.Dir(entry))
	root := filepath.Dir(current)
	release := filepath.Dir(filepath.Dir(payload))
	for _, dir := range []string{filepath.Dir(root), root, filepath.Join(root, "releases"), release} {
		info, err := os.Lstat(dir)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("无法确认官方发行目录 %s", dir)
		}
	}
	lock := filepath.Join(root, "install.lock")
	if info, err := os.Lstat(lock); err == nil && !info.Mode().IsRegular() {
		return errors.New("Codex 官方安装锁文件无效")
	}
	file, err := os.OpenFile(lock, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer file.Close()
	if err := lockExclusive(file); err != nil {
		return fmt.Errorf("Codex 官方安装器正在使用该实例：%w", err)
	}
	defer unlock(file)
	if runtime.GOOS != "windows" {
		// The POSIX installer falls back to a directory lock when the host
		// has neither lockf nor flock. Hold both forms for that host.
		dirLock := filepath.Join(root, "install.lock.d")
		if err := os.Mkdir(dirLock, 0700); err != nil {
			return fmt.Errorf("无法取得 Codex 官方安装锁：%w", err)
		}
		defer os.Remove(dirLock)
	}
	if live, _ := ResolveStandaloneSelection(entry, ""); !sameStandalonePath(live, payload) {
		return errors.New("Codex 官方安装已切换，请刷新后再试")
	}
	if err := requireUnusedStandalone(release); err != nil {
		return err
	}
	if err := validateStandaloneRemoval(release); err != nil {
		return err
	}

	// Block new launches at the release path, then check mapped files again.
	// Rename back if a process won the race, or any link cannot be detached.
	stage, err := os.MkdirTemp(root, ".uninstall-")
	if err != nil {
		return err
	}
	defer os.Remove(stage)
	quarantine := filepath.Join(stage, "release")
	if err := os.Rename(release, quarantine); err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_ = os.Rename(quarantine, release)
		}
	}()
	if err := requireUnusedStandalone(quarantine); err != nil {
		return err
	}
	// Only the literal links created by the official installer belong to it.
	// AIH hooks, third-party shims and user-created files do not.
	links := []string{current}
	if filepath.IsAbs(visibleBin) {
		if runtime.GOOS == "windows" {
			if linkPointsTo(visibleBin, filepath.Join(current, "bin")) {
				links = append(links, visibleBin)
			}
		} else {
			for _, name := range []string{"codex", "codex-code-mode-host"} {
				path := filepath.Join(visibleBin, name)
				if linkPointsTo(path, filepath.Join(current, "bin", name)) || name == "codex" && linkPointsTo(path, filepath.Join(current, name)) {
					links = append(links, path)
				}
			}
		}
	}
	type detachedLink struct{ original, detached string }
	var detached []detachedLink
	defer func() {
		if !committed {
			for i := len(detached) - 1; i >= 0; i-- {
				_ = os.Rename(detached[i].detached, detached[i].original)
			}
		}
	}()
	for _, path := range links {
		dst := path + filepath.Base(stage)
		if _, err := os.Lstat(dst); !errors.Is(err, os.ErrNotExist) {
			return errors.New("官方卸载临时路径已占用")
		}
		if err := os.Rename(path, dst); err != nil {
			return err
		}
		detached = append(detached, detachedLink{path, dst})
	}
	committed = true
	for _, link := range detached {
		if err := os.Remove(link.detached); err != nil {
			return err
		}
	}
	return os.RemoveAll(quarantine)
}

func requireUnusedStandalone(release string) error {
	live, err := generationInUse(release)
	if err != nil {
		return fmt.Errorf("无法验证 Codex 官方安装是否仍在使用：%w", err)
	}
	if live {
		return errors.New("Codex 官方安装仍被运行中的会话使用，请在会话结束后卸载")
	}
	return nil
}

func linkPointsTo(link, target string) bool {
	value, err := os.Readlink(link)
	if err != nil {
		return false
	}
	if !filepath.IsAbs(value) {
		value = filepath.Join(filepath.Dir(link), value)
	}
	return sameStandalonePath(value, target)
}

// A package release may contain resources in addition to its executable. A
// foreign top-level entry, nested link/reparse point or mount is not owned.
func validateStandaloneRemoval(release string) error {
	volume, err := standaloneVolume(release)
	if err != nil {
		return err
	}
	return filepath.WalkDir(release, func(path string, entry os.DirEntry, err error) error {
		if err != nil || path == release {
			return err
		}
		name := entry.Name()
		if filepath.Dir(path) == release {
			switch name {
			case "bin", "codex-path", "codex-resources":
				if !entry.IsDir() {
					return fmt.Errorf("异常的官方资源目录 %s", path)
				}
			case "codex-package.json":
			case "codex":
				if linkPointsTo(path, filepath.Join(release, "bin", "codex")) {
					return nil
				}
				return fmt.Errorf("异常的官方入口 %s", path)
			default:
				return fmt.Errorf("官方发行目录内存在来源未知的文件 %s", path)
			}
		}
		if filepath.Dir(path) == filepath.Join(release, "bin") {
			switch name {
			case "codex", "codex.exe", "codex-exec-server", "codex-exec-server.exe", "codex-code-mode-host", "codex-code-mode-host.exe":
			default:
				return fmt.Errorf("官方发行目录内存在来源未知的入口 %s", path)
			}
		}
		if !entry.IsDir() && !entry.Type().IsRegular() {
			return fmt.Errorf("官方发行目录内存在未知文件类型 %s", path)
		}
		if entry.IsDir() {
			current, err := standaloneVolume(path)
			if err != nil {
				return err
			}
			if volume != current {
				return fmt.Errorf("官方发行目录内存在挂载点 %s", path)
			}
		}
		return nil
	})
}
