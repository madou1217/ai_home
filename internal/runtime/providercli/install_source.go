package providercli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/madou1217/ai_home/internal/runtime/codexruntime"
	"github.com/madou1217/ai_home/internal/runtime/toolkit/installsource"
)

func (resolver binaryResolver) toolkitCLIPath(provider, home string) (string, bool, error) {
	if resolver.skipInstallSource || provider == "" {
		return "", false, nil
	}
	if home == "" && resolver.lookupEnv != nil {
		home, _ = resolver.lookupEnv("AIH_HOST_HOME")
	}
	choice, err := installsource.Read(home, provider, "cli")
	if err != nil || choice == nil {
		return "", false, err
	}
	if provider == "codex" && choice.Method == "aih-npm" {
		path, _, err := codexruntime.Current(home)
		if err != nil {
			return "", true, &CodexBinaryError{Code: CodeCodexManagedRuntimeInvalid, Message: "已选择的 Codex 托管安装需要修复", Action: "repair_managed_runtime", cause: err}
		}
		if path == "" {
			return "", true, codexOfficialCLIMissing("")
		}
		return path, true, nil
	}
	path, err := choice.ExistingPath()
	if err != nil {
		if provider == "codex" {
			return "", true, &CodexBinaryError{Code: CodeCodexOfficialCLIMissing, Message: "已选择的 Codex 安装来源不可用：" + choice.Method, Path: choice.Path, Action: "select_install_source", cause: err}
		}
		return "", true, errors.Join(ErrProviderBinaryNotFound, err)
	}
	if !executableFile(path) {
		return "", true, fmt.Errorf("%w: %s", ErrProviderBinaryNotFound, path)
	}
	return path, true, nil
}

func (resolver binaryResolver) checkToolkitOverride(path string, err error, override string, configured bool) (string, error) {
	if err != nil || !configured {
		return path, err
	}
	resolved, err := resolver.lookPath(override)
	if err == nil {
		a, ea := os.Stat(resolved)
		b, eb := os.Stat(path)
		if ea == nil && eb == nil && os.SameFile(a, b) {
			return path, nil
		}
	}
	if filepath.Clean(resolved) == filepath.Clean(path) && err == nil {
		return path, nil
	}
	return "", fmt.Errorf("显式程序路径与 Toolkit 选定的安装来源冲突：%s", path)
}
