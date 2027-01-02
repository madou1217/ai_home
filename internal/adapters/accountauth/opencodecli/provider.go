// Package opencodecli 用官方 opencode CLI 自己的设备码登录承接 WebUI 登录作业。
//
// opencode ≥2 的凭据库是共享的 opencode.db（运行时也读同一份）。AIH 自带的
// device flow 只写 AIH 账号库，CLI 侧读不到；这里改为在服务端跑官方
//
//	opencode --standalone auth login opencode --method device
//
// 由 CLI 自己写库：作业层只展示 CLI 打印的 user_code / 授权链接，轮询进程退出后
// 读取 CLI 刚写入的凭据行交给统一的注册/重登链。AIH 不复制、不迁移凭据。
package opencodecli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/madou1217/ai_home/application/accountauth"
	"github.com/madou1217/ai_home/application/providerruntime"
	"github.com/madou1217/ai_home/internal/adapters/opencode/authdb"
	"github.com/madou1217/ai_home/internal/runtime/providercli"
)

const (
	providerID    = "opencode"
	loginDeadline = 20 * time.Minute
	codeDeadline  = 30 * time.Second
	pollInterval  = 2 * time.Second

	openCodeEnvPrefix = "OPENCODE_"
)

var (
	ansiPattern = regexp.MustCompile(`\x1b\[[0-9;?]*[a-zA-Z]`)
	codePattern = regexp.MustCompile(`Enter code:\s*([A-Z0-9]{4}-[A-Z0-9]{4})`)
	urlPattern  = regexp.MustCompile(`(https://[^\s]+user_code=[^\s]+)`)
)

// ErrFlowUnavailable 表示 CLI 登录进程没能给出设备码。
var ErrFlowUnavailable = errors.New("opencode CLI 登录未能启动设备码授权")

// Provider 是 WebUI 登录作业使用的 opencode 登录策略。
type Provider struct {
	hostHomeDir string
}

// New 校验宿主家目录；空值在运行时按 os.UserHomeDir 回落。
func New(hostHomeDir string) (*Provider, error) {
	return &Provider{hostHomeDir: strings.TrimSpace(hostHomeDir)}, nil
}

// ProviderID 返回规范 Provider ID。
func (*Provider) ProviderID() string { return providerID }

// BeginWithOptions 接受 WebUI 按合同显式传入的 opencode:device 策略。
func (provider *Provider) BeginWithOptions(
	ctx context.Context,
	options accountauth.BeginOptions,
) (accountauth.OAuthFlow, error) {
	strategy := strings.ToLower(strings.TrimSpace(options.AuthStrategy))
	if strategy != "" && strategy != "opencode:device" {
		return nil, accountauth.ErrUnsupportedAuthStrategy
	}
	return provider.Begin(ctx)
}

var _ accountauth.OAuthProviderWithOptions = (*Provider)(nil)

// Begin 启动官方 CLI 的设备码登录，并把 user_code 与授权链接交给作业层。
func (provider *Provider) Begin(ctx context.Context) (accountauth.OAuthFlow, error) {
	binary, err := providercli.ResolveBinary(providerID, providerID)
	if err != nil {
		return nil, fmt.Errorf("opencode 官方 CLI 不存在: %w", err)
	}
	home := provider.currentHome()
	environment := loginEnvironment(home)
	dataHome := filepath.Join(home, ".local", "share", "opencode")

	command := exec.Command(binary, "--standalone", "auth", "login", providerID, "--method", "device")
	command.Env = environment
	command.Dir = home
	output, err := command.StdoutPipe()
	if err != nil {
		return nil, err
	}
	command.Stderr = command.Stdout
	if err := command.Start(); err != nil {
		return nil, fmt.Errorf("启动 opencode CLI 登录失败: %w", err)
	}
	flow := &flow{
		command:   command,
		dataHome:  dataHome,
		startedAt: time.Now(),
		waitDone:  make(chan error, 1),
		ready:     make(chan struct{}),
		deadline:  time.AfterFunc(loginDeadline, func() { _ = command.Process.Kill() }),
	}
	go func() { flow.waitDone <- command.Wait() }()
	go flow.consume(output)

	select {
	case <-flow.ready:
	case <-time.After(codeDeadline):
		_ = command.Process.Kill()
		return nil, ErrFlowUnavailable
	case err := <-flow.waitDone:
		flow.waitDone <- err
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrFlowUnavailable, err)
		}
		return nil, ErrFlowUnavailable
	}
	return flow, nil
}

func (provider *Provider) currentHome() string {
	if provider != nil && provider.hostHomeDir != "" {
		return provider.hostHomeDir
	}
	home, _ := os.UserHomeDir()
	return home
}

// loginEnvironment 只保留宿主基础变量，并把 XDG 根钉到宿主（共享 opencode.db）。
func loginEnvironment(home string) []string {
	base := make(map[string]string, 64)
	for _, entry := range os.Environ() {
		name, value, found := strings.Cut(entry, "=")
		if !found || name == "" {
			continue
		}
		base[name] = value
	}
	base = providerruntime.StripAccountScopedEnv(base)
	base = providerruntime.BuildHostScopedBaseEnv(base, home)
	for name := range base {
		if strings.HasPrefix(name, openCodeEnvPrefix) {
			delete(base, name)
		}
	}
	base["XDG_DATA_HOME"] = filepath.Join(home, ".local", "share")
	base["XDG_CONFIG_HOME"] = filepath.Join(home, ".config")
	base["XDG_STATE_HOME"] = filepath.Join(home, ".local", "state")
	list := make([]string, 0, len(base))
	for name, value := range base {
		list = append(list, name+"="+value)
	}
	return list
}

// flow 是一次在跑的 CLI 设备码登录。
type flow struct {
	command   *exec.Cmd
	dataHome  string
	startedAt time.Time
	waitDone  chan error
	deadline  *time.Timer

	mu        sync.Mutex
	buffer    strings.Builder
	url       string
	code      string
	ready     chan struct{}
	readyOnce sync.Once
	logOnce   sync.Once
	exitedAt  time.Time
}

// consume 累积 CLI 输出并识别设备码与授权链接。
func (flow *flow) consume(output io.Reader) {
	chunk := make([]byte, 4096)
	for {
		read, err := output.Read(chunk)
		if read > 0 {
			flow.mu.Lock()
			flow.buffer.WriteString(ansiPattern.ReplaceAllString(string(chunk[:read]), ""))
			if flow.buffer.Len() > 64*1024 {
				tail := flow.buffer.String()
				flow.buffer.Reset()
				flow.buffer.WriteString(tail[len(tail)-32*1024:])
			}
			if flow.code == "" {
				if match := codePattern.FindStringSubmatch(flow.buffer.String()); len(match) == 2 {
					flow.code = strings.TrimSpace(match[1])
				}
			}
			if flow.url == "" {
				if match := urlPattern.FindStringSubmatch(flow.buffer.String()); len(match) == 2 {
					flow.url = strings.TrimSpace(match[1])
				}
			}
			found := flow.code != "" && flow.url != ""
			flow.mu.Unlock()
			if found {
				flow.readyOnce.Do(func() { close(flow.ready) })
			}
		}
		if err != nil {
			return
		}
	}
}

// AuthorizationURL 返回授权链接；尚未识别时按设备码拼出标准地址。
func (flow *flow) AuthorizationURL() string {
	flow.mu.Lock()
	defer flow.mu.Unlock()
	if flow.url != "" {
		return flow.url
	}
	if flow.code != "" {
		return "https://opencode.ai/console/device?user_code=" + flow.code + "&client_id=opencode-cli"
	}
	return ""
}

// UserCode 返回界面核对的设备码。
func (flow *flow) UserCode() string {
	flow.mu.Lock()
	defer flow.mu.Unlock()
	return flow.code
}

// Exchange 不适用于设备码流程；轮询请用 Poll。
func (*flow) Exchange(context.Context, string) ([]byte, error) {
	return nil, errors.New("opencode CLI 设备码流程请使用 Poll")
}

// PollInterval 返回建议轮询间隔。
func (*flow) PollInterval() time.Duration { return pollInterval }

// Poll 检查 CLI 进程：退出成功后读取它刚写入的凭据行。
func (flow *flow) Poll(ctx context.Context) (accountauth.DevicePoll, error) {
	select {
	case err := <-flow.waitDone:
		flow.waitDone <- err
		flow.deadline.Stop()
		if flow.exitedAt.IsZero() {
			flow.exitedAt = time.Now()
		}
		// 成功以 CLI 写出的凭据行为准：CLI 在授权完成后可能以非零码收尾
		//（clilogin 的旧适配也按产物判定），不能用退出码覆盖登录结果。
		envelope, readErr := authdb.LatestEnvelope(ctx, flow.dataHome, flow.startedAt)
		if readErr == nil {
			return accountauth.DevicePoll{Status: accountauth.DeviceReady, Artifacts: envelope}, nil
		}
		// 还没有行：留一小段落盘宽限；过期后按退出码/输出归类失败。
		if time.Since(flow.exitedAt) < 15*time.Second {
			return accountauth.DevicePoll{Status: accountauth.DevicePending, Interval: pollInterval}, nil
		}
		flow.logOnce.Do(func() {
			log.Printf("opencode login: 读取 CLI 登录行失败: %v (exit=%v)", readErr, err)
		})
		return accountauth.DevicePoll{Status: flow.failureStatus()}, nil
	default:
		return accountauth.DevicePoll{Status: accountauth.DevicePending, Interval: pollInterval}, nil
	}
}

// failureStatus 把失败输出归类为 expired / failed。
func (flow *flow) failureStatus() accountauth.DeviceStatus {
	flow.mu.Lock()
	defer flow.mu.Unlock()
	text := strings.ToLower(flow.buffer.String())
	if strings.Contains(text, "expired") {
		return accountauth.DeviceExpired
	}
	return accountauth.DeviceFailed
}
