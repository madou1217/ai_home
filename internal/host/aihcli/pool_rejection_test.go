package aihcli

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/madou1217/ai_home/application/providerlaunch"
	"github.com/madou1217/ai_home/core/providers"
	"github.com/madou1217/ai_home/internal/runtime/providercli"
)

type poolTestPlanner struct {
	calls int
	err   error
}

func (p *poolTestPlanner) Plan(
	_ context.Context,
	_ providerlaunch.LaunchIntent,
	_ providerlaunch.GatewayEndpoint,
) (providerlaunch.LaunchPlan, error) {
	p.calls++
	return providerlaunch.LaunchPlan{}, p.err
}

type poolTestRunner struct {
	calls int
}

func (r *poolTestRunner) Run(
	_ context.Context,
	_ providerlaunch.LaunchPlan,
	_ []string,
) error {
	r.calls++
	return nil
}

func (r *poolTestRunner) RunWithOptions(
	_ context.Context,
	_ providerlaunch.LaunchPlan,
	_ []string,
	_ providercli.RunOptions,
) error {
	r.calls++
	return nil
}

func newPoolPromptApp(
	t *testing.T,
	interactive bool,
	input string,
	strategies ...string,
) (*App, *bytes.Buffer, *poolTestPlanner, *poolTestRunner) {
	t.Helper()
	catalog, err := providers.NewCatalog(providers.BuiltinManifest())
	if err != nil {
		t.Fatalf("创建 Provider Catalog 失败: %v", err)
	}
	stderr := &bytes.Buffer{}
	planner := &poolTestPlanner{}
	runner := &poolTestRunner{}
	gatewayCLIProviders := make(map[string]bool, len(strategies))
	for _, providerID := range strategies {
		gatewayCLIProviders[providerID] = true
	}
	app := &App{
		catalog:             catalog,
		planner:             planner,
		runner:              runner,
		gatewayCLIProviders: gatewayCLIProviders,
		stdin:               strings.NewReader(input),
		interactive:         interactive,
		stderr:              stderr,
	}
	return app, stderr, planner, runner
}

func unsupportedNativePoolProviders(t *testing.T) []string {
	t.Helper()
	catalog, err := providers.NewCatalog(providers.BuiltinManifest())
	if err != nil {
		t.Fatalf("创建 Provider Catalog 失败: %v", err)
	}
	var providersWithoutPool []string
	for _, definition := range catalog.List() {
		if !supportedNativeCLIProvider(definition.ID) {
			continue
		}
		if catalog.Supports(definition.ID, providers.CapabilityGatewayProfile) {
			continue
		}
		providersWithoutPool = append(providersWithoutPool, definition.ID)
	}
	if len(providersWithoutPool) == 0 {
		t.Fatal("没有找到不支持 pool 的原生 Provider")
	}
	return providersWithoutPool
}

func TestExplicitPoolRejectedForProvidersWithoutGatewayProfile(t *testing.T) {
	for _, providerID := range unsupportedNativePoolProviders(t) {
		t.Run(providerID, func(t *testing.T) {
			app, _, planner, runner := newPoolPromptApp(t, false, "", providerID)
			err := app.Run(context.Background(), providerID, []string{"pool"}, GatewayConfig{})
			if err == nil {
				t.Fatal("不支持 pool 的 Provider 应返回错误")
			}
			if !strings.Contains(err.Error(), "不支持 pool / BYOK 网关模式") {
				t.Fatalf("错误信息缺少明确的不支持说明: %v", err)
			}
			if !strings.Contains(err.Error(), "已阻断启动") {
				t.Fatalf("错误信息缺少短路阻断说明: %v", err)
			}
			if planner.calls != 0 || runner.calls != 0 {
				t.Fatalf("阻断后不应进入规划或启动: planner=%d runner=%d", planner.calls, runner.calls)
			}
		})
	}
}

func TestUnsupportedPoolInteractiveNoCancels(t *testing.T) {
	app, stderr, planner, runner := newPoolPromptApp(t, true, "n\n")
	if err := app.Run(context.Background(), "agy", []string{"pool"}, GatewayConfig{}); err != nil {
		t.Fatalf("用户取消不应返回错误: %v", err)
	}
	output := stderr.String()
	for _, want := range []string{
		"Antigravity 不支持 pool / BYOK 网关模式",
		"已阻断本次启动",
		"是否切换到账号模式？[Y/n]",
		"已取消启动",
	} {
		if !strings.Contains(output, want) {
			t.Fatalf("交互输出缺少 %q：%q", want, output)
		}
	}
	if planner.calls != 0 || runner.calls != 0 {
		t.Fatalf("取消后不应规划或启动: planner=%d runner=%d", planner.calls, runner.calls)
	}
}

func TestUnsupportedPoolInteractiveDefaultSwitchesToAccountMode(t *testing.T) {
	for _, input := range []string{"\n", "y\n"} {
		t.Run(strings.TrimSpace(input)+"-default", func(t *testing.T) {
			app, stderr, planner, runner := newPoolPromptApp(t, true, input)
			err := app.Run(context.Background(), "agy", []string{"pool"}, GatewayConfig{})
			if err == nil || !strings.Contains(err.Error(), "没有可用账号") {
				t.Fatalf("确认切换后应进入账号模式并因无账号失败，实际: %v", err)
			}
			output := stderr.String()
			if !strings.Contains(output, "是否切换到账号模式？[Y/n]") {
				t.Fatalf("缺少切换提示：%q", output)
			}
			if strings.Contains(output, "已取消启动") {
				t.Fatalf("确认切换不应打印取消：%q", output)
			}
			if planner.calls != 0 || runner.calls != 0 {
				t.Fatalf("账号模式缺号时不应进入网关规划或启动: planner=%d runner=%d", planner.calls, runner.calls)
			}
		})
	}
}

func TestUnsupportedPoolNonInteractiveDoesNotPrompt(t *testing.T) {
	app, stderr, planner, runner := newPoolPromptApp(t, false, "y\n")
	err := app.Run(context.Background(), "kimi", []string{"pool"}, GatewayConfig{})
	if err == nil || !strings.Contains(err.Error(), "不支持 pool / BYOK 网关模式") {
		t.Fatalf("非交互应直接返回明确错误，实际: %v", err)
	}
	if strings.Contains(stderr.String(), "是否切换到账号模式") {
		t.Fatalf("非交互不应输出交互提示：%q", stderr.String())
	}
	if planner.calls != 0 || runner.calls != 0 {
		t.Fatalf("阻断后不应规划或启动: planner=%d runner=%d", planner.calls, runner.calls)
	}
}

func TestSupportedExplicitPoolReachesGatewayPlanner(t *testing.T) {
	sentinel := errors.New("planner sentinel")
	app, _, planner, runner := newPoolPromptApp(t, false, "", "codebuddy")
	planner.err = sentinel
	err := app.Run(context.Background(), "codebuddy", []string{"pool"}, GatewayConfig{
		BaseURL:   "http://127.0.0.1:1",
		ClientKey: "0123456789abcdef0123456789abcdef",
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("支持下 pool 的 Provider 应进入 Gateway 规划，实际: %v", err)
	}
	if planner.calls != 1 {
		t.Fatalf("应调用一次 Gateway 规划: %d", planner.calls)
	}
	if runner.calls != 0 {
		t.Fatalf("规划失败不应启动: %d", runner.calls)
	}
}

func TestSupportsGatewayPoolRequiresContractAndStrategy(t *testing.T) {
	app, _, _, _ := newPoolPromptApp(t, false, "", "codebuddy", "kimi")
	if !app.supportsGatewayPool("codebuddy") {
		t.Fatal("codebuddy 同时具备合同声明与策略时应支持 pool")
	}
	if app.supportsGatewayPool("kimi") {
		t.Fatal("kimi 没有合同声明时不应支持 pool")
	}
	if app.supportsGatewayPool("opencode") {
		t.Fatal("opencode 在该组合根没有注册网关策略时不应放行")
	}
	app2, _, _, _ := newPoolPromptApp(t, false, "", "kimi")
	if app2.supportsGatewayPool("kimi") {
		t.Fatal("缺少合同 gateway_profile 时即使注册了策略也不应放行")
	}
}

type failingReader struct {
	err error
}

func (r failingReader) Read([]byte) (int, error) { return 0, r.err }

func TestRejectUnsupportedPoolHandlesNilStderr(t *testing.T) {
	app, _, planner, runner := newPoolPromptApp(t, false, "")
	app.stderr = nil
	err := app.rejectUnsupportedPool(context.Background(), "agy", []string{"pool"}, GatewayConfig{}, false)
	if err == nil || !strings.Contains(err.Error(), "不支持 pool / BYOK 网关模式") {
		t.Fatalf("stderr 为 nil 时仍应返回明确错误: %v", err)
	}
	if planner.calls != 0 || runner.calls != 0 {
		t.Fatalf("不应规划或启动: planner=%d runner=%d", planner.calls, runner.calls)
	}
}

func TestRejectUnsupportedPoolReadError(t *testing.T) {
	app, stderr, planner, runner := newPoolPromptApp(t, true, "")
	app.stdin = failingReader{err: errors.New("stdin broken")}
	err := app.rejectUnsupportedPool(context.Background(), "agy", []string{"pool"}, GatewayConfig{}, false)
	if err == nil || !strings.Contains(err.Error(), "读取选择失败") {
		t.Fatalf("读取交互输入失败应明确返回错误: %v", err)
	}
	if !strings.Contains(stderr.String(), "是否切换到账号模式？[Y/n]") {
		t.Fatalf("读取失败前应已打印提示: %q", stderr.String())
	}
	if planner.calls != 0 || runner.calls != 0 {
		t.Fatalf("不应规划或启动: planner=%d runner=%d", planner.calls, runner.calls)
	}
}
