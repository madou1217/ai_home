package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"unicode"

	"github.com/madou1217/ai_home/application/serverconfig"
	"github.com/madou1217/ai_home/core/secretkey"
	"github.com/madou1217/ai_home/internal/adapters/appstate"
	"github.com/madou1217/ai_home/internal/host/aihserver"
	"github.com/madou1217/ai_home/internal/runtime/accountwriterlease"
	"github.com/madou1217/ai_home/internal/runtime/drbackup"
	"github.com/madou1217/ai_home/internal/runtime/projectedhome"
)

const (
	// 监听默认值只有 application/serverconfig 一处定义。
	defaultServerHost                  = serverconfig.DefaultHost
	defaultServerPort                  = serverconfig.DefaultPort
	defaultCodexHookSelfHealIntervalMs = 15000
)

var (
	// errInvalidCommandConfig 表示 CLI 参数或环境配置不符合当前 Go Server 合同。
	errInvalidCommandConfig = errors.New("aih-server 配置无效")
	// errNonLoopbackHost 表示当前里程碑拒绝直接暴露明文远程管理接口。
	errNonLoopbackHost = errors.New("当前 Go Server 只允许监听 loopback 地址")
)

// commandConfig 是不会被日志格式化的 Go Server 启动配置。
type commandConfig struct {
	host string
	port int
	// inferenceListen is opt-in, numeric loopback only; empty never binds a socket.
	inferenceListen string
	// grpcPort 是 xAI 官方 SDK 使用的 gRPC 兼容端口；0 表示 HTTP 端口 + 1。
	grpcPort          int
	aiHomeDir         string
	restoreGeneration string
	managementKey     string
	clientKey         string
	proxyURL          string
	// agyFirstByteTimeoutMs 覆盖 agy 首包超时；0 使用默认 12s。
	agyFirstByteTimeoutMs int
	// delegateCredentialRefresh 由 AIH_SERVER_CREDENTIAL_REFRESH=delegated 打开：
	// 由显式指定的外部刷新者独占 OAuth 刷新，避免竞争会轮换的 Refresh Token。
	delegateCredentialRefresh bool
	// upstreamErrorRuleProviders 由 AIH_SERVER_UPSTREAM_ERROR_RULES 声明（逗号分隔）。
	// 缺省为空：不启用账号级自定义错误规则，不会转交给其它服务。
	upstreamErrorRuleProviders []string
	// webDir 是 Web UI 构建产物目录；为空表示不由 Go 托管 /ui。
	webDir string
	// generatedManagementKey / generatedClientKey 表示本次启动实际新建的默认密钥。
	// 环境变量或既有配置提供的密钥不会落库，提示必须按实际新建的那一个说明。
	generatedManagementKey bool
	generatedClientKey     bool
	// nodeBaseURL 是兼容旧宿主回调的可选地址，不负责启动宿主。
	nodeBaseURL string
	// frontDoor 为旧启动参数保留地址校验，生产路由不再转发未注册路径。
	frontDoor bool
	// 校验可选的工具运行时与安装入口路径。服务重启由系统服务管理器负责。
	nodeExecPath  string
	entryFilePath string
	// codexHooks 配置由 Go Server 承载的 Codex CLI/Desktop/VSCode Hook 守护参数。
	codexHooks codexHooksConfig
}

type codexHooksConfig struct {
	enableCLIHook                bool
	enableDesktopHook            bool
	cliSelfHealIntervalMs        int
	desktopSelfHealIntervalMs    int
	traceFile                    string
	traceResponses               bool
	traceRemoteControl           bool
	remoteControlProxy           bool
	restartAppServerOnHookChange bool
}

// listenAddress 返回 IPv4、IPv6 都可安全使用的监听地址。
func (config commandConfig) listenAddress() string {
	return net.JoinHostPort(config.host, strconv.Itoa(config.port))
}

// selfBaseURL 返回本进程的回环地址，供内部回调（Claude 审批桥）使用。
// 端口为 0（系统分配）时无法在监听前得知，返回空让调用方回落。
func (config commandConfig) selfBaseURL() string {
	if config.port <= 0 || config.port > 65535 {
		return ""
	}
	return "http://" + net.JoinHostPort(config.host, strconv.Itoa(config.port))
}

// loadCommandConfig 从持久化配置、正式环境变量和显式 CLI 参数构建启动配置。
func loadCommandConfig(
	args []string,
	runtime commandRuntime,
) (commandConfig, error) {
	aiHomeDir, err := resolveAIHomeDir(runtime)
	if err != nil {
		return commandConfig{}, err
	}
	// 持久化配置是权威缺省：Go 必须能在没有 Node 监督者时按用户配置的地址/端口/密钥启动。
	generation, restoreErr := drbackup.RestoreGeneration(aiHomeDir)
	var persisted persistedServerConfig
	if restoreErr == nil {
		persisted = readPersistedServerConfig(aiHomeDir)
	}
	hostFallback := defaultServerHost
	if persisted.Host != "" && isLoopbackHost(persisted.Host) {
		// Node 时代的 openNetwork 会持久化 0.0.0.0；Go 只服务回环，
		// 不能让一个历史字段把整个服务挡在启动之外。
		hostFallback = persisted.Host
	}
	portFallback := defaultServerPort
	if persisted.Port > 0 && persisted.Port <= 65535 {
		portFallback = persisted.Port
	}
	host := envValue(runtime.lookupEnv, "AIH_SERVER_HOST", hostFallback)
	port, err := envPort(runtime.lookupEnv, portFallback)
	if err != nil {
		return commandConfig{}, err
	}
	grpcPort := 0
	if raw, found := runtime.lookupEnv("AIH_SERVER_GRPC_PORT"); found && raw != "" {
		if strings.TrimSpace(raw) != raw {
			return commandConfig{}, errInvalidCommandConfig
		}
		grpcPort, err = strconv.Atoi(raw)
		if err != nil || grpcPort < 0 || grpcPort > 65535 {
			return commandConfig{}, errInvalidCommandConfig
		}
	}

	flags := flag.NewFlagSet("aih-server", flag.ContinueOnError)
	_ = flags.Bool("exit-with-parent", false, "exit when the supervising parent disappears")
	flags.SetOutput(runtime.stderr)
	flags.StringVar(&host, "host", host, "监听地址；当前只允许 loopback")
	flags.IntVar(&port, "port", port, "监听端口；0 表示由系统分配临时端口")
	var inferenceListen string
	flags.StringVar(&inferenceListen, "inference-listen", "", "独立推理入口的数值 loopback IP:port；默认关闭，始终要求有效 client key")
	flags.IntVar(&grpcPort, "grpc-port", grpcPort, "xAI 官方 SDK 的 gRPC 兼容端口；0 表示 HTTP 端口 + 1")
	var webDir string
	flags.StringVar(&webDir, "web-dir", "", "Web UI 构建产物目录（web/dist）；为空时不托管 /ui")
	var nodeBaseURL string
	flags.StringVar(&nodeBaseURL, "node-base-url", "", "旧宿主回调的回环地址（可选，不启动 Node 服务）")
	var frontDoor bool
	flags.BoolVar(&frontDoor, "front-door", false, "兼容旧启动参数；未注册的路由不再转发给 Node")
	hooksCfg := codexHooksConfig{
		cliSelfHealIntervalMs:     defaultCodexHookSelfHealIntervalMs,
		desktopSelfHealIntervalMs: defaultCodexHookSelfHealIntervalMs,
		traceRemoteControl:        true,
		remoteControlProxy:        true,
	}
	flags.BoolVar(&hooksCfg.enableCLIHook, "enable-codex-cli-hook", false, "启用 Codex CLI Hook 注入与后台自愈")
	flags.BoolVar(&hooksCfg.enableDesktopHook, "enable-codex-desktop-hook", false, "启用 Codex Desktop/VSCode Hook 注入与后台自愈")
	flags.IntVar(&hooksCfg.cliSelfHealIntervalMs, "codex-cli-hook-self-heal-interval-ms", defaultCodexHookSelfHealIntervalMs, "Codex CLI Hook 后台自愈间隔（毫秒）")
	flags.IntVar(&hooksCfg.desktopSelfHealIntervalMs, "codex-desktop-hook-self-heal-interval-ms", defaultCodexHookSelfHealIntervalMs, "Codex Desktop/VSCode Hook 后台自愈间隔（毫秒）")
	flags.StringVar(&hooksCfg.traceFile, "codex-desktop-trace-file", "", "Codex Desktop 代理追踪日志文件路径")
	flags.BoolVar(&hooksCfg.traceResponses, "codex-desktop-trace-responses", false, "开启 Codex Desktop responses 追踪日志")
	flags.BoolVar(&hooksCfg.traceRemoteControl, "codex-desktop-trace-remote-control", true, "开启 Codex Desktop remote-control 追踪")
	flags.BoolVar(&hooksCfg.remoteControlProxy, "codex-desktop-remote-control-proxy", true, "开启 Codex Desktop remote-control 代理开关")
	flags.BoolVar(&hooksCfg.restartAppServerOnHookChange, "codex-desktop-restart-app-server-on-hook-change", false, "trace 或 helper 变更时自动重启运行中的 desktop app-server")
	flags.Usage = func() {
		writeUsage(runtime.stderr, flags)
	}
	if err := flags.Parse(args); err != nil {
		return commandConfig{}, err
	}
	if flags.NArg() != 0 {
		return commandConfig{}, errInvalidCommandConfig
	}
	if restoreErr != nil {
		return commandConfig{}, restoreErr
	}
	host = strings.TrimSpace(host)
	if !isLoopbackHost(host) {
		return commandConfig{}, errNonLoopbackHost
	}
	if port < 0 || port > 65535 {
		return commandConfig{}, errInvalidCommandConfig
	}
	if grpcPort < 0 || grpcPort > 65535 {
		return commandConfig{}, errInvalidCommandConfig
	}
	inferenceListen, err = parseInferenceListen(inferenceListen)
	if err != nil {
		return commandConfig{}, err
	}
	if grpcPort == 0 && port > 0 {
		if port == 65535 {
			return commandConfig{}, errInvalidCommandConfig
		}
		grpcPort = port + 1
	}
	if grpcPort != 0 && grpcPort == port {
		return commandConfig{}, errInvalidCommandConfig
	}
	nodeBaseURL = strings.TrimSpace(nodeBaseURL)
	if nodeBaseURL != "" && !isLoopbackBaseURL(nodeBaseURL) {
		return commandConfig{}, errInvalidCommandConfig
	}
	// 兼容旧前置门配置的校验规则：允许不设目标，但拒绝自环。
	if frontDoor && nodeBaseURL != "" {
		nodePort, portErr := loopbackURLPort(nodeBaseURL)
		if portErr != nil || nodePort == port {
			return commandConfig{}, errInvalidCommandConfig
		}
	}
	// 环境变量是运维的临时覆盖；持久化配置才是权威来源。
	managementKey := strings.TrimSpace(envValue(runtime.lookupEnv, "AIH_SERVER_MANAGEMENT_KEY", ""))
	clientKey := strings.TrimSpace(envValue(runtime.lookupEnv, "AIH_SERVER_API_KEY", ""))
	if managementKey == "" || clientKey == "" {
		if managementKey == "" {
			managementKey = persisted.ManagementKey
		}
		if clientKey == "" {
			clientKey = persisted.APIKey
		}
	}
	// 环境变量和持久化配置都没有密钥时自举一对并写回 config:server。
	// Node 宿主过去用 generateBootKey() 兜底；Go 接管后必须自己完成同样的事，
	// 否则全新数据根第一次启动直接报 key 缺失（2026-11-21 新 AWS 主机实测）。
	var generatedManagementKey, generatedClientKey bool
	managementKey, clientKey, generatedManagementKey, generatedClientKey, err = ensureDefaultServerKeys(aiHomeDir, managementKey, clientKey, generation)
	if err != nil {
		return commandConfig{}, err
	}
	if err := aihserver.ValidateServerKeys(managementKey, clientKey); err != nil {
		return commandConfig{}, err
	}
	delegate, err := envCredentialRefreshDelegated(runtime.lookupEnv)
	if err != nil {
		return commandConfig{}, err
	}
	ruleProviders, err := envUpstreamErrorRuleProviders(runtime.lookupEnv)
	if err != nil {
		return commandConfig{}, err
	}
	if hooksCfg.cliSelfHealIntervalMs <= 0 || hooksCfg.desktopSelfHealIntervalMs <= 0 {
		return commandConfig{}, errInvalidCommandConfig
	}
	if strings.IndexFunc(hooksCfg.traceFile, unicode.IsControl) >= 0 {
		return commandConfig{}, errInvalidCommandConfig
	}
	hooksCfg.traceFile = strings.TrimSpace(hooksCfg.traceFile)
	nodeExecPath, err := envOptionalPath(runtime.lookupEnv, "AIH_SERVER_NODE_EXEC")
	if err != nil {
		return commandConfig{}, err
	}
	entryFilePath, err := envOptionalPath(runtime.lookupEnv, "AIH_SERVER_ENTRY_FILE")
	if err != nil {
		return commandConfig{}, err
	}
	return commandConfig{
		restoreGeneration:          generation,
		host:                       host,
		port:                       port,
		inferenceListen:            inferenceListen,
		grpcPort:                   grpcPort,
		aiHomeDir:                  aiHomeDir,
		managementKey:              managementKey,
		clientKey:                  clientKey,
		generatedManagementKey:     generatedManagementKey,
		generatedClientKey:         generatedClientKey,
		proxyURL:                   persisted.ProxyURL,
		agyFirstByteTimeoutMs:      persisted.AgyFirstByteTimeoutMs,
		delegateCredentialRefresh:  delegate,
		upstreamErrorRuleProviders: ruleProviders,
		webDir:                     strings.TrimSpace(webDir),
		nodeBaseURL:                nodeBaseURL,
		frontDoor:                  frontDoor,
		nodeExecPath:               nodeExecPath,
		entryFilePath:              entryFilePath,
		codexHooks:                 hooksCfg,
	}, nil
}

// parseInferenceListen never resolves DNS and never treats invalid input as
// disabling the feature. Port 0 explicitly requests a logged ephemeral port.
func parseInferenceListen(value string) (string, error) {
	if value == "" {
		return "", nil
	}
	invalid := fmt.Errorf("--inference-listen requires a numeric loopback IP:port (port 0..65535): %w", errInvalidCommandConfig)
	host, port, err := net.SplitHostPort(value)
	if err != nil || port == "" {
		return "", invalid
	}
	address, err := netip.ParseAddr(host)
	if err != nil || !address.IsLoopback() || address.Zone() != "" {
		return "", invalid
	}
	for _, digit := range port {
		if digit < '0' || digit > '9' {
			return "", invalid
		}
	}
	number, err := strconv.Atoi(port)
	if err != nil || number < 0 || number > 65535 {
		return "", invalid
	}
	return net.JoinHostPort(address.String(), strconv.Itoa(number)), nil
}

// ensureDefaultServerKeys 在环境与持久化配置都没有密钥时生成缺失的密钥并写回 config:server。
//
// 写回后每次启动稳定复用同一对密钥，客户端不会因为重启而失效；并发的第二个启动
// 进程若已写入，则以配置里的值为准，不覆盖。环境变量提供的密钥按运维覆盖处理，
// 不写入持久化配置。两个 generated 返回值只表示本次真的新建了哪一个密钥，用于
// 打印一次性提示（不打印密钥本身）。
func ensureDefaultServerKeys(aiHomeDir, managementKey, clientKey, generation string) (string, string, bool, bool, error) {
	if strings.TrimSpace(managementKey) != "" && strings.TrimSpace(clientKey) != "" {
		return managementKey, clientKey, false, false, nil
	}
	// First start may need to create the private data home. Fence this write
	// with the same lease used by the running server and offline restore.
	writer, err := accountwriterlease.Acquire(aiHomeDir)
	if err != nil {
		return "", "", false, false, err
	}
	defer writer.Close()
	if err := drbackup.CheckRestoreGeneration(aiHomeDir, generation); err != nil {
		return "", "", false, false, err
	}
	store, err := appstate.OpenServerConfigStore(aiHomeDir)
	if err != nil {
		return "", "", false, false, err
	}
	generatedManagementKey := false
	generatedClientKey := false
	err = store.UpdateServerConfig(context.Background(), func(current string, found bool) (string, error) {
		payload := map[string]any{}
		if found && strings.TrimSpace(current) != "" {
			if json.Unmarshal([]byte(current), &payload) != nil {
				payload = map[string]any{}
			}
		}
		changed := false
		if strings.TrimSpace(managementKey) == "" {
			if existing, ok := payload["managementKey"].(string); ok && strings.TrimSpace(existing) != "" {
				managementKey = strings.TrimSpace(existing)
			} else {
				value, keyErr := newServerKey("mk-")
				if keyErr != nil {
					return "", keyErr
				}
				managementKey = value
				payload["managementKey"] = value
				changed = true
				generatedManagementKey = true
			}
		}
		if strings.TrimSpace(clientKey) == "" {
			if existing, ok := payload["apiKey"].(string); ok && strings.TrimSpace(existing) != "" {
				clientKey = strings.TrimSpace(existing)
			} else {
				value, keyErr := newServerKey("sk-")
				if keyErr != nil {
					return "", keyErr
				}
				clientKey = value
				payload["apiKey"] = value
				changed = true
				generatedClientKey = true
			}
		}
		if !changed {
			return current, nil
		}
		encoded, encodeErr := json.Marshal(payload)
		if encodeErr != nil {
			return "", encodeErr
		}
		return string(encoded), nil
	})
	if err != nil {
		return "", "", false, false, err
	}
	return managementKey, clientKey, generatedManagementKey, generatedClientKey, nil
}

// generatedServerKeysMessage 按本次实际新建的密钥给出准确提示。
// 环境变量或既有配置提供的密钥不会写入配置，提示不能冒充"已生成一对"。
func generatedServerKeysMessage(generatedManagement, generatedClient bool) string {
	switch {
	case generatedManagement && generatedClient:
		return "已生成默认管理/客户端密钥并写入 config:server"
	case generatedManagement:
		return "已生成默认管理密钥并写入 config:server（客户端密钥来自环境变量或既有配置）"
	case generatedClient:
		return "已生成默认客户端密钥并写入 config:server（管理密钥来自环境变量或既有配置，未写入配置）"
	default:
		return ""
	}
}

// newServerKey 生成带类型前缀的默认密钥；规则只在 core/secretkey 定义一次。
// 默认生成绝不覆盖已有值（见 ensureDefaultServerKeys）。
func newServerKey(prefix string) (string, error) {
	value, err := secretkey.Generate(prefix)
	if err != nil {
		return "", fmt.Errorf("生成默认服务密钥失败: %w", err)
	}
	return value, nil
}

// envOptionalPath 校验可选路径环境变量：未设置或空串按缺省处理，
// 显式设置为纯空白或包含控制字符时拒绝启动。
func envOptionalPath(lookupEnv func(string) (string, bool), name string) (string, error) {
	raw, found := lookupEnv(name)
	if !found || raw == "" {
		return "", nil
	}
	if strings.IndexFunc(raw, unicode.IsControl) >= 0 {
		return "", errInvalidCommandConfig
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errInvalidCommandConfig
	}
	return trimmed, nil
}

// isLoopbackBaseURL 只接受 http + loopback 的 Node 地址：管理密钥不能发到远端。
func isLoopbackBaseURL(value string) bool {
	parsed, err := url.Parse(value)
	if err != nil || parsed.Scheme != "http" || parsed.Host == "" {
		return false
	}
	if parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return false
	}
	host := parsed.Hostname()
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// envUpstreamErrorRuleProviders 严格解析已接入规则求值的 Provider 列表。
//
// 缺省为空表示能力关闭（Go 不承接任何账号的规则）；出现空项或重复项即报错，
// 而不是静默忽略——能力声明写错会让 Go 悄悄接管或悄悄放弃一批账号。
func envUpstreamErrorRuleProviders(lookupEnv func(string) (string, bool)) ([]string, error) {
	raw, found := lookupEnv("AIH_SERVER_UPSTREAM_ERROR_RULES")
	if !found || strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	providers := []string{}
	seen := map[string]struct{}{}
	for _, item := range strings.Split(raw, ",") {
		provider := strings.ToLower(strings.TrimSpace(item))
		if provider == "" {
			return nil, errInvalidCommandConfig
		}
		if _, duplicate := seen[provider]; duplicate {
			return nil, errInvalidCommandConfig
		}
		seen[provider] = struct{}{}
		providers = append(providers, provider)
	}
	return providers, nil
}

// envCredentialRefreshDelegated 严格解析刷新所有权：缺省/self 自行刷新，delegated 交给宿主。
func envCredentialRefreshDelegated(lookupEnv func(string) (string, bool)) (bool, error) {
	switch envValue(lookupEnv, "AIH_SERVER_CREDENTIAL_REFRESH", "") {
	case "", "self":
		return false, nil
	case "delegated":
		return true, nil
	default:
		return false, errInvalidCommandConfig
	}
}

// envPort 严格解析环境端口，不把错误值静默回退到缺省端口。
func envPort(lookupEnv func(string) (string, bool), fallback int) (int, error) {
	raw, found := lookupEnv("AIH_SERVER_PORT")
	if !found || raw == "" {
		return fallback, nil
	}
	if strings.TrimSpace(raw) != raw {
		return 0, errInvalidCommandConfig
	}
	port, err := strconv.Atoi(raw)
	if err != nil || port < 0 || port > 65535 {
		return 0, errInvalidCommandConfig
	}
	return port, nil
}

// persistedServerConfig 是 app-state 里 config:server 的启动要素。
type persistedServerConfig struct {
	Host          string
	Port          int
	ManagementKey string
	APIKey        string
	ProxyURL      string
	// AgyFirstByteTimeoutMs 覆盖 agy 等待响应头的上限；0 保持 12s 默认值。
	AgyFirstByteTimeoutMs int
}

// readPersistedServerConfig 从 app-state.db 的 config:server 读取权威启动配置。
//
// 读取失败按「没有持久化配置」处理：启动继续走环境变量（与旧行为一致），
// 最终由 ValidateServerKeys 对结果失败关闭。这样 Go 不依赖 Node 监督者
// 注入 AIH_SERVER_* 就能独立启动，同时保留环境变量作为运维覆盖。
func readPersistedServerConfig(aiHomeDir string) persistedServerConfig {
	databasePath, err := appstate.DatabasePath(aiHomeDir)
	if err != nil {
		return persistedServerConfig{}
	}
	raw, found, err := appstate.ReadKV(context.Background(), databasePath, appstate.KeyServerConfig)
	if err != nil || !found {
		return persistedServerConfig{}
	}
	var stored struct {
		Host                  string `json:"host"`
		Port                  int    `json:"port"`
		ManagementKey         string `json:"managementKey"`
		APIKey                string `json:"apiKey"`
		ProxyURL              string
		AgyFirstByteTimeoutMs int `json:"agyFirstByteTimeoutMs"`
	}
	if json.Unmarshal([]byte(raw), &stored) != nil {
		return persistedServerConfig{}
	}
	return persistedServerConfig{
		Host:                  strings.TrimSpace(stored.Host),
		Port:                  stored.Port,
		ManagementKey:         strings.TrimSpace(stored.ManagementKey),
		APIKey:                strings.TrimSpace(stored.APIKey),
		ProxyURL:              strings.TrimSpace(stored.ProxyURL),
		AgyFirstByteTimeoutMs: stored.AgyFirstByteTimeoutMs,
	}
}

// resolveAIHomeDir 只读取规范 AIH_HOME_DIR，缺省时从投影 HOME 或当前用户推导 .ai_home，
// 并显式拒绝位于账号投影/临时登录目录的数据根，防止空库接管服务端口。
func resolveAIHomeDir(runtime commandRuntime) (string, error) {
	absolute, err := projectedhome.ResolveAIHome(runtime.lookupEnv, runtime.userHomeDir)
	if err != nil || strings.TrimSpace(absolute) == "" {
		return "", errInvalidCommandConfig
	}
	if projectedhome.IsProjected(absolute) {
		return "", fmt.Errorf("AIH_HOME_DIR 不能位于账号投影目录: %s", absolute)
	}
	return absolute, nil
}

// isLoopbackHost 拒绝 wildcard、LAN 和无法在本地确定的主机名。
func isLoopbackHost(host string) bool {
	return serverconfig.IsLoopbackHostValue(host)
}

// envValue 返回去除首尾空白的环境变量或默认值。
func envValue(
	lookupEnv func(string) (string, bool),
	name string,
	fallback string,
) string {
	value, found := lookupEnv(name)
	if !found {
		return fallback
	}
	return strings.TrimSpace(value)
}

// writeUsage 输出不包含 Management Key 值的启动帮助。
func writeUsage(output io.Writer, flags *flag.FlagSet) {
	_, _ = fmt.Fprintln(output, "用法: aih-server [--host HOST] [--port PORT]")
	_, _ = fmt.Fprintln(output, "Go 服务独立监听 HTTP 端口。JavaScript 插件和部分外部工具可按需使用 Node.js。")
	_, _ = fmt.Fprintln(output)
	flags.PrintDefaults()
	_, _ = fmt.Fprintln(output)
	_, _ = fmt.Fprintln(output, "环境变量:")
	_, _ = fmt.Fprintln(output, "  AIH_HOME_DIR")
	_, _ = fmt.Fprintln(output, "  AIH_SERVER_HOST")
	_, _ = fmt.Fprintln(output, "  AIH_SERVER_PORT")
	_, _ = fmt.Fprintln(output, "  AIH_SERVER_API_KEY（必填，不接受命令行传入）")
	_, _ = fmt.Fprintln(output, "  AIH_SERVER_MANAGEMENT_KEY（必填，不接受命令行传入）")
	_, _ = fmt.Fprintln(output, "  AIH_SERVER_CREDENTIAL_REFRESH（self|delegated，默认 self）")
	_, _ = fmt.Fprintln(output, "  AIH_SERVER_NODE_EXEC（可选，DSH 等工具使用的 Node.js 可执行文件路径）")
	_, _ = fmt.Fprintln(output, "  AIH_SERVER_ENTRY_FILE（可选，定位插件宿主和 Codex Hook 工具的安装入口路径）")
}
