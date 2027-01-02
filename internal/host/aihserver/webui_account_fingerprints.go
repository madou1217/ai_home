package aihserver

import (
	"strings"

	"github.com/madou1217/ai_home/internal/adapters/accounts/qodercred"
	agyclientversion "github.com/madou1217/ai_home/internal/adapters/agy/clientversion"
	"github.com/madou1217/ai_home/internal/adapters/agy/codeassist"
	"github.com/madou1217/ai_home/internal/adapters/claude/claudeidentity"
	"github.com/madou1217/ai_home/internal/adapters/codebuddyfamily/cliversion"
	"github.com/madou1217/ai_home/internal/adapters/codex/accounttls"
	"github.com/madou1217/ai_home/internal/adapters/codex/codexidentity"
	geminiclientversion "github.com/madou1217/ai_home/internal/adapters/gemini/clientversion"
	"github.com/madou1217/ai_home/internal/adapters/kiro/clientidentity"
	opencodeclientidentity "github.com/madou1217/ai_home/internal/adapters/opencode/clientidentity"
	"github.com/madou1217/ai_home/internal/transport/http/kimirelay"
	"github.com/madou1217/ai_home/internal/transport/http/webuiaccountfingerprintapi"
	"github.com/madou1217/ai_home/internal/transport/http/zcoderelay"
)

// accountFingerprintInputs 是构造指纹策略所需的组合根事实。
type accountFingerprintInputs struct {
	codexVersion  func() string
	claudeVersion func() string
	hostHomeDir   string
	aiHomeDir     string
}

// newAccountFingerprintPolicies 返回全部 Provider 的出站客户端指纹策略。
//
// 这是账号列表指纹徽标的唯一厂商事实来源：每个 Provider 的 UA/TLS/身份头/会话
// 命名都取自它自己的适配器（版本号一律来自进程内观测器，观测不到就留空），
// WebUI 不再各自维护一份名单。返回函数而不是切片：版本解析器与 CLI 探测会随
// 时间变化，账号页每次刷新都应看到最新值。
func newAccountFingerprintPolicies(inputs accountFingerprintInputs) func() []webuiaccountfingerprintapi.ProviderPolicy {
	return func() []webuiaccountfingerprintapi.ProviderPolicy {
		codexVersion := observedVersion(inputs.codexVersion)
		claudeVersion := observedVersion(inputs.claudeVersion)
		agyVersion := strings.TrimSpace(agyclientversion.Detect())
		kimiVersion := strings.TrimSpace(kimiClientVersion())
		kiroVersion := strings.TrimSpace(clientidentity.Detect())
		familyVersion := strings.TrimSpace(cliversion.Current())
		zcodeFacts := loadZcodeHostFacts(inputs.aiHomeDir)
		qoderOptions := qodercred.Options{HostHomeDir: inputs.hostHomeDir}
		qoderVersion := strings.TrimSpace(qodercred.CLIVersion("qoder", qoderOptions))
		qoderCNVersion := strings.TrimSpace(qodercred.CLIVersion("qodercn", qoderOptions))

		return []webuiaccountfingerprintapi.ProviderPolicy{
			{
				Provider:    "codex",
				Version:     codexVersion,
				Client:      codexidentity.UserAgent(codexVersion),
				TLS:         "go-tls/account-profile",
				TLSProfiles: accounttls.Names,
				Headers:     "official-codex-latest",
				Session:     "account-scoped",
				Hop:         "api-key-relay-only",
			},
			{
				Provider: "gemini",
				Version:  observedVersion(geminiclientversion.Detect),
				Client:   codeassist.GeminiUserAgent(""),
				TLS:      "go-stdlib",
				Headers:  "official-gemini-cli",
				Session:  "stateless",
			},
			{
				Provider: "claude",
				Version:  claudeVersion,
				Client:   claudeidentity.UserAgent(claudeVersion),
				TLS:      "go-stdlib-http2",
				Headers:  "official-claude-code",
				Session:  "client-session",
			},
			{
				Provider: "agy",
				Version:  agyVersion,
				Client:   codeassist.UserAgent(),
				TLS:      "go-stdlib",
				Headers:  "official-antigravity (x-client-name/x-client-version, fixed session)",
				Session:  "fixed-session-id",
			},
			{
				Provider: "opencode",
				Version:  strings.TrimSpace(opencodeclientidentity.Detect()),
				Client:   opencodeclientidentity.UserAgent(),
				TLS:      "utls/opencode-bun-clienthello",
				Headers:  "official-opencode-cli (x-opencode-client/project/session*)",
				Session:  "per-attempt-opencode-session",
			},
			{
				Provider: "grok",
				TLS:      "go-stdlib",
				Headers:  "bearer-only (oauth discovery adds x-xai-token-auth)",
				Session:  "stateless",
				Hop:      "cli-chat-proxy (oauth)",
			},
			{
				Provider: "qoder",
				Version:  qoderVersion,
				Client:   "wasm-signed",
				TLS:      "go-stdlib",
				Headers:  "wasm-signed headers (zstd body)",
				Session:  "account-scoped",
			},
			{
				Provider: "qodercn",
				Version:  qoderCNVersion,
				Client:   "wasm-signed",
				TLS:      "go-stdlib",
				Headers:  "wasm-signed headers (zstd body)",
				Session:  "account-scoped",
			},
			{
				Provider: "kimi",
				Version:  kimiVersion,
				Client:   kimirelay.UserAgent(kimiVersion),
				TLS:      "go-stdlib",
				Headers:  "official-kimi-cli (X-Msh-* device headers)",
				Session:  "account-scoped",
			},
			{
				Provider: "kiro",
				Version:  kiroVersion,
				Client:   clientidentity.UserAgent(),
				TLS:      "go-stdlib",
				Headers:  "official-kiro (User-Agent + x-amz-target)",
				Session:  "stateless",
			},
			{
				Provider: "zcode",
				Version:  strings.TrimSpace(zcodeFacts.AppVersion),
				Client:   zcoderelay.UserAgent(zcodeFacts.AppVersion, zcodeFacts.UserAgent),
				TLS:      "go-stdlib",
				Headers:  "official-zcode (X-Device-Mid account-scoped)",
				Session:  "account-scoped",
			},
			codeBuddyFamilyPolicy("codebuddy", familyVersion),
			codeBuddyFamilyPolicy("codebuddycn", familyVersion),
			codeBuddyFamilyPolicy("workbuddy", familyVersion),
			codeBuddyFamilyPolicy("workbuddycn", familyVersion),
			{
				Provider: "cline",
				TLS:      "go-stdlib",
				Headers:  "cline-sdk (HTTP-Referer/X-Title/X-IS-MULTIROOT/X-CLIENT-TYPE)",
				Session:  "stateless",
			},
		}
	}
}

// codeBuddyFamilyPolicy 返回家族四支共用的策略：同一 TLS ClientHello、同一 CLI 版本。
//
// 会话按账号（X-User-Id）归一，具体的对话/请求 id 每次请求随机，不参与账号指纹。
func codeBuddyFamilyPolicy(provider string, version string) webuiaccountfingerprintapi.ProviderPolicy {
	return webuiaccountfingerprintapi.ProviderPolicy{
		Provider: provider,
		Version:  version,
		Client:   cliversion.UserAgent(version),
		TLS:      "utls/official-clienthello",
		Headers:  "official-cli headers (x-stainless-*, X-IDE-*, X-User-Id)",
		Session:  "account-scoped",
	}
}

// observedVersion 读取版本观测器；nil 返回空串。
func observedVersion(source func() string) string {
	if source == nil {
		return ""
	}
	return strings.TrimSpace(source())
}
