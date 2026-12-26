package main

import (
	"archive/tar"
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"time"

	"github.com/ulikunitz/xz"
)

//go:embed payload.tar.xz
var payload []byte

const (
	bundleVersion = "__AIH_BUNDLE_VERSION__"
	bundleTarget  = "__AIH_BUNDLE_TARGET__"
	payloadSHA    = "__AIH_PAYLOAD_SHA__"
	markerName    = ".aih-package.json"
)

type marker struct {
	Version string `json:"version"`
	Target  string `json:"target"`
	SHA256  string `json:"sha256"`
}

func main() {
	prepareConsole()
	// Docker 在 ARM 上用 QEMU 跑 amd64 时，Go 的 GC 会触发
	// "marked free object in span" 崩溃；解包是一次性的 I/O 密集型操作，
	// 峰值内存只有载荷本身的大小，关掉 GC 不会造成压力。
	runtime.GOMAXPROCS(1)
	debug.SetGCPercent(-1)
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "[aih] 启动失败: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	if err := loadInstalledBinding(); err != nil {
		return err
	}

	dest, err := destination()
	if err != nil {
		return err
	}
	if os.Getenv("AIH_PKG_FORCE_EXTRACT") == "1" {
		_ = os.RemoveAll(dest)
	}
	if !markerMatches(dest) {
		if variant := existingVariant(dest); variant != "" {
			dest = variant
		}
	}
	if !markerMatches(dest) {
		if err := extractWithLock(dest); err != nil {
			// 目录里的服务二进制可能正被运行中的服务占用，删除会失败。
			// 换一个仍然符合 pkg 目录命名规则的同版本目录解包（末尾追加
			// 十六进制 PID），安装成功后的 GC 会回收旧目录。
			alternate := alternateDestination(dest)
			if alternateErr := extractWithLock(alternate); alternateErr != nil {
				return err
			}
			dest = alternate
		}
	}
	if os.Getenv("AIH_PKG_EXTRACT_ONLY") == "1" {
		fmt.Println(dest)
		return nil
	}
	if len(os.Args) == 1 {
		os.Args = append(os.Args, "install")
	}
	return launch(dest)
}

// existingVariant 查找同一次解包失败后留下的备用目录（base+十六进制后缀）。
func existingVariant(dest string) string {
	parent := filepath.Dir(dest)
	base := filepath.Base(dest)
	matches, err := filepath.Glob(filepath.Join(parent, base+"*"))
	if err != nil {
		return ""
	}
	for _, candidate := range matches {
		if candidate == dest || !markerMatches(candidate) {
			continue
		}
		return candidate
	}
	return ""
}

// alternateDestination 生成仍匹配 pkg 目录命名规则（末尾为十六进制）的备用目录。
func alternateDestination(dest string) string {
	return fmt.Sprintf("%s%x", dest, os.Getpid())
}

func destination() (string, error) {
	root := strings.TrimSpace(os.Getenv("AIH_PKG_DIR"))
	if root == "" {
		if aiHome := strings.TrimSpace(os.Getenv("AIH_HOME_DIR")); aiHome != "" {
			root = filepath.Join(aiHome, "pkg")
		} else {
			home, err := os.UserHomeDir()
			if err != nil {
				return "", fmt.Errorf("无法确定用户目录: %w", err)
			}
			root = filepath.Join(home, ".ai_home", "pkg")
		}
	}
	short := payloadSHA
	if len(short) > 8 {
		short = short[:8]
	}
	return filepath.Join(root, fmt.Sprintf("%s-%s-%s", bundleVersion, bundleTarget, short)), nil
}

func markerMatches(dest string) bool {
	data, err := os.ReadFile(filepath.Join(dest, markerName))
	if err != nil {
		return false
	}
	var found marker
	if err := json.Unmarshal(data, &found); err != nil {
		return false
	}
	if found.Version != bundleVersion || found.Target != bundleTarget || found.SHA256 != payloadSHA {
		return false
	}
	cliName := "aih-go"
	if strings.HasPrefix(bundleTarget, "win32-") {
		cliName += ".exe"
	}
	_, err = os.Stat(filepath.Join(dest, "bin", "native", bundleTarget, cliName))
	return err == nil
}

func extractWithLock(dest string) error {
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	unlock, err := acquireLock(dest + ".lock")
	if err != nil {
		return err
	}
	defer unlock()
	if markerMatches(dest) {
		return nil
	}
	fmt.Fprintf(os.Stderr, "[aih] 首次运行，正在解包到 %s ...\n", dest)
	staging, err := os.MkdirTemp(filepath.Dir(dest), ".aih-extract-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(staging)

	xzReader, err := xz.NewReader(bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("内嵌安装包损坏: %w", err)
	}
	reader := tar.NewReader(xzReader)
	for {
		header, nextErr := reader.Next()
		if errors.Is(nextErr, io.EOF) {
			break
		}
		if nextErr != nil {
			return fmt.Errorf("内嵌安装包损坏: %w", nextErr)
		}
		name := path.Clean(strings.TrimPrefix(header.Name, "./"))
		if name == "." || name == "" {
			continue
		}
		if strings.HasPrefix(name, "../") || path.IsAbs(name) {
			return fmt.Errorf("安装包包含非法路径: %s", header.Name)
		}
		target := filepath.Join(staging, filepath.FromSlash(name))
		if !strings.HasPrefix(target, staging+string(os.PathSeparator)) && target != staging {
			return fmt.Errorf("安装包包含越界路径: %s", header.Name)
		}
		mode := os.FileMode(header.Mode) & os.ModePerm
		if mode == 0 {
			if header.Typeflag == tar.TypeDir {
				mode = 0o755
			} else {
				mode = 0o644
			}
		}
		if header.Typeflag == tar.TypeDir {
			if err := os.MkdirAll(target, mode); err != nil {
				return err
			}
			continue
		}
		if header.Typeflag != tar.TypeReg && header.Typeflag != tar.TypeRegA {
			return fmt.Errorf("安装包包含不支持的条目类型: %s", header.Name)
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		output, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(output, reader)
		closeErr := output.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
		if mode&0o111 != 0 {
			_ = os.Chmod(target, mode)
		}
	}
	if err := writeMarker(staging); err != nil {
		return err
	}
	if err := os.RemoveAll(dest); err != nil {
		return err
	}
	deadline := time.Now().Add(20 * time.Second)
	for {
		if err := os.Rename(staging, dest); err != nil {
			if markerMatches(dest) {
				return nil
			}
			// Windows scanners may briefly hold a freshly extracted executable.
			// Do not delete/re-extract or weaken validation; retry publication of
			// this invocation's complete private directory for a bounded period.
			if runtime.GOOS == "windows" && os.IsPermission(err) && time.Now().Before(deadline) {
				time.Sleep(250 * time.Millisecond)
				continue
			}
			return err
		}
		return nil
	}
}

func writeMarker(directory string) error {
	data, err := json.MarshalIndent(marker{Version: bundleVersion, Target: bundleTarget, SHA256: payloadSHA}, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return os.WriteFile(filepath.Join(directory, markerName), data, 0o644)
}

func acquireLock(lockPath string) (func(), error) {
	deadline := time.Now().Add(120 * time.Second)
	for {
		if err := os.Mkdir(lockPath, 0o700); err == nil {
			_ = os.WriteFile(filepath.Join(lockPath, "pid"), []byte(fmt.Sprintf("%d\n", os.Getpid())), 0o600)
			return func() { _ = os.RemoveAll(lockPath) }, nil
		} else if !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		if info, err := os.Stat(lockPath); err == nil && time.Since(info.ModTime()) > 10*time.Minute {
			_ = os.RemoveAll(lockPath)
			continue
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("等待其它 aih 进程解包超时: %s", lockPath)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func packageEnv(dest string) []string {
	exe, err := os.Executable()
	if err == nil {
		exe = filepath.Clean(exe)
	}
	runtimeDir := filepath.Join(dest, "runtime")
	nodeDir := filepath.Join(runtimeDir, "bin")
	if _, statErr := os.Stat(nodeDir); statErr != nil {
		nodeDir = runtimeDir
	}
	env := os.Environ()
	env = setEnv(env, "AIH_PACKAGED", "1")
	env = setEnv(env, "AIH_PACKAGE_ROOT", dest)
	if exe != "" {
		env = setEnv(env, "AIH_EXECUTABLE", exe)
	}
	current := os.Getenv("PATH")
	if current == "" {
		env = setEnv(env, "PATH", nodeDir)
	} else {
		env = setEnv(env, "PATH", nodeDir+string(os.PathListSeparator)+current)
	}
	return env
}

func setEnv(env []string, key, value string) []string {
	prefix := key + "="
	for index, entry := range env {
		if strings.HasPrefix(entry, prefix) {
			env[index] = prefix + value
			return env
		}
	}
	return append(env, prefix+value)
}

// An installed command may select a non-default data directory. Its private
// sibling binding makes that choice survive a new terminal without requiring
// users to manage environment variables or database locations.
func loadInstalledBinding() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	raw, err := os.ReadFile(exe + ".package.json")
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var binding struct {
		Version     int    `json:"version"`
		Home        string `json:"home"`
		PackageRoot string `json:"packageRoot"`
	}
	if len(raw) > 16384 || json.Unmarshal(raw, &binding) != nil || binding.Version != 1 || !filepath.IsAbs(binding.Home) || !filepath.IsAbs(binding.PackageRoot) {
		return errors.New("安装资源记录无效")
	}
	root, err := filepath.EvalSymlinks(binding.PackageRoot)
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(filepath.Join(binding.Home, "pkg"), root)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) || filepath.IsAbs(rel) {
		return errors.New("安装资源不在已管理目录")
	}
	if strings.TrimSpace(os.Getenv("AIH_HOME_DIR")) == "" {
		return os.Setenv("AIH_HOME_DIR", binding.Home)
	}
	return nil
}
