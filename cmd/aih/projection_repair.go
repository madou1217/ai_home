package main

import (
	"os"
	"path/filepath"
	"strings"

	accountapp "github.com/madou1217/ai_home/application/accountprojection"
	"github.com/madou1217/ai_home/application/providerruntime"
	"github.com/madou1217/ai_home/internal/runtime/accountprojection"
)

// repairProviderProjectionTargets 在进入已有会话或启动 Provider 前做一次
// 投影结构自愈：宿主共享目录被外部删除后，投影里的托管链接会悬空，活着的
// CLI 自己 MkdirAll 会拿到 file exists。这里只重建空目录，不碰凭据与数据。
func repairProviderProjectionTargets(providerID string, runtime commandRuntime) {
	policy, ok := providerHomePolicy(providerID)
	if !ok || policy.Mode != accountapp.ModeFakeHome {
		return
	}
	aiHomeDir, err := resolveAIHomeDir(runtime)
	if err != nil || strings.TrimSpace(aiHomeDir) == "" {
		return
	}
	hostHome := strings.TrimSpace(readEnv(runtime.lookupEnv, "AIH_HOST_HOME"))
	if hostHome == "" {
		hostHome, _ = runtime.userHomeDir()
	}
	if strings.TrimSpace(hostHome) == "" {
		return
	}
	base := filepath.Join(
		aiHomeDir, "run", "auth-projections", providerruntime.NormalizeProvider(providerID),
	)
	entries, err := os.ReadDir(base)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		root := providerruntime.ResolveCLIAuthProjectionDir(filepath.Join(base, entry.Name()), providerID)
		// 自愈失败不能挡住进入会话：下次启动仍会走完整 Prepare。
		_ = accountprojection.EnsureProjectionTargets(policy, root, hostHome, aiHomeDir)
	}
}
