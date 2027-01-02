// Package profileprobe 通过官方 doubao-cli 的隔离 PTY 欢迎横幅安全提取当前登录账号的真实展示名。
//
// 为什么需要本适配器：
//   - 官方 `doubao auth status` 仅输出数字用户 ID 与设备 ID，不返回账号昵称；
//   - 本地 `doubao-cli-pc-login/<uid>/session` 使用受 macOS 二进制 ACL 保护的钥匙串密钥加密，
//     跨进程读取会触发系统授权弹窗，严禁绕过或强读；
//   - 官方 `doubao` TUI 启动后约 0.5–1 秒即会通过自身已认证运行时查询
//     `/passport/account/info/v2/` 并在欢迎框渲染 `Good morning/afternoon/evening, <account.name>`。
//     在隔离 PTY 中启动并在捕获账号名后立即平滑退出前端进程，即可零弹窗、零密钥读取地拿到真实账号名。
package profileprobe

import (
	"context"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"

	doubaostorage "github.com/madou1217/ai_home/internal/adapters/providerstorage/doubao"
	"github.com/madou1217/ai_home/internal/runtime/providercli"
)

const defaultProbeTimeout = 8 * time.Second

var (
	probeMu         sync.Mutex
	ansiSequenceRe  = regexp.MustCompile(`\x1b(?:\[[0-9;?]*[ -/]*[@-~]|\][^\x07\x1b]*(?:\x07|\x1b\\)|[()#][A-Za-z0-9]?)`)
	greetingNameRe  = regexp.MustCompile(`Good (?:morning|afternoon|evening),\s*([^│┃|\r\n]+)`)
	statusAccountRe = regexp.MustCompile(`Account:\s*([^│┃|\r\n]+)`)
	allDigitsRe     = regexp.MustCompile(`^\d+$`)
)

// ProbeAccountName 在已准备好的隔离目录 runtimeDir 下通过官方 doubao CLI 读取真实账号展示名。
// 找不到二进制、未登录或超时均静默返回空串，绝不阻塞主流程。
func ProbeAccountName(ctx context.Context, runtimeDir string) string {
	dir := strings.TrimSpace(runtimeDir)
	if dir == "" {
		return ""
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return ""
	}
	binaryPath, err := providercli.ResolveBinary(doubaostorage.ProviderID, "doubao")
	if err != nil || strings.TrimSpace(binaryPath) == "" {
		return ""
	}
	probeCtx, cancel := boundedTimeout(ctx, defaultProbeTimeout)
	defer cancel()

	probeMu.Lock()
	defer probeMu.Unlock()
	return probeViaPTY(probeCtx, binaryPath, dir)
}

// ParseAccountNameFromBanner 从去色后的 doubao TUI 输出中提取真实账号展示名。
func ParseAccountNameFromBanner(raw string) string {
	if raw == "" {
		return ""
	}
	cleaned := ansiSequenceRe.ReplaceAllString(raw, "")
	if match := greetingNameRe.FindStringSubmatch(cleaned); len(match) == 2 {
		if name := sanitizeAccountName(match[1]); name != "" {
			return name
		}
	}
	if match := statusAccountRe.FindStringSubmatch(cleaned); len(match) == 2 {
		if name := sanitizeAccountName(match[1]); name != "" {
			return name
		}
	}
	return ""
}

// NeedsDisplayNameEnrichment 判断当前展示名是否仍为空或回退占位名（如 "豆包 917466646326147" / "cli-..."），
// 避免已经拿到真实账号名的账号在后续刷新时重复拉起 TUI 探测。
func NeedsDisplayNameEnrichment(displayName, subject string) bool {
	name := strings.TrimSpace(displayName)
	if name == "" {
		return true
	}
	if subj := strings.TrimSpace(subject); subj != "" && name == subj {
		return true
	}
	lower := strings.ToLower(name)
	if strings.HasPrefix(name, "豆包 ") || strings.HasPrefix(lower, "doubao ") || strings.HasPrefix(lower, "cli-") {
		return true
	}
	return allDigitsRe.MatchString(name)
}

func sanitizeAccountName(raw string) string {
	candidate := strings.TrimSpace(raw)
	if candidate == "" {
		return ""
	}
	// 丢弃盒线之后或同一行被空格分隔拼接的其他字段文本（如偶发边框缺失时）。
	if idx := strings.IndexAny(candidate, "│┃|\r\n"); idx >= 0 {
		candidate = strings.TrimSpace(candidate[:idx])
	}
	if candidate == "" || len(candidate) > 128 {
		return ""
	}
	for _, r := range candidate {
		if unicode.IsControl(r) {
			return ""
		}
	}
	switch strings.ToLower(candidate) {
	case "unavailable", "unknown", "null", "none", "mock user":
		return ""
	}
	return candidate
}

func boundedTimeout(ctx context.Context, limit time.Duration) (context.Context, context.CancelFunc) {
	if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) <= limit {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, limit)
}
