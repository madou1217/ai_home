// Package clilaunch 把 ZCode 凭据转换为官方 CLI 的启动描述。
//
// 官方 CLI 0.18.x 从账号沙箱的 `.zcode/v2/credentials.json` 与
// `.zcode/v2/provider_config.json` 读取 OAuth/API Key 模型配置，不再依赖旧版
// ZCODE_API_KEY/ZCODE_BASE_URL 环境变量（后者是产品服务端点）。因此 OAuth 与
// API Key 两种账号都走账号沙箱投影：HOME 与 ZCODE_DATA_BASE_DIR 指向投影根，
// 并显式传入 ZCODE_CREDENTIAL_SECRET 让客户端按受控 env 来源读写 v2 凭据库。
package clilaunch

import (
	"errors"
	"fmt"
	"strings"

	accountapp "github.com/madou1217/ai_home/application/accounts"
	"github.com/madou1217/ai_home/application/providerlaunch"
	accountcore "github.com/madou1217/ai_home/core/accounts"
	zcodestorage "github.com/madou1217/ai_home/internal/adapters/providerstorage/zcode"
)

const (
	providerID = "zcode"
	binaryName = "zcode"
)

var (
	// ErrInvalidBinding 表示凭据未绑定到有效 ZCode 账号。
	ErrInvalidBinding = errors.New("ZCode CLI 启动凭据绑定无效")
	// ErrUnsupportedCredential 表示凭据不是 ZCode 支持的认证类型。
	ErrUnsupportedCredential = errors.New("ZCode CLI 启动凭据类型不受支持")
	// ErrBuildLaunchContext 表示凭据无法编码成安全的启动描述。
	ErrBuildLaunchContext = errors.New("ZCode CLI 启动描述构建失败")
)

// inheritedCredentialKeys 是宿主上可能改变 ZCode 身份/接入点/配置根的变量；
// 每次启动都清掉，避免宿主 Desktop/开发环境的值串进账号沙箱。
var inheritedCredentialKeys = []string{
	"ZCODE_API_KEY",
	"ZCODE_BASE_URL",
	"ZCODE_DATA_BASE_DIR",
	"ZCODE_CREDENTIAL_SECRET",
	"ZCODE_CREDENTIAL_SECRET_FILE",
	"ZCODE_CREDENTIALS_FILE",
	"ZCODE_PERSONAL_PROVIDER_CONFIG_FILE",
	"ZCODE_MODEL",
}

// Strategy 是 ZCode 的无状态启动策略。
type Strategy struct{}

var _ providerlaunch.Strategy = (*Strategy)(nil)

// NewStrategy 创建 ZCode 启动策略。
func NewStrategy() *Strategy {
	return &Strategy{}
}

// ProviderID 返回策略唯一支持的 Provider。
func (*Strategy) ProviderID() string { return providerID }

// Build 生成伪 HOME 投影（OAuth）或共享配置 + API Key 注入。
func (*Strategy) Build(
	binding accountapp.CredentialBinding,
) (providerlaunch.StrategyResult, error) {
	if !binding.IsValid() ||
		binding.ProviderID() != providerID ||
		!binding.AccountRef().IsValid() {
		return providerlaunch.StrategyResult{}, ErrInvalidBinding
	}
	switch credential := binding.Credential().(type) {
	case *accountcore.NativeCredential:
		if credential == nil ||
			credential.ProviderID() != providerID ||
			!strings.EqualFold(credential.AuthKind(), "oauth") {
			return providerlaunch.StrategyResult{}, ErrUnsupportedCredential
		}
		return buildOAuth()
	case *accountcore.StaticAPIKeyAuth:
		if credential == nil || credential.ProviderID() != providerID {
			return providerlaunch.StrategyResult{}, ErrUnsupportedCredential
		}
		return buildAPIKey(credential)
	default:
		return providerlaunch.StrategyResult{}, ErrUnsupportedCredential
	}
}

// buildOAuth 让官方 CLI 读取账号沙箱里的凭据库，并显式携带宿主派生密钥。
func buildOAuth() (providerlaunch.StrategyResult, error) {
	projection, err := providerlaunch.NewProjectionDirective(
		providerID,
		providerlaunch.ProjectionModeFakeHome,
	)
	if err != nil {
		return providerlaunch.StrategyResult{}, fmt.Errorf("%w: 投影指令无效", ErrBuildLaunchContext)
	}
	values := map[string]string{
		"ZCODE_CREDENTIAL_SECRET": zcodestorage.ResolveHostSecret(),
	}
	unset := make([]string, 0, len(inheritedCredentialKeys))
	for _, key := range inheritedCredentialKeys {
		if _, set := values[key]; !set {
			unset = append(unset, key)
		}
	}
	environment, err := providerlaunch.NewEnvironmentPatch(values, unset)
	if err != nil {
		return providerlaunch.StrategyResult{}, fmt.Errorf("%w: 环境补丁无效", ErrBuildLaunchContext)
	}
	descriptor, err := providerlaunch.NewCredentialDescriptor("oauth", "refreshable")
	if err != nil {
		return providerlaunch.StrategyResult{}, fmt.Errorf("%w: 凭据摘要无效", ErrBuildLaunchContext)
	}
	return providerlaunch.NewStrategyResult(providerlaunch.StrategyResultInput{
		ProviderID:  providerID,
		Binary:      binaryName,
		Environment: environment,
		Runtime:     providerlaunch.NewDirectProcessRuntime(),
		Projection:  projection,
		Credential:  descriptor,
	})
}

// buildAPIKey 用账号沙箱里的 provider_config.json 承载模型接入点与 API Key。
// 官方 0.18.x 不把 ZCODE_API_KEY/ZCODE_BASE_URL 当作通用模型配置入口。
func buildAPIKey(
	credential *accountcore.StaticAPIKeyAuth,
) (providerlaunch.StrategyResult, error) {
	projection, err := providerlaunch.NewProjectionDirective(
		providerID,
		providerlaunch.ProjectionModeFakeHome,
	)
	if err != nil {
		return providerlaunch.StrategyResult{}, fmt.Errorf("%w: 投影指令无效", ErrBuildLaunchContext)
	}
	values := map[string]string{
		"ZCODE_CREDENTIAL_SECRET": zcodestorage.ResolveHostSecret(),
	}
	unset := make([]string, 0, len(inheritedCredentialKeys))
	for _, key := range inheritedCredentialKeys {
		if _, set := values[key]; !set {
			unset = append(unset, key)
		}
	}
	environment, err := providerlaunch.NewEnvironmentPatch(values, unset)
	if err != nil {
		return providerlaunch.StrategyResult{}, fmt.Errorf("%w: API Key 环境无效", ErrBuildLaunchContext)
	}
	descriptor, err := providerlaunch.NewCredentialDescriptor(accountcore.StaticAPIKeyAuthKind, "")
	if err != nil {
		return providerlaunch.StrategyResult{}, fmt.Errorf("%w: API Key 摘要无效", ErrBuildLaunchContext)
	}
	return providerlaunch.NewStrategyResult(providerlaunch.StrategyResultInput{
		ProviderID:  providerID,
		Binary:      binaryName,
		Environment: environment,
		Runtime:     providerlaunch.NewDirectProcessRuntime(),
		Projection:  projection,
		Credential:  descriptor,
	})
}
