package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/term"

	"github.com/madou1217/ai_home/application/accountauth"
	accountapp "github.com/madou1217/ai_home/application/accounts"
	accountcore "github.com/madou1217/ai_home/core/accounts"
	"github.com/madou1217/ai_home/core/providers"
	"github.com/madou1217/ai_home/internal/adapters/accountauth/claudeoauth"
	"github.com/madou1217/ai_home/internal/adapters/accountauth/oauthloopback"
	"github.com/madou1217/ai_home/internal/adapters/accountauth/zcodeoauth"
	"github.com/madou1217/ai_home/internal/adapters/accounts/nativeaccount"
	"github.com/madou1217/ai_home/internal/adapters/accounts/sqliteaccount"
	"github.com/madou1217/ai_home/internal/host/aihcli"
	"github.com/madou1217/ai_home/internal/host/credentialregister"
)

const (
	directLoginHTTPTimeout = 30 * time.Second
	directLoginFlowTTL     = 10 * time.Minute
	maxGeminiKeyAttempts   = 3
	maxZCodeSiteAttempts   = 3
	maxInteractiveLineLen  = 4096
)

type directLoginResult struct {
	account accountcore.Account
	err     error
}

// supportsDirectGoLogin 判断 Provider 是否走 Go 原生登录闭环（不依赖独立 CLI login 子命令）。
func supportsDirectGoLogin(providerID string) bool {
	switch strings.ToLower(strings.TrimSpace(providerID)) {
	case "gemini", "claude", "zcode":
		return true
	default:
		return false
	}
}

func runDirectGoLogin(
	ctx context.Context,
	providerID string,
	aiHomeDir string,
	loginEnv map[string]string,
	runtime commandRuntime,
) (accountcore.Account, error) {
	switch strings.ToLower(strings.TrimSpace(providerID)) {
	case "gemini":
		return runGeminiLogin(ctx, aiHomeDir, runtime)
	case "claude":
		return runClaudeOAuthLogin(ctx, aiHomeDir, loginEnv, runtime)
	case "zcode":
		return runZCodeOAuthLogin(ctx, aiHomeDir, loginEnv, runtime)
	default:
		return accountcore.Account{}, fmt.Errorf("%w: %s 的 CLI 登录尚未迁移到 Go", errInvalidCommand, providerID)
	}
}

// runGeminiLogin 引导用户导入环境变量或交互录入 Gemini API Key 并注册账号。
func runGeminiLogin(
	ctx context.Context,
	aiHomeDir string,
	runtime commandRuntime,
) (accountcore.Account, error) {
	stderr := runtime.stderr
	if stderr == nil {
		stderr = io.Discard
	}
	_, _ = fmt.Fprintln(stderr, "[aih] Google 已停用 Gemini CLI 个人版 OAuth，请使用 Gemini API Key（或改用 aih agy）。")

	interactive := stdinIsTerminal(runtime.stdin)
	if envName, envKey := lookupGeminiEnvKey(runtime.lookupEnv); envName != "" {
		useEnv := !interactive
		if interactive {
			_, _ = fmt.Fprintf(stderr, "[aih] 检测到环境变量 %s，直接导入为 Gemini 账号吗？[Y/n] ", envName)
			answer, readErr := readInteractiveLine(runtime.stdin)
			if ctx.Err() != nil {
				return accountcore.Account{}, ctx.Err()
			}
			if errors.Is(readErr, io.EOF) && strings.TrimSpace(answer) == "" {
				_, _ = fmt.Fprintln(stderr)
				return accountcore.Account{}, aihcli.ErrLoginCancelled
			}
			if readErr != nil && !errors.Is(readErr, io.EOF) {
				return accountcore.Account{}, fmt.Errorf("读取确认输入失败: %w", readErr)
			}
			useEnv = confirmedDirectAnswer(answer)
		}
		if useEnv {
			cred, err := accountcore.NewStaticAPIKeyAuth(accountcore.StaticAPIKeyInput{
				ProviderID: "gemini",
				APIKey:     strings.TrimSpace(envKey),
			})
			if err == nil {
				return registerDirectCredential(ctx, aiHomeDir, cred, nil, stderr)
			}
			if !interactive {
				return accountcore.Account{}, fmt.Errorf("环境变量 %s 格式无效（不能包含空白或控制字符）", envName)
			}
			_, _ = fmt.Fprintf(stderr, "[aih] 环境变量 %s 格式无效，请改为手动输入。\n", envName)
		}
	}

	if !interactive {
		return accountcore.Account{}, errors.New("需要交互终端输入 GEMINI_API_KEY，或先设置 GEMINI_API_KEY 环境变量再运行 aih gemini login")
	}

	for attempt := 0; attempt < maxGeminiKeyAttempts; attempt++ {
		_, _ = fmt.Fprint(stderr, "[aih] 请输入 GEMINI_API_KEY（可从 https://aistudio.google.com/apikey 获取，直接回车取消，输入不回显）：")
		secret, readErr := readInteractiveSecret(runtime.stdin, stderr)
		if ctx.Err() != nil {
			return accountcore.Account{}, ctx.Err()
		}
		if errors.Is(readErr, syscall.EINTR) {
			return accountcore.Account{}, readErr
		}
		trimmed := strings.TrimSpace(secret)
		if errors.Is(readErr, io.EOF) && trimmed == "" {
			_, _ = fmt.Fprintln(stderr)
			return accountcore.Account{}, aihcli.ErrLoginCancelled
		}
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return accountcore.Account{}, fmt.Errorf("读取 GEMINI_API_KEY 失败: %w", readErr)
		}
		switch strings.ToLower(trimmed) {
		case "", "q", "quit", "取消":
			return accountcore.Account{}, aihcli.ErrLoginCancelled
		}
		cred, err := accountcore.NewStaticAPIKeyAuth(accountcore.StaticAPIKeyInput{
			ProviderID: "gemini",
			APIKey:     trimmed,
		})
		if err != nil {
			_, _ = fmt.Fprintln(stderr, "[aih] GEMINI_API_KEY 格式无效（不能包含空白或控制字符），请重试。")
			continue
		}
		return registerDirectCredential(ctx, aiHomeDir, cred, nil, stderr)
	}
	return accountcore.Account{}, errors.New("连续 3 次 GEMINI_API_KEY 无效，已取消登录")
}

func lookupGeminiEnvKey(lookupEnv func(string) (string, bool)) (string, string) {
	if lookupEnv == nil {
		return "", ""
	}
	for _, name := range []string{"GEMINI_API_KEY", "GOOGLE_API_KEY"} {
		if value, found := lookupEnv(name); found && strings.TrimSpace(value) != "" {
			return name, value
		}
	}
	return "", ""
}

// runClaudeOAuthLogin 在本地执行 Claude 官方 OAuth Authorization Code + PKCE 流程。
func runClaudeOAuthLogin(
	ctx context.Context,
	aiHomeDir string,
	loginEnv map[string]string,
	runtime commandRuntime,
) (accountcore.Account, error) {
	stderr := runtime.stderr
	if stderr == nil {
		stderr = io.Discard
	}
	client := httpClientFromLoginEnv(loginEnv)
	provider, err := claudeoauth.New(client, time.Now)
	if err != nil {
		return accountcore.Account{}, fmt.Errorf("初始化 Claude 登录流程失败: %w", err)
	}
	flow, err := provider.Begin(ctx)
	if err != nil {
		return accountcore.Account{}, fmt.Errorf("创建 Claude 授权链接失败: %w", err)
	}
	authURL := flow.AuthorizationURL()
	redirectURI := accountauth.RedirectURIFromAuthorizationURL(authURL)

	var active atomic.Bool
	active.Store(true)
	defer active.Store(false)

	var completeOnce sync.Once
	resultCh := make(chan directLoginResult, 1)
	capture := oauthloopback.New().Attach(ctx, accountauth.LoopbackCaptureRequest{
		JobID:       "cli-claude-login",
		ProviderID:  "claude",
		Purpose:     accountauth.LoopbackPurposeCLI,
		RedirectURI: redirectURI,
		ExpiresAt:   time.Now().Add(directLoginFlowTTL),
		IsActive:    func(context.Context) bool { return active.Load() },
		Complete: func(cbCtx context.Context, callbackURL string) error {
			var outerErr error
			completeOnce.Do(func() {
				envelope, exchangeErr := flow.Exchange(cbCtx, callbackURL)
				if exchangeErr != nil {
					outerErr = exchangeErr
					resultCh <- directLoginResult{err: exchangeErr}
					return
				}
				credential, profile, decodeErr := nativeaccount.NewDecoder().Decode("claude", envelope)
				if decodeErr != nil {
					outerErr = fmt.Errorf("解码 Claude 登录凭据失败: %w", decodeErr)
					resultCh <- directLoginResult{err: outerErr}
					return
				}
				account, regErr := registerDirectCredential(cbCtx, aiHomeDir, credential, profile, stderr)
				outerErr = regErr
				resultCh <- directLoginResult{account: account, err: regErr}
			})
			return outerErr
		},
	})

	_, _ = fmt.Fprintf(stderr, "[aih] 请在浏览器打开以下链接完成 Claude 登录：\n  %s\n", authURL)
	if capture.Status == accountauth.LoopbackStatusListening {
		_, _ = fmt.Fprintf(stderr, "[aih] 正在监听回调 %s，浏览器授权完成后自动继续（按 Ctrl-C 取消）…\n", capture.ListeningURL)
		select {
		case res := <-resultCh:
			return res.account, res.err
		case <-ctx.Done():
			return accountcore.Account{}, ctx.Err()
		}
	}

	if !stdinIsTerminal(runtime.stdin) {
		return accountcore.Account{}, errors.New("本地回调端口不可用且当前不是交互终端，无法粘贴 Claude 授权回调")
	}
	_, _ = fmt.Fprint(stderr, "[aih] 回调端口不可用，请在浏览器完成授权后粘贴回调 URL 或 code#state（直接回车取消）：")
	callback, readErr := readInteractiveLine(runtime.stdin)
	if ctx.Err() != nil {
		return accountcore.Account{}, ctx.Err()
	}
	trimmed := strings.TrimSpace(callback)
	if errors.Is(readErr, io.EOF) && trimmed == "" {
		_, _ = fmt.Fprintln(stderr)
		return accountcore.Account{}, aihcli.ErrLoginCancelled
	}
	if readErr != nil && !errors.Is(readErr, io.EOF) {
		return accountcore.Account{}, fmt.Errorf("读取 Claude 授权回调失败: %w", readErr)
	}
	if trimmed == "" || strings.EqualFold(trimmed, "q") || strings.EqualFold(trimmed, "quit") || trimmed == "取消" {
		return accountcore.Account{}, aihcli.ErrLoginCancelled
	}
	envelope, err := flow.Exchange(ctx, trimmed)
	if err != nil {
		return accountcore.Account{}, fmt.Errorf("交换 Claude 登录凭据失败: %w", err)
	}
	credential, profile, err := nativeaccount.NewDecoder().Decode("claude", envelope)
	if err != nil {
		return accountcore.Account{}, fmt.Errorf("解码 Claude 登录凭据失败: %w", err)
	}
	return registerDirectCredential(ctx, aiHomeDir, credential, profile, stderr)
}

// runZCodeOAuthLogin 通过 ZCode 服务端中介轮询完成授权并注册账号。
func runZCodeOAuthLogin(
	ctx context.Context,
	aiHomeDir string,
	loginEnv map[string]string,
	runtime commandRuntime,
) (accountcore.Account, error) {
	stderr := runtime.stderr
	if stderr == nil {
		stderr = io.Discard
	}
	client := httpClientFromLoginEnv(loginEnv)
	provider, err := zcodeoauth.New(client)
	if err != nil {
		return accountcore.Account{}, fmt.Errorf("初始化 ZCode 登录流程失败: %w", err)
	}

	strategy := "zai:server-flow"
	if stdinIsTerminal(runtime.stdin) {
		selected, selectErr := selectZCodeLoginStrategy(ctx, runtime.stdin, stderr)
		if selectErr != nil {
			return accountcore.Account{}, selectErr
		}
		strategy = selected
	}

	flow, err := provider.BeginWithOptions(ctx, accountauth.BeginOptions{AuthStrategy: strategy})
	if err != nil {
		return accountcore.Account{}, fmt.Errorf("创建 ZCode 授权链接失败: %w", err)
	}
	poller, ok := flow.(accountauth.DeviceFlow)
	if !ok {
		return accountcore.Account{}, errors.New("ZCode 登录流程不支持轮询完成")
	}

	_, _ = fmt.Fprintf(stderr, "[aih] 请在浏览器打开以下链接完成 ZCode 登录：\n  %s\n", flow.AuthorizationURL())
	_, _ = fmt.Fprintln(stderr, "[aih] 等待浏览器授权完成（按 Ctrl-C 取消）…")

	interval := poller.PollInterval()
	if interval < time.Second {
		interval = time.Second
	}
	for {
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return accountcore.Account{}, ctx.Err()
		case <-timer.C:
		}
		poll, pollErr := poller.Poll(ctx)
		if pollErr != nil {
			if ctx.Err() != nil {
				return accountcore.Account{}, ctx.Err()
			}
			return accountcore.Account{}, fmt.Errorf("轮询 ZCode 登录状态失败: %w", pollErr)
		}
		switch poll.Status {
		case accountauth.DevicePending:
			continue
		case accountauth.DeviceSlowDown:
			if poll.Interval > interval {
				interval = poll.Interval
			}
		case accountauth.DeviceExpired:
			return accountcore.Account{}, errors.New("ZCode 登录授权已过期，请重试")
		case accountauth.DeviceFailed:
			return accountcore.Account{}, errors.New("ZCode 登录授权被拒绝或失败")
		case accountauth.DeviceReady:
			credential, profile, decodeErr := nativeaccount.NewDecoder().Decode("zcode", poll.Artifacts)
			if decodeErr != nil {
				return accountcore.Account{}, fmt.Errorf("解码 ZCode 登录凭据失败: %w", decodeErr)
			}
			return registerDirectCredential(ctx, aiHomeDir, credential, profile, stderr)
		}
	}
}

func selectZCodeLoginStrategy(ctx context.Context, stdin io.Reader, stderr io.Writer) (string, error) {
	for attempt := 0; attempt < maxZCodeSiteAttempts; attempt++ {
		_, _ = fmt.Fprint(stderr, "[aih] 选择 ZCode 登录站点：1) Z.AI 国际站（默认）  2) BigModel 国内站（直接回车选 1，q 取消）：")
		line, readErr := readInteractiveLine(stdin)
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		trimmed := strings.TrimSpace(line)
		if errors.Is(readErr, io.EOF) && trimmed == "" {
			_, _ = fmt.Fprintln(stderr)
			return "", aihcli.ErrLoginCancelled
		}
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return "", fmt.Errorf("读取 ZCode 站点选择失败: %w", readErr)
		}
		switch strings.ToLower(trimmed) {
		case "", "1", "zai":
			return "zai:server-flow", nil
		case "2", "bigmodel", "cn":
			return "bigmodel:server-flow", nil
		case "q", "quit", "n", "no", "取消":
			return "", aihcli.ErrLoginCancelled
		default:
			_, _ = fmt.Fprintf(stderr, "[aih] 无效选项 %q，请输入 1、2 或 q。\n", trimmed)
		}
	}
	return "", aihcli.ErrLoginCancelled
}

func registerDirectCredential(
	ctx context.Context,
	aiHomeDir string,
	credential accountapp.Credential,
	profile accountapp.PublicProfile,
	notice io.Writer,
) (accountcore.Account, error) {
	catalog, err := providers.NewCatalog(providers.BuiltinManifest())
	if err != nil {
		return accountcore.Account{}, fmt.Errorf("创建 Provider Catalog 失败: %w", err)
	}
	store, err := sqliteaccount.Open(ctx, sqliteaccount.OpenOptions{
		AIHomeDir: aiHomeDir,
		Catalog:   catalog,
	})
	if err != nil {
		return accountcore.Account{}, fmt.Errorf("打开账号数据库失败: %w", err)
	}
	defer store.Close()
	return credentialregister.Register(ctx, store, catalog, credential, profile, notice)
}

func httpClientFromLoginEnv(loginEnv map[string]string) *http.Client {
	transport := &http.Transport{Proxy: http.ProxyFromEnvironment}
	if base, ok := http.DefaultTransport.(*http.Transport); ok && base != nil {
		transport = base.Clone()
	}
	for _, key := range []string{"HTTPS_PROXY", "HTTP_PROXY", "ALL_PROXY"} {
		if raw := strings.TrimSpace(loginEnv[key]); raw != "" {
			if parsed, err := url.Parse(raw); err == nil {
				transport.Proxy = http.ProxyURL(parsed)
				break
			}
		}
	}
	return &http.Client{Timeout: directLoginHTTPTimeout, Transport: transport}
}

func confirmedDirectAnswer(answer string) bool {
	switch strings.ToLower(strings.TrimSpace(answer)) {
	case "", "y", "yes", "是", "好":
		return true
	default:
		return false
	}
}

func readInteractiveSecret(reader io.Reader, stderr io.Writer) (string, error) {
	if file, ok := reader.(*os.File); ok && term.IsTerminal(int(file.Fd())) {
		raw, err := term.ReadPassword(int(file.Fd()))
		if stderr != nil {
			_, _ = fmt.Fprintln(stderr)
		}
		return string(raw), err
	}
	return readInteractiveLine(reader)
}

// readInteractiveLine 逐字节读取一行输入，避免 bufio 预读抢走随后启动的 TUI 按键。
func readInteractiveLine(reader io.Reader) (string, error) {
	if reader == nil {
		return "", io.EOF
	}
	var builder strings.Builder
	buffer := make([]byte, 1)
	for {
		count, err := reader.Read(buffer)
		if count > 0 {
			switch buffer[0] {
			case '\n':
				return builder.String(), nil
			case '\r':
			default:
				builder.WriteByte(buffer[0])
				if builder.Len() >= maxInteractiveLineLen {
					return builder.String(), nil
				}
			}
		}
		if err != nil {
			return builder.String(), err
		}
	}
}
