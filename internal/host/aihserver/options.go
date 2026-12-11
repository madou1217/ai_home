package aihserver

import (
	"errors"
	"log"
	"net/http"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	accountapp "github.com/madou1217/ai_home/application/accounts"
	"github.com/madou1217/ai_home/internal/adapters/networkidentity"
	"github.com/madou1217/ai_home/internal/runtime/accountwriterlease"
	"github.com/madou1217/ai_home/internal/runtime/outboundproxy"
)

// InferenceHTTPClient 是 Codex/Claude 上游 Adapter 共用的最小传输端口。
//
// 生产留空时由 Host 创建安全客户端；测试可注入不会访问网络的确定性实现。
type InferenceHTTPClient interface {
	Do(request *http.Request) (*http.Response, error)
}

// UsageHTTPClient 是账号额度 Adapter 使用的独立最小传输端口。
type UsageHTTPClient interface {
	Do(request *http.Request) (*http.Response, error)
}

const (
	// MinServerKeyLength 是 Client 与 Management Key 共用的最小长度。
	// AWS 保留既有短 key：不再强制 32 位下限，只要求非空。
	MinServerKeyLength = 1
	// MaxServerKeyLength 防止异常请求头和配置占用无界内存。
	MaxServerKeyLength = 8192
)

var (
	// ErrInvalidOptions 表示 Go Server Host 缺少启动所需依赖。
	ErrInvalidOptions = errors.New("go server host 配置无效")
	// ErrInvalidManagementKey 表示 Management Key 不满足安全合同。
	ErrInvalidManagementKey = errors.New("management key 必须为 1-8192 个非空白且非控制字符")
	// ErrInvalidClientKey 表示 Client Key 不满足安全合同。
	ErrInvalidClientKey = errors.New("API key 必须为 1-8192 个非空白且非控制字符")
	// ErrServerKeyCollision 表示管理权限和标准客户端权限没有使用独立密钥。
	ErrServerKeyCollision = errors.New("management key 与 API key 必须不同")
)

// Options 是创建 Go Server Host 所需的最小依赖。
type Options struct {
	// Experimental Fabric is opt-in; the zero value creates no identity or listener.
	EnableNetworkFabric               bool
	NetworkFabricWitnessDirectory     *string
	NetworkFabricRuntimeWitness       bool
	NetworkFabricReceiptIndex         *networkidentity.ReceiptIndexConfig
	NetworkFabricProbeListen          string
	NetworkFabricClipboardListen      string
	NetworkFabricDiscoveryInterface   string
	NetworkFabricDiscoveryIP          string
	NetworkFabricP2PEnabled           bool
	NetworkFabricP2PBindIP            string
	NetworkFabricP2PBindIPv6          string
	NetworkFabricQUICListen           string
	NetworkFabricClipboardQUICListen  string
	NetworkFabricBulkTCPListen        string
	NetworkFabricBulkTCPSessionListen string
	NetworkFabricBulkQUICListen       string
	NetworkFabricBulkMaxMiB           string
	NetworkFabricBulkMinFreeMiB       string
	NetworkFabricBulkRelayEnabled     bool
	NetworkFabricRelayAdvertise       string
	NetworkFabricRendezvousAdvertise  string
	NetworkFabricRelayListen          string
	NetworkFabricRendezvousListen     string
	NetworkFabricRendezvousListenIPv6 string

	// AIHomeDir 是唯一业务数据库 aih.db 所在的数据根目录。
	AIHomeDir string
	// AccountWriterLease lets the daemon keep its startup lease through shutdown.
	// Other callers leave it nil and New acquires the same lock itself.
	AccountWriterLease *accountwriterlease.Lease
	// ProxyPool 是进程级上游代理池；配置热更新与请求轮询都由它负责。
	ProxyPool *outboundproxy.Manager
	// ManagementKey 返回当前生效的 Server Management Key。
	ManagementKey func() string
	// ManagementKeyRotated 在 WebUI 成功轮换 Management Key 后收到新值，
	// 让进程内鉴权立即使用新 Key，而不是等下次重启。
	ManagementKeyRotated func(string)
	// ClientKey 返回标准推理和模型目录使用的 Client Key。
	ClientKey func() string
	// ErrorLog 接收 net/http 连接级错误，不记录请求体或凭据。
	ErrorLog *log.Logger
	// ModelDiscoverers 允许嵌入方注入无网络测试策略；生产留空时装配 Codex/Claude。
	ModelDiscoverers []accountapp.ProviderModelDiscoverer
	// InferenceHTTPClient 允许测试注入合成上游；生产必须留空。
	InferenceHTTPClient InferenceHTTPClient
	// WebSocketHTTPClient 允许测试为 Codex Responses WebSocket 注入受预算约束的
	// HTTP Client；生产留空时使用拒绝重定向的独立客户端。
	WebSocketHTTPClient *http.Client
	// UsageHTTPClient 允许测试注入合成额度上游；生产留空时创建独立安全客户端。
	UsageHTTPClient UsageHTTPClient
	// RelayHTTPClient 允许测试注入透传上游；生产必须留空。
	//
	// 透传与 Canonical 用各自的客户端：透传只允许打官方 Messages 端点并拒绝
	// 重定向，这条安全属性不能因为共用客户端而被稀释。
	RelayHTTPClient InferenceHTTPClient
	// DelegateCredentialRefresh 表示由嵌入宿主（Node）独占 OAuth 刷新；Go 只使用
	// 宿主同步进来的凭据，从不自行轮换 Refresh Token。
	DelegateCredentialRefresh bool
	// UpstreamErrorRuleProviders 声明 Go 已接入账号自定义上游错误规则求值的 Provider。
	//
	// 空集合（缺省）表示 Go 一个都不承接：管理接口照常可用，但所有账号投影都会被
	// 丢弃，Node 继续自己执行规则——接入前后行为完全一致。只有在失败分类点也接好了
	// 该 Provider 的规则求值后，才可以把 Provider 加进来。
	UpstreamErrorRuleProviders []string
	// WebDir 是 Web UI 构建产物目录（web/dist）。为空表示不托管 /ui。
	WebDir string
	// NodeBaseURL 是 Node 宿主的回环地址（由 Go Core 监督器注入）。
	// 插件实例启停的 prepare/activate/discard 要回调 Node；为空时只少挂这两条路由。
	NodeBaseURL string
	// SelfBaseURL 是本进程的回环地址（http://host:port），供不需要经过宿主的内部回调使用。
	// 例如 Claude 审批桥：provider 进程直接回调 Go，Node 不在链路上。
	SelfBaseURL string
	// FrontDoorBaseURL 是 Go 拥有公开端口时 Node 宿主的私有回环地址。
	// 非空表示本进程就是公开入口：Go 自己应答推理与管理路由，未注册的路径
	// （WebUI 数据面 /v0/webui/*、插件运行时回调）整体转交给 Node。
	FrontDoorBaseURL string
	// DesktopManagedByHost keeps a legacy Node-parent topology single-owned.
	DesktopManagedByHost bool
	// RequestShutdown 在管理端点被调用时触发优雅退出。为空则不装配该端点——
	// 关闭是不可逆操作，宁可没有也不能没有鉴权或没有接收方。
	//
	// Windows 上必须走这条路径：`child.kill('SIGTERM')` 在那里实际是
	// TerminateProcess，进程内的信号处理不会运行。
	RequestShutdown func()
	// CodexHooks 配置 Go 托管的 Codex CLI / Desktop / VSCode Hook 注入、Trace 同步与后台自愈参数。
	CodexHooks CodexHooksOptions
}

// CodexHooksOptions 配置 Go 侧 Codex CLI / Desktop / VSCode Hook 注入、
// Trace 配置同步、app-server 热重启与后台自愈循环参数。
type CodexHooksOptions struct {
	// EnableCLIHook 启用 Codex CLI 包装器注入与后台自愈循环。
	EnableCLIHook bool
	// EnableDesktopHook 启用 Codex Desktop 包装器注入、Trace 同步与后台自愈循环。
	EnableDesktopHook bool
	// EnableVscodeHook 允许独立覆盖 VSCode 扩展 Hook 开关；nil 时跟随 EnableDesktopHook（与 server.js 一致）。
	EnableVscodeHook *bool
	// CLISelfHealInterval 配置 CLI Hook 自愈周期；<=0 时使用 15s 默认值，最低钳位到 1s。
	CLISelfHealInterval time.Duration
	// DesktopSelfHealInterval 配置 Desktop/VSCode Hook 自愈周期；<=0 时使用 15s 默认值，最低钳位到 1s。
	DesktopSelfHealInterval time.Duration
	// TraceFile 指定 Desktop 代理日志文件路径；为空且 TraceRemoteControl 为 true 时使用默认 mobile-trace.jsonl。
	TraceFile string
	// TraceResponses 开启 Desktop responses 追踪日志。
	TraceResponses bool
	// TraceRemoteControl 控制 remote-control trace；nil 时按默认 true 处理（与 args.js 一致）。
	TraceRemoteControl *bool
	// RemoteControlProxy 控制 remote-control 代理开关；nil 时按默认 true 处理（与 args.js 一致）。
	RemoteControlProxy *bool
	// RestartAppServerOnHookChange 控制 trace 或 helper 变化时是否自动重启运行中的 desktop app-server。
	RestartAppServerOnHookChange bool
	// GoBinaryPath 与 EntryFilePath 用于包装脚本；留空时由运行时自动解析。
	GoBinaryPath  string
	EntryFilePath string
}

// ValidateManagementKey 校验 Bearer 请求头可安全表达的 Management Key。
func ValidateManagementKey(value string) error {
	if !validBearerKey(value) {
		return ErrInvalidManagementKey
	}
	return nil
}

// ValidateClientKey 校验标准客户端 Bearer 请求头使用的密钥。
func ValidateClientKey(value string) error {
	if !validBearerKey(value) {
		return ErrInvalidClientKey
	}
	return nil
}

// ValidateServerKeys 校验两个权限域的密钥格式和相互隔离。
func ValidateServerKeys(managementKey string, clientKey string) error {
	if err := ValidateManagementKey(managementKey); err != nil {
		return err
	}
	if err := ValidateClientKey(clientKey); err != nil {
		return err
	}
	if managementKey == clientKey {
		return ErrServerKeyCollision
	}
	return nil
}

// validBearerKey 复用两个 HTTP 权限域相同的输入安全约束。
func validBearerKey(value string) bool {
	if len(value) < MinServerKeyLength ||
		len(value) > MaxServerKeyLength ||
		value != strings.TrimSpace(value) ||
		strings.IndexFunc(value, unicode.IsSpace) >= 0 ||
		strings.IndexFunc(value, unicode.IsControl) >= 0 {
		return false
	}
	return true
}

// validateOptions 在打开数据库或监听端口前完成失败关闭校验。
func validateOptions(options Options) error {
	if c := options.NetworkFabricReceiptIndex; c != nil && (!c.Valid() || !options.NetworkFabricRuntimeWitness) {
		return ErrInvalidOptions
	}

	if options.NetworkFabricRuntimeWitness && (!options.EnableNetworkFabric || options.NetworkFabricWitnessDirectory == nil || !filepath.IsAbs(*options.NetworkFabricWitnessDirectory)) {
		return ErrInvalidOptions
	}
	if strings.TrimSpace(options.AIHomeDir) == "" ||
		options.ManagementKey == nil ||
		options.ClientKey == nil {
		return ErrInvalidOptions
	}
	return ValidateServerKeys(options.ManagementKey(), options.ClientKey())
}
