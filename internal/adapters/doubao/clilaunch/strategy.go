// Package clilaunch 把豆包账号凭据转换为官方 doubao-cli 的多账号隔离启动描述。
//
// 账号隔离由伪 HOME 投影（HOME + CFFIXED_USER_HOME + TMPDIR + 账号独立解锁钥匙串）
// 承接；启动前剥离可能污染账号边界的宿主 DOUBAO_* 变量。
package clilaunch

import (
	"errors"
	"fmt"

	accountapp "github.com/madou1217/ai_home/application/accounts"
	"github.com/madou1217/ai_home/application/providerlaunch"
	accountcore "github.com/madou1217/ai_home/core/accounts"
)

const (
	providerID = "doubao"
	binaryName = "doubao"
)

var (
	// ErrInvalidBinding 表示凭据未绑定到有效豆包账号。
	ErrInvalidBinding = errors.New("豆包 CLI 启动凭据绑定无效")
	// ErrUnsupportedCredential 表示凭据不是豆包支持的原生认证类型。
	ErrUnsupportedCredential = errors.New("豆包 CLI 启动凭据类型不受支持")
	// ErrBuildLaunchContext 表示无法构造安全的豆包 CLI 启动描述。
	ErrBuildLaunchContext = errors.New("豆包 CLI 启动描述构建失败")
)

var inheritedCredentialKeys = []string{
	"DOUBAO_USER_ID",
	"DOUBAO_CLI_EVAL_UID",
	"DOUBAO_CLI_EVAL_SESSION_ID",
}

// Strategy 是豆包的无状态 Native Direct CLI 启动策略。
type Strategy struct{}

var _ providerlaunch.Strategy = (*Strategy)(nil)

// NewStrategy 创建豆包 CLI 启动策略。
func NewStrategy() *Strategy { return &Strategy{} }

// ProviderID 返回策略唯一支持的 Provider。
func (*Strategy) ProviderID() string { return providerID }

// Build 生成伪 HOME 隔离投影（由 doubaostorage 注入 HOME/CFFIXED_USER_HOME/TMPDIR 与独立钥匙串）。
func (*Strategy) Build(
	binding accountapp.CredentialBinding,
) (providerlaunch.StrategyResult, error) {
	if !binding.IsValid() ||
		binding.ProviderID() != providerID ||
		!binding.AccountRef().IsValid() {
		return providerlaunch.StrategyResult{}, ErrInvalidBinding
	}
	native, ok := binding.Credential().(*accountcore.NativeCredential)
	if !ok || native == nil || native.ProviderID() != providerID {
		return providerlaunch.StrategyResult{}, ErrUnsupportedCredential
	}
	projection, err := providerlaunch.NewProjectionDirective(
		providerID,
		providerlaunch.ProjectionModeFakeHome,
	)
	if err != nil {
		return providerlaunch.StrategyResult{}, fmt.Errorf("%w: 投影指令无效", ErrBuildLaunchContext)
	}
	environment, err := providerlaunch.NewEnvironmentPatch(nil, inheritedCredentialKeys)
	if err != nil {
		return providerlaunch.StrategyResult{}, fmt.Errorf("%w: 环境补丁无效", ErrBuildLaunchContext)
	}
	descriptor, err := providerlaunch.NewCredentialDescriptor("oauth", "")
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
