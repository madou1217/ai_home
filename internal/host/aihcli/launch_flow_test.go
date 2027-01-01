package aihcli

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	_ "modernc.org/sqlite"

	"github.com/madou1217/ai_home/application/providerlaunch"
	"github.com/madou1217/ai_home/core/providers"
	"github.com/madou1217/ai_home/internal/adapters/codex/clilaunch"
	runtimeegress "github.com/madou1217/ai_home/internal/runtime/egress"
	"github.com/madou1217/ai_home/internal/runtime/providercli"
)

type flowTestPlanner struct {
	calls    int
	intent   providerlaunch.LaunchIntent
	endpoint providerlaunch.GatewayEndpoint
	err      error
}

func (p *flowTestPlanner) Plan(
	_ context.Context,
	intent providerlaunch.LaunchIntent,
	endpoint providerlaunch.GatewayEndpoint,
) (providerlaunch.LaunchPlan, error) {
	p.calls++
	p.intent = intent
	p.endpoint = endpoint
	return providerlaunch.LaunchPlan{}, p.err
}

type flowTestRunner struct {
	calls   int
	plan    providerlaunch.LaunchPlan
	args    []string
	options providercli.RunOptions
}

func (r *flowTestRunner) Run(
	_ context.Context,
	plan providerlaunch.LaunchPlan,
	arguments []string,
) error {
	r.calls++
	r.plan = plan
	r.args = append([]string(nil), arguments...)
	return nil
}

func (r *flowTestRunner) RunWithOptions(
	_ context.Context,
	plan providerlaunch.LaunchPlan,
	arguments []string,
	options providercli.RunOptions,
) error {
	r.calls++
	r.plan = plan
	r.args = append([]string(nil), arguments...)
	r.options = options
	return nil
}

func newFlowTestApp(
	t *testing.T,
	interactive bool,
	input string,
	strategies ...string,
) (*App, *bytes.Buffer, *flowTestPlanner, *flowTestRunner) {
	t.Helper()
	catalog, err := providers.NewCatalog(providers.BuiltinManifest())
	if err != nil {
		t.Fatalf("创建 Provider Catalog 失败: %v", err)
	}
	stderr := &bytes.Buffer{}
	planner := &flowTestPlanner{}
	runner := &flowTestRunner{}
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

const flowTestClientKey = "0123456789abcdef0123456789abcdef"

func TestRunNativeDirectExplicitAccountReachesPlanner(t *testing.T) {
	sentinel := errors.New("native planner sentinel")
	app, _, planner, runner := newFlowTestApp(t, false, "")
	planner.err = sentinel
	err := app.Run(context.Background(), "claude", []string{"2"}, GatewayConfig{})
	if !errors.Is(err, sentinel) {
		t.Fatalf("Native Direct 应进入规划器并透传错误，实际: %v", err)
	}
	if planner.calls != 1 {
		t.Fatalf("应调用一次规划器: %d", planner.calls)
	}
	if planner.intent.Mode() != providerlaunch.LaunchModeNativeDirect {
		t.Fatalf("mode=%s，期望 NativeDirect", planner.intent.Mode())
	}
	if planner.intent.ClientProviderID() != "claude" || planner.intent.RelayProviderID() != "claude" {
		t.Fatalf("Provider 不匹配: client=%s relay=%s", planner.intent.ClientProviderID(), planner.intent.RelayProviderID())
	}
	if !planner.intent.HasPinnedAccount() || planner.intent.CLIAccountID().Int64() != 2 {
		t.Fatalf("固定账号不匹配: pinned=%v id=%d", planner.intent.HasPinnedAccount(), planner.intent.CLIAccountID().Int64())
	}
	if runner.calls != 0 {
		t.Fatalf("规划失败不应启动: %d", runner.calls)
	}
}

func TestRunGatewayPinnedRelayReachesPlanner(t *testing.T) {
	sentinel := errors.New("gateway planner sentinel")
	app, _, planner, runner := newFlowTestApp(t, false, "", "claude")
	planner.err = sentinel
	err := app.Run(context.Background(), "claude", []string{"relay", "2"}, GatewayConfig{
		BaseURL:   "http://127.0.0.1:9527",
		ClientKey: flowTestClientKey,
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("显式 relay 应进入 Gateway 规划器并透传错误，实际: %v", err)
	}
	if planner.calls != 1 {
		t.Fatalf("应调用一次规划器: %d", planner.calls)
	}
	if planner.intent.Mode() != providerlaunch.LaunchModeGatewayRelay || !planner.intent.ExplicitGateway() {
		t.Fatalf("mode=%s explicit=%v，期望显式 GatewayRelay", planner.intent.Mode(), planner.intent.ExplicitGateway())
	}
	if !planner.intent.HasPinnedAccount() || planner.intent.CLIAccountID().Int64() != 2 {
		t.Fatalf("固定账号不匹配: pinned=%v id=%d", planner.intent.HasPinnedAccount(), planner.intent.CLIAccountID().Int64())
	}
	if planner.endpoint.BaseURL() != "http://127.0.0.1:9527" || planner.endpoint.RevealClientKey() != flowTestClientKey {
		t.Fatalf("Gateway Endpoint 不匹配: %s", planner.endpoint.String())
	}
	if runner.calls != 0 {
		t.Fatalf("规划失败不应启动: %d", runner.calls)
	}
}

func TestRunGatewayPoolInvalidEndpointStopsBeforePlanner(t *testing.T) {
	app, _, planner, runner := newFlowTestApp(t, false, "", "claude")
	err := app.Run(context.Background(), "claude", []string{"pool"}, GatewayConfig{})
	if err == nil || !strings.Contains(err.Error(), "Gateway 配置无效") {
		t.Fatalf("缺失 Gateway 配置应返回明确错误，实际: %v", err)
	}
	if planner.calls != 0 || runner.calls != 0 {
		t.Fatalf("Endpoint 无效不应规划或启动: planner=%d runner=%d", planner.calls, runner.calls)
	}
}

func TestRunBareLaunchResolvesAccountModeNotPool(t *testing.T) {
	app, _, planner, runner := newFlowTestApp(t, false, "", "claude")
	err := app.Run(context.Background(), "claude", nil, GatewayConfig{
		BaseURL:   "http://127.0.0.1:9527",
		ClientKey: flowTestClientKey,
	})
	if err == nil || !strings.Contains(err.Error(), "没有可用账号") || !strings.Contains(err.Error(), "裸启动不回落 pool") {
		t.Fatalf("裸启动应走账号模式并因无账号失败，实际: %v", err)
	}
	if planner.calls != 0 || runner.calls != 0 {
		t.Fatalf("裸启动缺号时不应进入网关规划或启动: planner=%d runner=%d", planner.calls, runner.calls)
	}
}

func TestRunInvalidLaunchIntentFailsBeforePlanner(t *testing.T) {
	app, _, planner, runner := newFlowTestApp(t, false, "", "claude")
	err := app.Run(context.Background(), "claude", []string{"pool", "2"}, GatewayConfig{
		BaseURL:   "http://127.0.0.1:9527",
		ClientKey: flowTestClientKey,
	})
	if err == nil || !strings.Contains(err.Error(), "解析 Provider CLI 命令失败") {
		t.Fatalf("非法 pool 账号组合应在解析阶段失败，实际: %v", err)
	}
	if planner.calls != 0 || runner.calls != 0 {
		t.Fatalf("解析失败不应规划或启动: planner=%d runner=%d", planner.calls, runner.calls)
	}
}

func TestLaunchStrategiesCoverAllCatalogCLIProviders(t *testing.T) {
	catalog, err := providers.NewCatalog(providers.BuiltinManifest())
	if err != nil {
		t.Fatalf("创建 Provider Catalog 失败: %v", err)
	}
	strategies, err := launchStrategiesByProvider()
	if err != nil {
		t.Fatalf("装配启动策略失败: %v", err)
	}
	count := 0
	for _, definition := range catalog.List() {
		if definition.CLI == nil || !definition.Clients.CLI {
			continue
		}
		count++
		strategy, found := strategies[definition.ID]
		if !found || strategy == nil || strategy.ProviderID() != definition.ID {
			t.Fatalf("%s 缺少 Native Direct 策略: %+v", definition.ID, strategies[definition.ID])
		}
	}
	if count == 0 || len(strategies) < count {
		t.Fatalf("策略覆盖异常: catalog=%d strategies=%d", count, len(strategies))
	}
}

func writeGatewayConfig(t *testing.T, home, raw string) {
	t.Helper()
	database, err := sql.Open("sqlite", filepath.Join(home, "aih.db"))
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer database.Close()
	if _, err := database.Exec(`CREATE TABLE IF NOT EXISTS app_kv (key TEXT PRIMARY KEY, value TEXT NOT NULL, updated_at INTEGER NOT NULL)`); err != nil {
		t.Fatalf("create app_kv: %v", err)
	}
	if _, err := database.Exec(`INSERT OR REPLACE INTO app_kv (key, value, updated_at) VALUES ('config:server', ?, 1)`, raw); err != nil {
		t.Fatalf("insert app_kv: %v", err)
	}
}

func TestReadLocalGatewayDefaults(t *testing.T) {
	home := t.TempDir()
	writeGatewayConfig(t, home, `{"port":9527,"apiKey":"`+flowTestClientKey+`","managementKey":"management-key"}`)

	defaults, ok, err := ReadLocalGatewayDefaults(context.Background(), home, "")
	if err != nil || !ok {
		t.Fatalf("读取本地网关默认值失败: ok=%v err=%v", ok, err)
	}
	if defaults.BaseURL != "http://127.0.0.1:9527" || defaults.ClientKey != flowTestClientKey || defaults.ManagementKey != "management-key" {
		t.Fatalf("本地网关默认值不匹配: %+v", defaults)
	}

	explicit, ok, err := ReadLocalGatewayDefaults(context.Background(), home, "http://localhost:9527")
	if err != nil || !ok || explicit.ClientKey != flowTestClientKey {
		t.Fatalf("匹配端口的回环地址应允许兜底: ok=%v err=%v defaults=%+v", ok, err, explicit)
	}
	for _, explicitURL := range []string{
		"http://127.0.0.1:9999",
		"https://example.com:9527",
		"https://127.0.0.1:9527",
		"not-a-url",
	} {
		if _, ok, err := ReadLocalGatewayDefaults(context.Background(), home, explicitURL); ok || err != nil {
			t.Fatalf("显式地址 %q 不应使用本地密钥兜底: ok=%v err=%v", explicitURL, ok, err)
		}
	}
	if _, ok, _ := ReadLocalGatewayDefaults(context.Background(), "", ""); ok {
		t.Fatal("缺少 AIH 数据目录时不应返回默认值")
	}
	if _, ok, _ := ReadLocalGatewayDefaults(nil, home, ""); ok {
		t.Fatal("nil context 不应返回默认值")
	}
}

func TestReadLocalGatewayDefaultsInvalidConfig(t *testing.T) {
	home := t.TempDir()
	writeGatewayConfig(t, home, `{invalid`)
	if _, ok, err := ReadLocalGatewayDefaults(context.Background(), home, ""); ok || !errors.Is(err, ErrInvalidLocalGatewayConfig) {
		t.Fatalf("损坏配置应返回 ErrInvalidLocalGatewayConfig: ok=%v err=%v", ok, err)
	}
	if _, ok, err := ReadLocalGatewayDefaults(context.Background(), home, "http://127.0.0.1:9527"); ok || err != nil {
		t.Fatalf("显式地址存在时损坏配置应静默放弃兜底: ok=%v err=%v", ok, err)
	}
}

func TestCodexManagedProviderAuthDetection(t *testing.T) {
	home := t.TempDir()
	configPath := filepath.Join(home, "config.toml")
	if err := os.WriteFile(configPath, []byte("[model_providers.aih_server.auth]\ncommand = \"echo token\"\n"), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	if got := codexConfigPath(home, nil); got != configPath {
		t.Fatalf("configPath=%q, want %q", got, configPath)
	}
	if !codexConfigDeclaresAuthCommand(configPath) {
		t.Fatal("应识别 auth 命令声明")
	}
	source := codexManagedProviderAuth{codexHomeDir: home}
	if source.ManagedProviderAuth() != clilaunch.ManagedProviderAuthCommand {
		t.Fatalf("应判定为 auth 命令形态: %v", source.ManagedProviderAuth())
	}

	if err := os.WriteFile(configPath, []byte("[model_providers.aih_server]\nbase_url = \"http://127.0.0.1\"\n"), 0o600); err != nil {
		t.Fatalf("rewrite config: %v", err)
	}
	if codexConfigDeclaresAuthCommand(configPath) {
		t.Fatal("没有 auth 表时不应判定为 auth 命令形态")
	}
	if source.ManagedProviderAuth() != clilaunch.ManagedProviderAuthEnvKey {
		t.Fatalf("应判定为 env_key 形态: %v", source.ManagedProviderAuth())
	}

	envHome := filepath.Join(home, "env-codex")
	lookup := func(name string) (string, bool) {
		if name == "CODEX_HOME" {
			return envHome, true
		}
		return "", false
	}
	if got := codexConfigPath(home, lookup); got != filepath.Join(envHome, "config.toml") {
		t.Fatalf("CODEX_HOME 应优先: %q", got)
	}
	if codexConfigDeclaresAuthCommand(filepath.Join(home, "missing.toml")) {
		t.Fatal("配置文件不存在时应按未声明处理")
	}
}

func TestLaunchAccountRemediationHelpers(t *testing.T) {
	answer, err := readConfirmation(strings.NewReader("yes\r\n"))
	if err != nil || answer != "yes" {
		t.Fatalf("readConfirmation=%q err=%v", answer, err)
	}
	if confirmedInstall("n") || !confirmedInstall("") || !confirmedInstall("yes") {
		t.Fatal("confirmedInstall 判定不正确")
	}
	if got := applyLaunchAccountArgument(3, []string{"--model", "x"}, false); len(got) != 3 || got[0] != "3" || got[1] != "--model" {
		t.Fatalf("prepend account 参数不正确: %v", got)
	}
	if got := applyLaunchAccountArgument(3, []string{"9", "--model", "x"}, true); len(got) != 3 || got[0] != "3" || got[1] != "--model" {
		t.Fatalf("replace account 参数不正确: %v", got)
	}
	var missing launchAccountMissingExit
	if missing.ExitCode() != 1 || missing.Error() == "" {
		t.Fatalf("launchAccountMissingExit 不符合 silent exit 合同")
	}
}

func TestFormatNativeEgressLabelAndArgumentHelpers(t *testing.T) {
	cases := map[string]string{
		"pool":   "原生 → 出口池 http://127.0.0.1:7890",
		"url":    "原生 → 外部代理 http://127.0.0.1:7890",
		"system": "原生 → 系统代理 http://127.0.0.1:7890",
		"tun":    "原生 → 外部 TUN",
		"direct": "原生直连",
		"ssh":    "原生 → SSH 出口",
		"other":  "原生（默认网络）",
	}
	for mode, want := range cases {
		if got := formatNativeEgressLabel(mode, "http://127.0.0.1:7890"); got != want {
			t.Fatalf("formatNativeEgressLabel(%q)=%q, want %q", mode, got, want)
		}
	}
	if !containsLaunchArgument([]string{"--model", "x"}, "--model") || containsLaunchArgument([]string{"--model=x"}, "--model") {
		t.Fatal("containsLaunchArgument 判定不正确")
	}
	if got := removeEnvName([]string{"A", "B", "A"}, "A"); len(got) != 1 || got[0] != "B" {
		t.Fatalf("removeEnvName=%v", got)
	}
	if got := removeEnvName(nil, "A"); got != nil {
		t.Fatalf("nil 输入应返回 nil: %v", got)
	}
	if got := removeLaunchArgument([]string{"--standalone", "-m", "--standalone"}, "--standalone"); len(got) != 1 || got[0] != "-m" {
		t.Fatalf("removeLaunchArgument=%v", got)
	}
	if got := removeLaunchArgument(nil, "--x"); got != nil {
		t.Fatalf("nil 输入应返回 nil: %v", got)
	}
	fact := buildLaunchRouteFact("claude", providerlaunch.LaunchPlan{}, runtimeegress.LaunchEgress{}, "http://127.0.0.1:9527", false)
	if fact.LaunchMode != "native" || fact.EgressMode != "unbound" || fact.EgressLabel != "默认网络" {
		t.Fatalf("空计划路由事实不正确: %+v", fact)
	}
}

func TestResolveEgressCredentialsPrefersExplicitEnvAndFallsBackToLocal(t *testing.T) {
	home := t.TempDir()
	writeGatewayConfig(t, home, `{"port":9527,"apiKey":"`+flowTestClientKey+`","managementKey":"management-key"}`)
	t.Setenv("AIH_SERVER_BASE_URL", "http://127.0.0.1:1111")
	t.Setenv("AIH_SERVER_MANAGEMENT_KEY", "explicit-key")
	base, key := resolveEgressCredentials(context.Background(), home)
	if base != "http://127.0.0.1:1111" || key != "explicit-key" {
		t.Fatalf("显式环境变量应优先: base=%q key=%q", base, key)
	}
	t.Setenv("AIH_SERVER_BASE_URL", "")
	t.Setenv("AIH_SERVER_MANAGEMENT_KEY", "")
	base, key = resolveEgressCredentials(context.Background(), home)
	if base != "http://127.0.0.1:9527" || key != "management-key" {
		t.Fatalf("本地配置兜底不正确: base=%q key=%q", base, key)
	}
}

func TestProviderCLIBinaryNameAndRemediationEligibility(t *testing.T) {
	app, _, _, _ := newFlowTestApp(t, false, "")
	if got := app.providerCLIBinaryName("codex"); got == "" {
		t.Fatal("codex 应声明 CLI 二进制名")
	}
	if app.providerCLIRemediationEligible("codex") {
		t.Fatal("codex 不走缺失 CLI 自动安装闭环")
	}
	if app.providerCLIRemediationEligible("claude") {
		t.Fatal("没有 cliLifecycle 时不应判定为可自动安装")
	}
}

type flowTestLifecycle struct {
	label        string
	installCalls int
	installed    string
	installErr   error
	steps        []string
}

func (l *flowTestLifecycle) Resolve(providerID, binary string) string {
	if l.installed != "" {
		return l.installed
	}
	return "/tmp/" + binary
}
func (l *flowTestLifecycle) InstalledPath(providerID string) string { return l.installed }
func (l *flowTestLifecycle) InstallPlanLabel(providerID string) string {
	return l.label
}
func (l *flowTestLifecycle) Install(_ context.Context, _ string, progress func(string)) (string, error) {
	l.installCalls++
	if progress != nil {
		progress("download")
	}
	if l.installErr != nil {
		return "", l.installErr
	}
	return l.installed, nil
}
func (l *flowTestLifecycle) CachedUpdateStatus(providerID string) (providerCLIVersionInfo, bool) {
	return providerCLIVersionInfo{}, false
}
func (l *flowTestLifecycle) CheckUpdate(context.Context, string) (providerCLIVersionInfo, bool) {
	return providerCLIVersionInfo{}, false
}
func (l *flowTestLifecycle) RefreshUpdateStatus(context.Context, string) {}

func (r *flowTestRunner) BinaryMissing(providerID, binary string) bool { return true }

func TestMissingCLIRemediationNonInteractiveAndInteractive(t *testing.T) {
	app, stderr, planner, runner := newFlowTestApp(t, false, "")
	lifecycle := &flowTestLifecycle{label: "Claude 官方安装器", installed: "/tmp/claude"}
	app.cliLifecycle = lifecycle
	err := app.Run(context.Background(), "claude", []string{"2"}, GatewayConfig{})
	var missing providerCLIMissingExit
	if !errors.As(err, &missing) || missing.ExitCode() != 1 {
		t.Fatalf("非交互缺失 CLI 应返回 silent exit 1，实际: %v", err)
	}
	if !strings.Contains(stderr.String(), "未找到 Claude 官方 CLI（claude）") || !strings.Contains(stderr.String(), "aih claude install") {
		t.Fatalf("缺少安装引导: %q", stderr.String())
	}
	if lifecycle.installCalls != 0 || planner.calls != 0 || runner.calls != 0 {
		t.Fatalf("非交互不应安装/规划/启动: install=%d planner=%d runner=%d", lifecycle.installCalls, planner.calls, runner.calls)
	}

	sentinel := errors.New("planner after install")
	app, stderr, planner, _ = newFlowTestApp(t, true, "y\n")
	lifecycle = &flowTestLifecycle{label: "Claude 官方安装器", installed: "/tmp/claude"}
	app.cliLifecycle = lifecycle
	planner.err = sentinel
	err = app.Run(context.Background(), "claude", []string{"2"}, GatewayConfig{})
	if !errors.Is(err, sentinel) {
		t.Fatalf("安装完成后应继续进入规划器，实际: %v", err)
	}
	if lifecycle.installCalls != 1 || planner.calls != 1 {
		t.Fatalf("交互确认后应安装并规划: install=%d planner=%d", lifecycle.installCalls, planner.calls)
	}
	if !strings.Contains(stderr.String(), "现在运行官方安装器吗？[Y/n]") || !strings.Contains(stderr.String(), "已安装 Claude CLI") {
		t.Fatalf("交互安装输出不完整: %q", stderr.String())
	}
}

func TestMissingCLIRemediationDeclineAndFailure(t *testing.T) {
	app, stderr, planner, _ := newFlowTestApp(t, true, "n\n")
	lifecycle := &flowTestLifecycle{label: "Claude 官方安装器", installed: "/tmp/claude"}
	app.cliLifecycle = lifecycle
	err := app.Run(context.Background(), "claude", []string{"2"}, GatewayConfig{})
	var missing providerCLIMissingExit
	if !errors.As(err, &missing) {
		t.Fatalf("拒绝安装应返回 silent exit，实际: %v", err)
	}
	if lifecycle.installCalls != 0 || planner.calls != 0 {
		t.Fatalf("拒绝安装不应安装/规划: install=%d planner=%d", lifecycle.installCalls, planner.calls)
	}
	if !strings.Contains(stderr.String(), "已跳过安装") {
		t.Fatalf("缺少跳过安装提示: %q", stderr.String())
	}

	app, _, planner, _ = newFlowTestApp(t, true, "y\n")
	lifecycle = &flowTestLifecycle{
		label:      "Claude 官方安装器",
		installed:  "",
		installErr: errors.New("proxy http://user:secret@proxy:8080 refused"),
	}
	app.cliLifecycle = lifecycle
	err = app.Run(context.Background(), "claude", []string{"2"}, GatewayConfig{})
	if err == nil || !strings.Contains(err.Error(), "CLI 安装失败") {
		t.Fatalf("安装失败应返回错误，实际: %v", err)
	}
	if planner.calls != 0 {
		t.Fatalf("安装失败不应规划: %d", planner.calls)
	}
}

func TestRedactProxyEnvValues(t *testing.T) {
	secret := "http://user:secret@proxy:8080"
	t.Setenv("HTTPS_PROXY", secret)
	got := redactProxyEnvValues("installer failed via " + secret)
	if strings.Contains(got, "secret") || !strings.Contains(got, "<proxy>") {
		t.Fatalf("代理凭据未脱敏: %q", got)
	}
}
