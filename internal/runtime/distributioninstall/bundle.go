package distributioninstall

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/madou1217/ai_home/internal/runtime/desktopbuild"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
)

var versionPattern = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(?:-[A-Za-z0-9.-]+)?$`)

func Target() string {
	platform := runtime.GOOS
	if platform == "windows" {
		platform = "win32"
	}
	arch := runtime.GOARCH
	if arch == "amd64" {
		arch = "x64"
	}
	return platform + "-" + arch
}
func ReadBuild(root string) (Build, error) {
	var b Build
	raw, err := os.ReadFile(filepath.Join(root, "BUILD_INFO.json"))
	if err != nil {
		return b, errors.New("请使用完整的 AIH 发行包安装或更新")
	}
	if len(raw) > 64*1024 || json.Unmarshal(raw, &b) != nil || b.Name != "ai-home" || !versionPattern.MatchString(b.Version) || b.Target != Target() || !b.BundledUI {
		return b, errors.New("安装包不适用于当前平台或缺少发行信息")
	}
	expected := filepath.Join("bin", "native", b.Target, "aih-server")
	if runtime.GOOS == "windows" {
		expected += ".exe"
	}
	if filepath.Clean(filepath.FromSlash(b.GoCore.Binary)) != expected {
		return b, errors.New("安装包原生组件路径无效")
	}
	hash, err := hashFile(filepath.Join(root, expected))
	if err != nil || hash != b.GoCore.SHA256 {
		return b, errors.New("安装包完整性校验失败，请重新下载")
	}
	// The native CLI is the installed command entry point. Its pin is already
	// emitted by the release builder; existence alone is not integrity.
	cli := filepath.Join(filepath.Dir(expected), "aih-go")
	if runtime.GOOS == "windows" {
		cli += ".exe"
	}
	if filepath.Clean(filepath.FromSlash(b.GoCore.CLI.Binary)) != cli {
		return b, errors.New("安装包原生 CLI 路径无效或缺少校验信息")
	}
	cliPath := filepath.Join(root, cli)
	if info, e := os.Lstat(cliPath); e != nil || !info.Mode().IsRegular() {
		return b, errors.New("安装包原生 CLI 必须是常规文件")
	}
	cliHash, err := hashFile(cliPath)
	if err != nil || cliHash != b.GoCore.CLI.SHA256 {
		return b, errors.New("原生 CLI 完整性校验失败，请重新下载")
	}
	// A desktop release must contain its prebuilt native helper.
	if runtime.GOOS == "darwin" {
		arch := runtime.GOARCH
		if arch == "amd64" {
			arch = "x64"
		}
		if _, _, err := desktopbuild.VerifyMacDistribution(context.Background(), root, arch); err != nil {
			return b, err
		}
	}

	if runtime.GOOS == "linux" || runtime.GOOS == "windows" {
		name := "aih-launch-ui"
		if runtime.GOOS == "windows" {
			name = "aih-translation.exe"
		}
		rel := filepath.Join("bin", "native", b.Target, name)
		if filepath.Clean(filepath.FromSlash(b.GoCore.Launcher.Binary)) != rel {
			return b, errors.New("安装包缺少预编译启动器")
		}
		sum, e := hashFile(filepath.Join(root, rel))
		if e != nil || sum != b.GoCore.Launcher.SHA256 {
			return b, errors.New("启动器完整性校验失败")
		}
	}
	if runtime.GOOS == "windows" {
		rel := filepath.Join("bin", "native", b.Target, "webview2-runtime.exe")
		if filepath.Clean(filepath.FromSlash(b.GoCore.WebView2.Binary)) != rel {
			return b, errors.New("安装包缺少 WebView2 离线运行库安装器")
		}
		sum, e := hashFile(filepath.Join(root, rel))
		if e != nil || sum != b.GoCore.WebView2.SHA256 {
			return b, errors.New("WebView2 安装器完整性校验失败")
		}
	}
	if _, err := os.Stat(filepath.Join(root, "web/dist/index.html")); err != nil {
		return b, errors.New("安装包缺少运行资源")
	}
	return b, nil
}
func bundleNode(root string) string {
	if runtime.GOOS == "windows" {
		return filepath.Join(root, "runtime", "node.exe")
	}
	return filepath.Join(root, "runtime", "bin", "node")
}
func bundleServer(root string) string {
	path := filepath.Join(root, "bin", "native", Target(), "aih-server")
	if runtime.GOOS == "windows" {
		path += ".exe"
	}
	return path
}
