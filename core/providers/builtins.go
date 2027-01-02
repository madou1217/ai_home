package providers

//go:generate go run ../../cmd/provider-manifest --root ../..

// BuiltinManifest 返回 AI Home 当前内置 Provider 的唯一人工维护定义源。
//
// 修改 Provider 身份、认证方式或声明式能力后必须运行 `go generate ./core/providers`，
// 由生成器同步 Node 合同和 TypeScript Client 投影。
func BuiltinManifest() Manifest {
	return Manifest{
		SchemaVersion: SchemaVersion,
		GeneratedFrom: "core/providers/builtins.go",
		Providers: withDefaultSite([]Definition{
			builtinCodex(),
			builtinGemini(),
			builtinClaude(),
			builtinAntigravity(),
			builtinOpenCode(),
			builtinGrok(),
			// 国内/国际双站点的产品线显式标注产品族；单站 Provider 由
			// withDefaultSite 补成 (Family=ID, Site=global)，不重复声明。
			family(builtinQoder(), "qoder", SiteGlobal),
			family(builtinQoderCN(), "qoder", SiteCN),
			builtinKimi(),
			builtinKiro(),
			builtinZcode(),
			family(builtinCodebuddy(), "codebuddy", SiteGlobal),
			family(builtinCodebuddyCN(), "codebuddy", SiteCN),
			family(builtinWorkbuddy(), "workbuddy", SiteGlobal),
			family(builtinWorkbuddyCN(), "workbuddy", SiteCN),
			builtinCline(),
			builtinDoubao(),
		}),
		Fallback: Presentation{
			ID:                "codex",
			Label:             "AI",
			Short:             "AI",
			TerminalIcon:      "◌",
			TerminalIconAsset: "web/src/assets/brand/ai-home-mark.png",
			AccentVar:         "var(--color-brand)",
			SoftVar:           "var(--color-brand-soft)",
			TagColor:          "blue",
		},
	}
}

// relayHostsCanonical 声明「两个宿主都能服务该 Provider 的推理，且 Go 走 canonical 通道」。
//
// canonical 表示 Go 有该 Provider 的完整上游适配器（core/inference 的 ProviderID +
// internal/adapters 下的协议适配器），因此覆盖全部推理入口，不限定 Entries。
// relayHostsCanonical 声明「Go 有完整上游适配器」的宿主能力。
//
// nativeProtocols 是该 Provider **原生拥有**的线协议（与 gateway 的
// protocolID 逐字一致）。必须显式传：canonical 只说明有适配器，不说明按哪门
// 客户端协议原生收发——codex 有 Responses 适配器，但合同上它同时原生拥有
// Claude Messages（双协议厂商的 Anthropic 兼容端点由 codex 账号直接访问）。
// 不传就退化为「只清非原生」，不会凭空认定某门协议是原生的。
func relayHostsCanonical(nativeProtocols ...string) map[string]RelayHost {
	return map[string]RelayHost{
		RelayHostNode: {Supported: true, Channel: RelayChannelRelay},
		RelayHostGo: {
			Supported:       true,
			Channel:         RelayChannelCanonical,
			NativeProtocols: nativeProtocols,
		},
	}
}

// relayHostsGoRelay 声明「Go 以同协议透传承接，且只在这些入口上挂载」。
//
// 用于家族透传（codebuddy / workbuddy 四支）：Go 的 codebuddyfamilyrelay 只挂在
// chat completions 一个入口上，因此 entries 必须显式列出——只写布尔会让 /v1/messages
// 上的家族请求被误判为「Go 能服务」，而那条路径上根本没有透传 Handler。
func relayHostsGoRelay(entries ...string) map[string]RelayHost {
	return map[string]RelayHost{
		RelayHostNode: {Supported: true, Channel: RelayChannelRelay},
		RelayHostGo:   {Supported: true, Channel: RelayChannelRelay, Entries: entries},
	}
}

// defaultAttachmentSubdir 是多数 CLI 共用的附件子目录布局。
func defaultAttachmentSubdir() []string { return []string{"tmp", "model", "images"} }

// codebuddyPrivateDesktopStateFacts 是家族共用的桌面私有状态（HOME 相对）。
func codebuddyPrivateDesktopStateFacts() []PrivateArtifactFacts {
	return []PrivateArtifactFacts{
		{Base: ArtifactBaseHome, Path: "electron-user-data"},
		{Base: ArtifactBaseHome, Path: ".codebuddy/diagnostics"},
		{Base: ArtifactBaseHome, Path: "Library/Preferences/com.apple.security.plist"},
		{Base: ArtifactBaseHome, Path: ".workbuddy-key-fallback"},
		{Base: ArtifactBaseHome, Path: "Library/Application Support/CodeBuddyExtension/Cache"},
		{Base: ArtifactBaseHome, Path: "Library/Application Support/CodeBuddyExtension/Logs"},
	}
}

// codebuddyFamilyPrivateFacts 在共享桌面状态后追加原生根条目与 Keychain。
// withNative 只对 codebuddy / codebuddycn 为 true（与既有策略逐条一致）。
func codebuddyFamilyPrivateFacts(withNative bool) []PrivateArtifactFacts {
	items := codebuddyPrivateDesktopStateFacts()
	if withNative {
		items = append(items,
			PrivateArtifactFacts{Base: ArtifactBaseNative, Path: ".mcp.json"},
			PrivateArtifactFacts{Base: ArtifactBaseNative, Path: "sessions"},
		)
	}
	return append(items, PrivateArtifactFacts{Base: ArtifactBaseHome, Path: "Library/Keychains"})
}

// codebuddySharedAuthPath 返回 CodeBuddy 家族共用的宿主登录态文件（HOME 相对）。
func codebuddySharedAuthPath(name string) string {
	return "Library/Application Support/CodeBuddyExtension/Data/Public/auth/" + name
}

// hookFeatureFlag 返回特性开关的地址：false 与 nil 是两种不同事实
// （合同声明「不需要」/ 合同没有声明），不能用同一个零值表示。
func hookFeatureFlag(enabled bool) *bool {
	return &enabled
}

// builtinCodex 定义 Codex/ChatGPT 的稳定身份和声明式能力。
func builtinCodex() Definition {
	return Definition{
		ID:           "codex",
		Upstream:     &Upstream{OfficialHosts: []string{"api.openai.com"}},
		Presentation: withAPIHost(presentation("codex", "ChatGPT", "GPT", "◎", "green"), "api.openai.com"),
		Gateway:      GatewayActive,
		Clients:      clientSupport(true, true),
		Credentials:  &CredentialFacts{VendorID: "openai", APIKeyEnv: []string{"OPENAI_API_KEY"}, BaseURLEnv: []string{"OPENAI_BASE_URL"}},
		Storage: &StorageFacts{
			AuthArtifacts: []AuthArtifactFacts{
				{Field: "auth", Base: ArtifactBaseNative, Path: "auth.json", Format: "json"},
			},
			PrivateArtifacts: []PrivateArtifactFacts{
				{Base: ArtifactBaseHome, Path: "electron-user-data"},
				{Base: ArtifactBaseNative, Path: "config.toml"},
				{Base: ArtifactBaseHome, Path: "Library/Keychains"},
			},
			AttachmentSubdir: []string{".tmp", "model", "images"},
			ConfigDenyPaths: []ConfigDenyFacts{
				{Path: ".codex/config.toml"},
				{Path: ".codex/hooks.json"},
			},
		},
		Capabilities: []Capability{CapabilityAPIKeyAccount, CapabilityModelCatalog, CapabilityQuotaUsage, CapabilitySessionRuntime, CapabilityGatewayProfile, CapabilitySessionHistory, CapabilityUsageScan},
		AuthOptions: []AuthOption{
			authOption(AuthModeOAuthBrowser, "ChatGPT / OpenAI 登录", "打开授权链接，授权后把回调地址提交给 WebUI。"),
			authOption(AuthModeOAuthDevice, "设备码登录", "仅在账号支持 device auth 时使用，适合远程环境。"),
			authOption(AuthModeAPIKey, "OpenAI 密钥", "绑定 OPENAI_API_KEY / OPENAI_BASE_URL。"),
		},
		SessionSync: SessionSync{
			Mode:       SessionSyncHook,
			Adapter:    "json_hooks",
			TargetKind: "hooks.json",
			// nativeBoundary.hooks.files 声明的 hooks.json 落在 cli.globalDir 下。
			// Node 描述符：timeout 以秒计（合同默认），SessionStart 只在会话真正
			// 开始/恢复时触发，且 hooks 还需在 config.toml 打开特性开关。
			Hook: &HookFormat{
				Target:        []string{".codex", "hooks.json"},
				TimeoutUnit:   HookTimeoutSeconds,
				EventMatchers: map[string]string{"SessionStart": "startup|resume|clear|compact"},
				FeatureFlag:   hookFeatureFlag(true),
			},
			// PermissionRequest / Interrupt feed the terminal title's "waiting for you"
			// and "interrupted" frames (codex 0.166 hook engine; schema verified from the binary).
			Events: []string{"SessionStart", "UserPromptSubmit", "PermissionRequest", "Interrupt", "PreToolUse", "PostToolUse", "Stop"},
		},
		CLI: &CLIConfig{
			Order:       4,
			DisplayName: "Codex",
			GlobalDir:   ".codex",
			ConfigFile:  "config.toml",
			LoginArgs:   []string{"login"},
			Package:     "@openai/codex",
			EnvKeys:     []string{"OPENAI_API_KEY", "OPENAI_BASE_URL"},
			Headless:    &HeadlessConfig{TriggerSubcommands: []string{"exec"}},
			DesktopClient: &DesktopClient{
				Key:            "codex",
				UserDataEnvKey: "CODEX_ELECTRON_USER_DATA_PATH",
				MacOS: &DesktopPlatform{
					ClientName:   "ChatGPT",
					ExecNames:    []string{"ChatGPT", "Codex"},
					PathIncludes: []string{"/ChatGPT.app/Contents/MacOS/", "/Codex.app/Contents/MacOS/"},
					BundleID:     "com.openai.codex",
					BundleNames:  []string{"ChatGPT.app", "Codex.app"},
					InstallPaths: []string{
						"/Applications/ChatGPT.app",
						"{hostHomeDir}/Applications/ChatGPT.app",
						"/Applications/Codex.app",
						"{hostHomeDir}/Applications/Codex.app",
					},
				},
				Windows: &DesktopPlatform{
					ClientName:   "ChatGPT",
					ProcessNames: []string{"ChatGPT.exe", "Codex.exe"},
					ExecNames:    []string{"ChatGPT.exe", "Codex.exe"},
					DisplayNames: []string{"ChatGPT"},
				},
			},
		},
		NativeBoundary: nativeCodex(),
		RelayHosts:     relayHostsCanonical("codex.responses", "claude.messages"),
	}
}

// builtinGemini 定义仍可显式使用、但已退出自动网关路由的 Gemini CLI。
func builtinGemini() Definition {
	return Definition{
		ID:           "gemini",
		Upstream:     &Upstream{OfficialHosts: []string{"generativelanguage.googleapis.com"}},
		Presentation: withAPIHost(presentation("gemini", "Gemini", "GM", "✦", "blue"), "generativelanguage.googleapis.com"),
		Gateway:      GatewayDeprecated,
		Clients:      clientSupport(true, false),
		Credentials:  &CredentialFacts{VendorID: "gemini", APIKeyEnv: []string{"GEMINI_API_KEY", "GOOGLE_API_KEY"}, BaseURLEnv: []string{"GEMINI_BASE_URL", "GOOGLE_BASE_URL"}},
		Storage: &StorageFacts{
			AuthArtifacts: []AuthArtifactFacts{
				{Field: "oauthCreds", Base: ArtifactBaseNative, Path: "oauth_creds.json", Format: "json"},
				{Field: "googleAccounts", Base: ArtifactBaseNative, Path: "google_accounts.json", Format: "json", Optional: true},
			},
			PrivateArtifacts: []PrivateArtifactFacts{
				{Base: ArtifactBaseHome, Path: "Library/Keychains"},
			},
			AttachmentSubdir: defaultAttachmentSubdir(),
			ConfigDenyPaths: []ConfigDenyFacts{
				{Path: ".gemini/settings.json"},
				{Path: ".gemini/.gemini/settings.json"},
			},
		},
		// Gemini CLI 的 Code Assist 推理已由 Go 承接（gemini.code_assist），
		// Node 只保留 CLI/桌面宿主能力。
		RelayHosts:   relayHostsCanonical("gemini.code_assist"),
		Capabilities: []Capability{CapabilityAPIKeyAccount, CapabilityModelCatalog, CapabilityQuotaUsage, CapabilityGatewayProfile, CapabilitySessionHistory, CapabilityUsageScan},
		AuthOptions: []AuthOption{
			disabledAuthOption(
				AuthModeOAuthBrowser,
				"Google 登录 (已停用)",
				"Google 已关闭 Gemini CLI 个人版登录，请改用 Gemini API Key 或 Antigravity。",
				"Google 已关闭 Gemini CLI 个人版登录，请改用 Gemini API Key 或 Antigravity",
			),
			authOption(AuthModeAPIKey, "Gemini 密钥", "绑定 GEMINI_API_KEY 或 GOOGLE_API_KEY。"),
			authOption(AuthModeVertexAI, "Vertex AI", "Google Cloud Vertex AI 认证 (暂未接入，先占位)。"),
		},
		SessionSync: SessionSync{
			Mode:       SessionSyncHook,
			Adapter:    "json_hooks",
			TargetKind: "settings.json",
			// nativeBoundary.hooks.files 声明的 settings.json 落在 cli.globalDir 下。
			// Node 描述符：gemini 是唯一用毫秒计 timeout 的 provider，且不需要特性开关。
			Hook: &HookFormat{
				Target:      []string{".gemini", "settings.json"},
				TimeoutUnit: HookTimeoutMilliseconds,
				FeatureFlag: hookFeatureFlag(false),
			},
			Events: []string{"SessionStart", "BeforeAgent", "AfterAgent", "SessionEnd"},
		},
		CLI: &CLIConfig{
			Order:      2,
			GlobalDir:  ".gemini",
			ConfigFile: "settings.json",
			LoginArgs:  []string{"auth"},
			Package:    "@google/gemini-cli",
			EnvKeys:    []string{"GEMINI_API_KEY", "GOOGLE_API_KEY"},
		},
		NativeBoundary: nativeGemini(),
	}
}

// builtinClaude 定义 Claude Code 与独立 Claude Desktop 边界。
func builtinClaude() Definition {
	reloadsHostAuth := false
	return Definition{
		ID:           "claude",
		Upstream:     &Upstream{OfficialHosts: []string{"api.anthropic.com"}},
		Presentation: withAPIHost(presentation("claude", "Claude", "CL", "◇", "orange"), "api.anthropic.com"),
		Gateway:      GatewayActive,
		Clients:      clientSupport(true, true),
		Credentials:  &CredentialFacts{VendorID: "anthropic", APIKeyEnv: []string{"ANTHROPIC_API_KEY"}, AuthTokenEnv: []string{"ANTHROPIC_AUTH_TOKEN"}, BaseURLEnv: []string{"ANTHROPIC_BASE_URL"}},
		Storage: &StorageFacts{
			AuthArtifacts: []AuthArtifactFacts{
				{Field: "credentials", Base: ArtifactBaseNative, Path: ".credentials.json", Format: "json"},
			},
			PrivateArtifacts: []PrivateArtifactFacts{
				{Base: ArtifactBaseHome, Path: "electron-user-data"},
				{Base: ArtifactBaseHome, Path: "Library/Keychains"},
			},
			AttachmentSubdir: defaultAttachmentSubdir(),
			ConfigDenyPaths: []ConfigDenyFacts{
				{Path: ".claude/settings.json"},
				{Path: ".claude/settings.local.json"},
				{Path: ".claude/remote-settings.json"},
				{Path: ".claude/.mcp.json"},
				{Path: ".claude/.claude.json"},
				{Path: ".mcp.json"},
				{Path: ".claude.json"},
			},
		},
		Capabilities: []Capability{CapabilityAPIKeyAccount, CapabilityModelCatalog, CapabilityQuotaUsage, CapabilitySessionRuntime, CapabilityGatewayProfile, CapabilitySessionHistory, CapabilityUsageScan},
		AuthOptions: []AuthOption{
			authOption(AuthModeOAuthBrowser, "Claude 登录", "使用 Claude Code 原生 login 流程（Claude.ai 凭据）。"),
			authOption(AuthModeAPIKey, "Anthropic 密钥", "绑定 ANTHROPIC_API_KEY / ANTHROPIC_BASE_URL。"),
			authOption(AuthModeAuthToken, "Claude Code Token", "绑定 ANTHROPIC_AUTH_TOKEN / ANTHROPIC_BASE_URL。"),
		},
		SessionSync: SessionSync{
			Mode:       SessionSyncHook,
			Adapter:    "json_hooks",
			TargetKind: "settings.json",
			// nativeBoundary.hooks.files 声明的 settings.json 落在 cli.globalDir 下。
			// Node 描述符：timeout 以秒计，不需要 matcher 与特性开关。
			Hook: &HookFormat{
				Target:      []string{".claude", "settings.json"},
				TimeoutUnit: HookTimeoutSeconds,
				FeatureFlag: hookFeatureFlag(false),
			},
			// Notification (permission_prompt / idle_prompt / elicitation_dialog) and
			// PermissionRequest feed the terminal title's "waiting for you" frame.
			// Session state treats only permission/input notifications as questions;
			// idle_prompt means the turn is over and the CLI awaits the next prompt.
			Events: []string{"SessionStart", "UserPromptSubmit", "PermissionRequest", "Notification", "PreToolUse", "PostToolUse", "PostToolUseFailure", "Stop", "StopFailure", "SessionEnd"},
		},
		CLI: &CLIConfig{
			Order:      3,
			GlobalDir:  ".claude",
			ConfigFile: "settings.json",
			LoginArgs:  []string{"setup-token"},
			Package:    "@anthropic-ai/claude-code",
			EnvKeys:    []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_BASE_URL"},
			Headless: &HeadlessConfig{
				TriggerFlags: []string{"-p", "--print"},
				StdinFlags:   []string{"--input-format=stream-json"},
			},
			DesktopClient: &DesktopClient{
				Key:             "claude",
				ReloadsHostAuth: &reloadsHostAuth,
				UserDataEnvKey:  "CLAUDE_USER_DATA_DIR",
				MacOS: &DesktopPlatform{
					ClientName:   "Claude",
					ExecNames:    []string{"Claude"},
					BundleID:     "com.anthropic.claudefordesktop",
					BundleNames:  []string{"Claude.app"},
					PathIncludes: []string{"/Claude.app/Contents/MacOS/"},
					InstallPaths: []string{"/Applications/Claude.app", "{hostHomeDir}/Applications/Claude.app"},
				},
				Windows: &DesktopPlatform{
					ClientName:   "Claude",
					ProcessNames: []string{"Claude.exe"},
					ExecNames:    []string{"Claude.exe"},
					DisplayNames: []string{"Claude"},
				},
			},
		},
		NativeBoundary: nativeClaude(),
		RelayHosts:     relayHostsCanonical("claude.messages"),
	}
}

// builtinAntigravity 定义 Antigravity 的 Google 认证和 Code Assist 能力入口。
func builtinAntigravity() Definition {
	return Definition{
		ID:           "agy",
		Upstream:     &Upstream{OfficialHosts: []string{"daily-cloudcode-pa.googleapis.com", "cloudcode-pa.googleapis.com"}},
		Presentation: withAPIHost(presentation("agy", "Antigravity", "AGY", "▲", "purple"), "daily-cloudcode-pa.googleapis.com"),
		Gateway:      GatewayActive,
		Clients:      clientSupport(true, true),
		Credentials:  &CredentialFacts{VendorID: "antigravity"},
		Storage: &StorageFacts{
			NativeRoot: &[]string{".gemini", "antigravity-cli"},
			AuthArtifacts: []AuthArtifactFacts{
				{Field: "oauthToken", Base: ArtifactBaseNative, Path: "antigravity-oauth-token", Format: "json"},
				{Field: "desktopOauthToken", Base: ArtifactBaseConfig, Path: "jetski-standalone-oauth-token", Format: "json", Optional: true},
				{Field: "email", Base: ArtifactBaseNative, Path: "email.cache", Format: "text", Optional: true},
				{Field: "oauthCreds", Base: ArtifactBaseConfig, Path: "oauth_creds.json", Format: "json", Optional: true},
				{Field: "googleAccounts", Base: ArtifactBaseConfig, Path: "google_accounts.json", Format: "json", Optional: true},
			},
			PrivateArtifacts: []PrivateArtifactFacts{
				{Base: ArtifactBaseHome, Path: "electron-user-data"},
				{Base: ArtifactBaseHome, Path: "Library/Keychains"},
			},
			AttachmentSubdir: defaultAttachmentSubdir(),
			ConfigDenyPaths: []ConfigDenyFacts{
				{Path: ".gemini/config", Recursive: true},
				{Path: ".gemini/antigravity-cli/settings.json"},
				{Path: ".gemini/antigravity-cli/settings.local.json"},
				{Path: ".gemini/antigravity-cli/keybindings.json"},
				{Path: ".gemini/antigravity-cli/mcp_config.json"},
			},
		},
		Capabilities: []Capability{CapabilityModelCatalog, CapabilityQuotaUsage, CapabilitySessionRuntime, CapabilitySessionHistory, CapabilityUsageScan},
		AuthOptions: []AuthOption{
			authOptionWithStrategy(AuthModeOAuthBrowser, "aih-google-oauth", "Antigravity 直连 Google 登录", "由 AI Home 直接完成 Google OAuth，不需要安装 Antigravity CLI。"),
			authOptionWithStrategy(AuthModeOAuthBrowser, "native-cli", "Antigravity CLI 登录", "使用 Antigravity CLI 原生 Google 登录流程。"),
		},
		SessionSync: SessionSync{
			Mode:       SessionSyncHook,
			Adapter:    "agy_named_hooks",
			TargetKind: "hooks.json",
			// nativeBoundary.hooks.files 的第一个用户级文件是宿主 home 相对的
			// .gemini/config/hooks.json（其余是项目级 .agents/hooks.json 与插件目录）。
			// Node 描述符：timeout 以秒计，不需要 matcher 与特性开关。
			Hook: &HookFormat{
				Target:      []string{".gemini", "config", "hooks.json"},
				TimeoutUnit: HookTimeoutSeconds,
				FeatureFlag: hookFeatureFlag(false),
			},
			Events: []string{"PreInvocation", "PostInvocation", "Stop"},
		},
		CLI: &CLIConfig{
			Order:         1,
			GlobalDir:     ".gemini",
			ConfigSubDir:  "antigravity-cli",
			ConfigFile:    "hooks.json",
			LoginArgs:     []string{},
			Package:       "",
			EnvKeys:       []string{"AGY_ACCESS_TOKEN", "GOOGLE_OAUTH_ACCESS_TOKEN"},
			Headless:      &HeadlessConfig{TriggerFlags: []string{"--print"}},
			DesktopClient: agyDesktopClient(),
		},
		NativeBoundary: nativeAntigravity(),
		RelayHosts:     relayHostsCanonical("agy.code_assist"),
	}
}

// agyDesktopClient 声明 Antigravity 桌面端（Antigravity App，不是 IDE）的跨平台查找信息。
//
// Antigravity 的 Desktop / IDE / CLI 是三个独立产品：本函数只覆盖 Desktop App
// （bundle com.google.antigravity）；Antigravity IDE 是独立应用
// （bundle com.google.antigravity-ide），CLI 是 agy，均不在此声明内。
//
// Windows 安装器（Electron NSIS）默认装到 %LOCALAPPDATA%\Programs\Antigravity，
// 卸载注册表里的 DisplayName 是 "Antigravity"；只按 PATH 找 Antigravity.exe 会
// 把已安装判成未安装。这里显式给出安装路径与注册表名，由 Toolkit 与 WebUI 入口
// 共同读取，避免各自维护一份候选列表。
func agyDesktopClient() *DesktopClient {
	client := desktopClient(
		"Antigravity",
		[]string{"Antigravity"},
		[]string{"/Antigravity.app/Contents/MacOS/"},
		[]string{"/Applications/Antigravity.app", "{hostHomeDir}/Applications/Antigravity.app"},
		[]string{"Antigravity.exe"},
		[]string{"Antigravity.exe"},
		[]string{"antigravity", "agy"},
	)
	// 官方 DMG 的 Info.plist 实测值；用于进程归属与 Finder 定位，避免按名字猜。
	client.MacOS.BundleID = "com.google.antigravity"
	client.Windows.InstallPaths = []string{
		"{localAppData}/Programs/Antigravity/Antigravity.exe",
		"{programFiles}/Antigravity/Antigravity.exe",
		"{programFilesX86}/Antigravity/Antigravity.exe",
	}
	client.Windows.DisplayNames = []string{"Antigravity"}
	return client
}

// builtinOpenCode 定义由 OpenCode API 密钥认证的 CLI 与网关能力。
// 官方规范说明：
// - 凭据获取：从 https://opencode.ai/auth 获取 API Key。
// - 官方端点：默认使用 OpenCode Go 端点 https://opencode.ai/zen/go/v1，亦支持 Zen 端点 https://opencode.ai/zen/v1。
// - 原生存储：CLI (opencode auth login) 在 ~/.local/share/opencode/auth.json 中管理 opencode / opencode-go 提供商键值。
// - 环境变量：OPENCODE_API_KEY 与 OPENCODE_BASE_URL。
func builtinOpenCode() Definition {
	return Definition{
		ID:           "opencode",
		Upstream:     &Upstream{OfficialHosts: []string{"opencode.ai"}},
		Presentation: withAPIHost(presentation("opencode", "OpenCode", "OC", "⌘", "default"), "opencode.ai"),
		Gateway:      GatewayActive,
		Clients:      clientSupport(true, true),
		Credentials:  &CredentialFacts{APIKeyEnv: []string{"OPENCODE_API_KEY"}, BaseURLEnv: []string{"OPENCODE_BASE_URL"}, CLIRequiresAuthFile: true},
		Storage: &StorageFacts{
			NativeRoot: &[]string{".local", "share", "opencode"},
			AuthArtifacts: []AuthArtifactFacts{
				{Field: "auth", Base: ArtifactBaseNative, Path: "auth.json", Format: "json"},
			},
			PrivateArtifacts: []PrivateArtifactFacts{
				{Base: ArtifactBaseHome, Path: "electron-user-data"},
				{Base: ArtifactBaseHome, Path: ".local/share/aih-opencode-runtime/opencode/auth.json"},
				{Base: ArtifactBaseConfig, Path: "auth.json"},
				{Base: ArtifactBaseHome, Path: "Library/Keychains"},
			},
			AttachmentSubdir: defaultAttachmentSubdir(),
			ConfigDenyPaths: []ConfigDenyFacts{
				{Path: ".config/opencode", Recursive: true},
			},
		},
		NativeBoundary: nativeOpenCode(),
		RelayHosts:     relayHostsGoRelay("gateway.openai.chat_completions"),
		Capabilities:   []Capability{CapabilityAPIKeyAccount, CapabilityModelCatalog, CapabilitySessionRuntime, CapabilityGatewayProfile, CapabilitySessionHistory, CapabilityUsageScan},
		AuthOptions: []AuthOption{
			// Console 登录（设备码）：由 Go 的 account-auth-jobs 直接走 Console 的
			// device/code 与 device/token 端点，不依赖本机 CLI，也不需要回调地址；
			// 授权产出的 opencode oauth 凭据直接写账号库。
			authOptionWithStrategy(AuthModeOAuthDevice, "opencode:device", "OpenCode Console 登录（设备码）", "官方设备码流程：在任意设备打开验证地址完成授权（无需本机回调地址与协议处理器）。"),
			authOption(AuthModeAPIKey, "OpenCode 密钥", "绑定 OpenCode / OpenCode Go API Key（从 https://opencode.ai/auth 获取，默认端点 https://opencode.ai/zen/go/v1，支持全量 Zen / Go 模型）。"),
		},
		SessionSync: SessionSync{
			Mode:       SessionSyncHook,
			Adapter:    "opencode_plugin",
			TargetKind: "plugin.js",
			// nativeBoundary.hooks.files 的 plugin/aih-session-hook.js 相对 cli.globalDir。
			// Node 描述符：timeout 以秒计，插件桥没有 matcher 与特性开关。
			Hook: &HookFormat{
				Target:      []string{".config", "opencode", "plugin", "aih-session-hook.js"},
				TimeoutUnit: HookTimeoutSeconds,
				FeatureFlag: hookFeatureFlag(false),
			},
			Events: []string{},
		},
		CLI: &CLIConfig{
			Order:      5,
			GlobalDir:  ".config/opencode",
			ConfigFile: "opencode.json",
			LoginArgs:  []string{"auth", "login"},
			// OpenCode 2 的 npm 包是 `@opencode/cli`；旧的 `opencode-ai` 只发到 1.x
			// （上游安装器原文：OpenCode 2 ships as @opencode/cli），Node 侧用它做
			// 版本源（更新检查）与 npm 兜底安装计划，指错了就会拿 1.x 线去比 2.x 安装。
			Package: "@opencode/cli",
			// 官方安装器把二进制放在 ~/.opencode/bin，与配置根 .config/opencode 分开。
			InstallRoot:   &[]string{".opencode"},
			EnvKeys:       []string{"OPENCODE_API_KEY", "OPENCODE_BASE_URL"},
			Headless:      &HeadlessConfig{TriggerSubcommands: []string{"run"}},
			DesktopClient: opencodeDesktopClient(),
		},
	}
}

// opencodeDesktopClient 声明 OpenCode 桌面端的跨平台查找信息。
//
// Windows 安装器（Electron/NSIS）实测装到 %LOCALAPPDATA%\Programs\@opencodedesktop，
// 目录名既不是 ClientName 也不在 PATH，因此显式登记安装落点与卸载注册表名；
// 只靠 ExecNames 会把它误判成未安装。
func opencodeDesktopClient() *DesktopClient {
	client := desktopClient(
		"OpenCode",
		[]string{"OpenCode"},
		[]string{"/OpenCode.app/Contents/MacOS/"},
		[]string{"/Applications/OpenCode.app", "{hostHomeDir}/Applications/OpenCode.app"},
		[]string{"OpenCode.exe"},
		[]string{"OpenCode.exe"},
		[]string{"OpenCode", "opencode-desktop"},
	)
	client.Windows.InstallPaths = []string{
		`{localAppData}\Programs\@opencodedesktop\OpenCode.exe`,
		`{localAppData}\Programs\OpenCode\OpenCode.exe`,
		`{localAppData}\Programs\opencode-desktop\OpenCode.exe`,
		`{programFiles}\OpenCode\OpenCode.exe`,
	}
	client.Windows.DisplayNames = []string{"OpenCode", "opencode-desktop"}
	return client
}

// builtinGrok 定义 Grok OAuth 和 xAI API Key 两种账号模式。
func builtinGrok() Definition {
	return Definition{
		ID:           "grok",
		Upstream:     &Upstream{OfficialHosts: []string{"api.x.ai"}, DefaultBaseURLs: map[string]string{"default": GrokAPIBaseURL}},
		Presentation: withAPIHost(presentation("grok", "Grok", "GK", "⚡", "cyan"), "api.x.ai"),
		Gateway:      GatewayActive,
		Clients:      clientSupport(true, false),
		Credentials:  &CredentialFacts{VendorID: "xai", APIKeyEnv: []string{"XAI_API_KEY"}, BaseURLEnv: []string{"XAI_BASE_URL"}, CLIRequiresAuthFile: true},
		Storage: &StorageFacts{
			AuthArtifacts: []AuthArtifactFacts{
				{Field: "auth", Base: ArtifactBaseNative, Path: "auth.json", Format: "json"},
			},
			PrivateArtifacts: []PrivateArtifactFacts{
				{Base: ArtifactBaseHome, Path: "Library/Keychains"},
			},
			AttachmentSubdir: defaultAttachmentSubdir(),
			HostAuthRoot:     &[]string{},
		},
		RelayHosts:   relayHostsGoRelay("gateway.openai.chat_completions"),
		Capabilities: []Capability{CapabilityAPIKeyAccount, CapabilityModelCatalog, CapabilityQuotaUsage, CapabilitySessionHistory, CapabilityAccountSessionStore, CapabilityUsageScan},
		AuthOptions: []AuthOption{
			authOption(AuthModeAPIKey, "xAI 密钥", "绑定 XAI_API_KEY / XAI_BASE_URL。"),
			authOption(AuthModeOAuthBrowser, "Grok 登录", "使用 Grok Build CLI 原生 auth login 流程（需 SuperGrok 订阅）。"),
		},
		SessionSync: SessionSync{
			Mode:       SessionSyncHook,
			Adapter:    "json_hooks",
			TargetKind: "hooks.json",
			// Grok 1.0.9x 只扫描宿主 home 的 .grok/hooks/*.json（不是 .grok/hooks.json）。
			// Node 描述符：timeout 以秒计，不需要 matcher 与特性开关。
			Hook: &HookFormat{
				Target:      []string{".grok", "hooks", "aih-session-hook.json"},
				TimeoutUnit: HookTimeoutSeconds,
				FeatureFlag: hookFeatureFlag(false),
			},
			Events: []string{"SessionStart", "UserPromptSubmit", "Stop", "StopFailure", "SessionEnd"},
		},
		CLI: &CLIConfig{
			Order:      6,
			GlobalDir:  ".grok",
			ConfigFile: "settings.json",
			LoginArgs:  []string{"login", "--oauth"},
			BinaryName: "grok",
			Package:    "",
			EnvKeys:    []string{"GROK_HOME", "XAI_API_KEY", "XAI_BASE_URL"},
			Headless:   &HeadlessConfig{TriggerFlags: []string{"--single"}},
		},
		NativeBoundary: nativeGrok(),
	}
}

// builtinQoder 定义 Qoder 全球站 CLI 和 Personal Access Token。
func builtinQoder() Definition {
	return Definition{
		ID:           "qoder",
		Presentation: withAPIHost(presentation("qoder", "Qoder", "QD", "◆", "blue"), "qoder.com"),
		Gateway:      GatewayActive,
		Clients:      clientSupport(true, true),
		Credentials:  &CredentialFacts{APIKeyEnv: []string{"QODER_PERSONAL_ACCESS_TOKEN"}},
		// qoder 只做账号投影，没有独立原生数据根。
		Storage: &StorageFacts{
			NativeRoot:   &[]string{},
			HostAuthRoot: &[]string{".qoder"},
			AuthArtifacts: []AuthArtifactFacts{
				{Field: "credentials", Base: ArtifactBaseHome, Path: ".auth/user", Format: "text"},
				{Field: "machineId", Base: ArtifactBaseHome, Path: ".auth/machine_id", Format: "text", Optional: true},
				{Field: "dnsCache", Base: ArtifactBaseHome, Path: ".cache/dns-cache.json", Format: "json", Optional: true},
			},
			PrivateArtifacts: []PrivateArtifactFacts{
				{Base: ArtifactBaseHome, Path: "electron-user-data"},
				{Base: ArtifactBaseHome, Path: ".auth"},
				{Base: ArtifactBaseHome, Path: "Library/Keychains"},
			},
			AttachmentSubdir: defaultAttachmentSubdir(),
		},
		RelayHosts: relayHostsGoRelay("gateway.openai.chat_completions"),
		// usage_scan：扫描本地会话历史（projects/<project>/<session>.jsonl）建立会话/prompt
		// 索引，并在 assistant 记录带 usage 时统计 token。**2026-10-15 在 Windows 真机核实：
		// qoder CLI 1.1.2 的会话 JSONL 不写 usage**，因此 token 用量的实际来源是运行时——
		// 网关路径由 qoder-cli-transport 解析 stream-json 的 result.usage 记账
		// （sourceKind=server_qoder_cli_proxy）；CLI 直跑会话无 token 数据，不猜。
		// 账号会话落在账号 runtime 目录（account_session_store），归属精确、不需要注册表推断。
		Capabilities: []Capability{CapabilityModelCatalog, CapabilitySessionHistory, CapabilityAccountSessionStore, CapabilityUsageScan},
		AuthOptions: []AuthOption{
			authOption(AuthModeOAuthBrowser, "Qoder 登录", "使用 Qoder CLI 原生 browser login 流程（全球站 qodercli）。"),
			authOption(AuthModeAPIKey, "Qoder Personal Access Token", "绑定 QODER_PERSONAL_ACCESS_TOKEN（全球站）。"),
		},
		SessionSync: SessionSync{Mode: SessionSyncPolling, Events: []string{}},
		CLI: &CLIConfig{
			Order:                  7,
			GlobalDir:              ".qoder",
			ConfigFile:             "config.json",
			ConfigAtProjectionRoot: true,
			LoginArgs:              []string{"login"},
			BinaryName:             "qodercli",
			Package:                "@qoder-ai/qodercli",
			ConfigDirFlag:          "--config-dir",
			InstallRegion:          "global",
			EnvKeys:                []string{"QODER_PERSONAL_ACCESS_TOKEN"},
			Headless:               &HeadlessConfig{TriggerFlags: []string{"--print"}},
			// 官方 DMG 的实际包名是 Qoder IDE.app（可执行文件 Qoder，
			// bundle id com.qoder.ide）；Qoder.app 只作为旧版本回退。
			// Windows 的 UserSetup 安装到 %LOCALAPPDATA%\Programs\Qoder IDE，
			// 可执行文件是 Qoder IDE.exe；Qoder.exe 只属于旧版机器级安装
			// （C:\Program Files\Qoder），保留为回退而不是唯一事实。
			DesktopClient: describeDesktopClient(desktopClient(
				"Qoder",
				[]string{"Qoder"},
				[]string{"/Qoder IDE.app/Contents/MacOS/", "/Qoder.app/Contents/MacOS/"},
				[]string{"/Applications/Qoder IDE.app", "{hostHomeDir}/Applications/Qoder IDE.app", "/Applications/Qoder.app", "{hostHomeDir}/Applications/Qoder.app"},
				[]string{"Qoder.exe", "Qoder IDE.exe"},
				[]string{"Qoder.exe", "Qoder IDE.exe"},
				[]string{"qoder", "Qoder"},
			), "com.qoder.ide", []string{"Qoder IDE"}),
		},
		// 会话续接是 CLI 自己的事实（qodercli 1.1.72 --help 实测）：-c/--continue 续最近一段、
		// -r/--resume [id] 按 id 续、--fork-session 在续接时分叉成新会话。aih 的统一
		// `aih qoder resume` / `aih qoder fork` 直接翻译到这三个入口。
		// 不声明 NativeStore：aih 不读它的会话库（会话身份由用户/CLI 提供）。
		NativeBoundary: &NativeCapability{
			Sessions: NativeSessions{
				Resume: &NativeSessionCommand{WithID: []string{"--resume", "{sessionId}"}, WithoutID: []string{"--continue"}},
				Fork:   &NativeSessionCommand{WithID: []string{"--resume", "{sessionId}", "--fork-session"}, WithoutID: []string{"--continue", "--fork-session"}},
				Flags:  []string{"--continue", "--resume", "--fork-session"},
			},
			// 权限（qodercli 1.1.74 的 --help 与内置设置项，2026-10-22 实测）：
			//   --permission-mode <mode>  取值 default / accept_edits / auto / bypass_permissions / dont_ask
			//   --dangerously-skip-permissions  跳过全部权限检查
			// 设置项 `defaultPermissionMode` 收同样的取值，别名 yolo = bypass_permissions。
			// 取值用下划线形态（原生取值），不用界面上的驼峰别名。
			Permissions: NativePermissions{
				Flags: []string{"--permission-mode", "--dangerously-skip-permissions", "--allowed-tools", "--disallowed-tools", "--tools"},
				Modes: []string{"default", "accept_edits", "auto", "bypass_permissions", "dont_ask"},
			},
		},
	}
}

// builtinQoderCN 定义与全球站隔离的 Qoder 国内站 CLI。
func builtinQoderCN() Definition {
	return Definition{
		ID:           "qodercn",
		Presentation: withAPIHost(presentation("qodercn", "Qoder CN", "QCN", "◇", "purple"), "qoder.com.cn"),
		Gateway:      GatewayActive,
		Clients:      clientSupport(true, true),
		Credentials:  &CredentialFacts{APIKeyEnv: []string{"QODER_PERSONAL_ACCESS_TOKEN"}},
		// qodercn 只做账号投影，没有独立原生数据根。
		Storage: &StorageFacts{
			NativeRoot:   &[]string{},
			HostAuthRoot: &[]string{".qoder-cn"},
			AuthArtifacts: []AuthArtifactFacts{
				{Field: "credentials", Base: ArtifactBaseHome, Path: ".auth/user", Format: "text"},
				{Field: "machineId", Base: ArtifactBaseHome, Path: ".auth/machine_id", Format: "text", Optional: true},
				{Field: "dnsCache", Base: ArtifactBaseHome, Path: ".cache/dns-cache.json", Format: "json", Optional: true},
			},
			PrivateArtifacts: []PrivateArtifactFacts{
				{Base: ArtifactBaseHome, Path: "electron-user-data"},
				{Base: ArtifactBaseHome, Path: ".auth"},
				{Base: ArtifactBaseHome, Path: "Library/Keychains"},
			},
			AttachmentSubdir: defaultAttachmentSubdir(),
		},
		RelayHosts: relayHostsGoRelay("gateway.openai.chat_completions"),
		// 与 qoder 同源：会话 JSONL + usage 字段（账号 runtime 目录归属）。
		Capabilities: []Capability{CapabilityModelCatalog, CapabilitySessionHistory, CapabilityAccountSessionStore, CapabilityUsageScan},
		AuthOptions: []AuthOption{
			authOption(AuthModeOAuthBrowser, "Qoder CN 登录", "使用 Qoder CLI CN 原生 browser login 流程（qoderclicn）。"),
			authOption(AuthModeAPIKey, "Qoder CN Personal Access Token", "绑定 QODER_PERSONAL_ACCESS_TOKEN（国内站）。"),
		},
		SessionSync: SessionSync{Mode: SessionSyncPolling, Events: []string{}},
		CLI: &CLIConfig{
			Order:                  8,
			GlobalDir:              ".qoder-cn",
			ConfigFile:             "config.json",
			ConfigAtProjectionRoot: true,
			LoginArgs:              []string{"login"},
			BinaryName:             "qoderclicn",
			Package:                "",
			ConfigDirFlag:          "--config-dir",
			InstallRegion:          "cn",
			EnvKeys:                []string{"QODER_PERSONAL_ACCESS_TOKEN"},
			Headless:               &HeadlessConfig{TriggerFlags: []string{"--print"}},
			// 国内站 DMG 的实际包名是 Qoder CN IDE.app（可执行文件 Qoder CN，
			// bundle id com.aliyun.lingma.ide）；旧包名 Qoder.app 保留为回退。
			// Windows 的 UserSetup 安装到 %LOCALAPPDATA%\Programs\Qoder CN IDE，
			// 可执行文件是 Qoder CN IDE.exe；QoderCN.exe 属于旧版机器级安装。
			DesktopClient: describeDesktopClient(desktopClient(
				"Qoder CN",
				[]string{"Qoder CN", "QoderCN"},
				[]string{"/Qoder CN IDE.app/Contents/MacOS/", "/Qoder.app/Contents/MacOS/"},
				[]string{"/Applications/Qoder CN IDE.app", "{hostHomeDir}/Applications/Qoder CN IDE.app", "/Applications/Qoder.app", "{hostHomeDir}/Applications/Qoder.app"},
				[]string{"QoderCN.exe", "Qoder CN.exe", "Qoder CN IDE.exe"},
				[]string{"QoderCN.exe", "Qoder CN.exe", "Qoder CN IDE.exe"},
				[]string{"qoder-cn", "qodercn", "Qoder CN", "QoderCN"},
			), "com.aliyun.lingma.ide", []string{"Qoder CN IDE"}),
		},
		// 与 qoder 同源（qoderclicn 1.1.72 实测同样支持 -c/--continue、-r/--resume、--fork-session）。
		NativeBoundary: &NativeCapability{
			Sessions: NativeSessions{
				Resume: &NativeSessionCommand{WithID: []string{"--resume", "{sessionId}"}, WithoutID: []string{"--continue"}},
				Fork:   &NativeSessionCommand{WithID: []string{"--resume", "{sessionId}", "--fork-session"}, WithoutID: []string{"--continue", "--fork-session"}},
				Flags:  []string{"--continue", "--resume", "--fork-session"},
			},
			// 权限与 qoder 同源（qoderclicn 的 --help 实测同样的旗标与取值）。
			Permissions: NativePermissions{
				Flags: []string{"--permission-mode", "--dangerously-skip-permissions", "--allowed-tools", "--disallowed-tools", "--tools"},
				Modes: []string{"default", "accept_edits", "auto", "bypass_permissions", "dont_ask"},
			},
		},
	}
}

// builtinKimi 定义 Kimi Code OAuth 和 Moonshot API Key 能力。
// quota_usage：kimi OAuth 账号由 Node 侧 kimi-quota-probe 走
// {KIMI_CODE_BASE_URL|api.kimi.com/coding/v1}/usages 拉取 5h/7days 配额窗口。
// 桌面端：Kimi Work / Kimi 桌面版（kimi.com/zh-cn/products/download）与
// Kimi 会员账号同体系；官方公开下载仅支持 macOS / Windows。Electron 应用
// 按账号用 --user-data-dir 隔离登录态（桌面版不读 ~/.kimi-code，登录态在
// 各自 user-data 目录内）。
func builtinKimi() Definition {
	return Definition{
		ID:           "kimi",
		Upstream:     &Upstream{OfficialHosts: []string{"api.kimi.com", "api.moonshot.cn", "api.moonshot.ai"}, DefaultBaseURLs: map[string]string{"api_key": KimiMoonshotBaseURL, "oauth": KimiCodeBaseURL}},
		Presentation: withAPIHost(presentation("kimi", "Kimi", "KM", "☾", "geekblue"), "api.moonshot.cn"),
		Gateway:      GatewayActive,
		Clients:      clientSupport(true, true),
		Credentials:  &CredentialFacts{VendorID: "moonshot", APIKeyEnv: []string{"MOONSHOT_API_KEY"}, BaseURLEnv: []string{"KIMI_BASE_URL"}},
		Storage: &StorageFacts{
			AuthArtifacts: []AuthArtifactFacts{
				{Field: "credentials", Base: ArtifactBaseNative, Path: "credentials/kimi-code.json", Format: "json"},
				{Field: "deviceId", Base: ArtifactBaseNative, Path: "device_id", Format: "text", Optional: true},
			},
			PrivateArtifacts: []PrivateArtifactFacts{
				{Base: ArtifactBaseHome, Path: "electron-user-data"},
				{Base: ArtifactBaseNative, Path: "config.toml"},
				{Base: ArtifactBaseNative, Path: "credentials"},
				{Base: ArtifactBaseNative, Path: "session_index.jsonl"},
			},
			AttachmentSubdir: defaultAttachmentSubdir(),
			HostAuthRoot:     &[]string{},
		},
		RelayHosts:   relayHostsGoRelay("gateway.openai.chat_completions"),
		Capabilities: []Capability{CapabilityAPIKeyAccount, CapabilityModelCatalog, CapabilityQuotaUsage, CapabilityUsageScan},
		AuthOptions: []AuthOption{
			authOption(AuthModeAPIKey, "Moonshot 密钥", "绑定 MOONSHOT_API_KEY / KIMI_BASE_URL（支持 api.moonshot.cn 和 api.moonshot.ai 双端点）。"),
			authOption(AuthModeOAuthBrowser, "Kimi Code 登录", "使用 Kimi Code CLI 原生 OAuth 设备码流程（需 Kimi 会员订阅）。"),
		},
		SessionSync: SessionSync{Mode: SessionSyncUnavailable, Events: []string{}},
		CLI: &CLIConfig{
			Order:      9,
			GlobalDir:  ".kimi-code",
			ConfigFile: "config.toml",
			LoginArgs:  []string{"login"},
			Package:    "@moonshot-ai/kimi-code",
			EnvKeys:    []string{"MOONSHOT_API_KEY", "KIMI_BASE_URL", "KIMI_CODE_HOME"},
			DesktopClient: desktopClient(
				"Kimi",
				[]string{"Kimi"},
				[]string{"/Kimi.app/Contents/MacOS/"},
				[]string{"/Applications/Kimi.app", "{hostHomeDir}/Applications/Kimi.app"},
				[]string{"Kimi.exe"},
				[]string{"Kimi.exe"},
				nil,
			),
		},
		NativeBoundary: nativeKimi(),
	}
}

// builtinKiro 定义 Kiro 的 AWS SSO OIDC 设备码授权（Builder ID / IAM Identity Center）。
// 授权由 aih 自己完成，**不需要本地 kiro CLI**；Kiro Desktop / social（Google/GitHub）账号
// 走 refresh_token 口径，见 lib/account/kiro-device-login.js。
func builtinKiro() Definition {
	return Definition{
		ID:           "kiro",
		Upstream:     &Upstream{OfficialHosts: []string{"q.us-east-1.amazonaws.com"}, DefaultBaseURLs: map[string]string{"default": KiroBaseURL}},
		Presentation: withAPIHost(presentation("kiro", "Kiro", "KR", "⬡", "volcano"), "kiro.dev"),
		Gateway:      GatewayActive,
		Clients:      clientSupport(true, true),
		Credentials:  &CredentialFacts{VendorID: "kiro"},
		// kiro 的运行时状态直接写在 ~/.kiro，不使用 .aih-runtime-home。
		Storage: &StorageFacts{
			NoRuntimeHome: true,
			// kiro-cli 把 SSO/会话数据放在宿主共享的 ~/.local/share/kiro-cli。
			HostAuthRoot: &[]string{".local", "share", "kiro-cli"},
			// data.sqlite3 相对 HostAuthRoot，消费方按两者拼接读取。
			AuthArtifacts: []AuthArtifactFacts{
				{Field: "database", Base: ArtifactBaseHostAuth, Path: "data.sqlite3", Format: "binary-base64"},
			},
			PrivateArtifacts: []PrivateArtifactFacts{
				{Base: ArtifactBaseHome, Path: "electron-user-data"},
				{Base: ArtifactBaseHome, Path: ".aih-kiro-auth-binding"},
			},
			AttachmentSubdir: defaultAttachmentSubdir(),
		},
		// kiro 推理只有 Go 一个实现：Node 侧从来没有过（CodeWhisperer 实现已删除），
		// 这里也就不存在 node 宿主这一项。不要为了「兜底」再把它补回来。
		RelayHosts: map[string]RelayHost{
			RelayHostGo: {Supported: true, Channel: RelayChannelRelay, Entries: []string{"gateway.openai.chat_completions"}},
		},
		// usage_scan：kiro-cli 的会话写在宿主共享的 ~/.kiro/sessions/<sha256(cwd)[:16]>/sess_*/messages.jsonl，
		// 每次模型请求一条 contextUsage（上下文占用百分比）、每轮一条 usage_summary（credits + status），
		// 2026-10-19 实测 kiro-cli 2.32。token 没有原生字段，按「百分比 × 模型 maxInputTokens」估算；
		// 账号归属取自持久会话注册表的账号作用域（lib/usage/kiro-session-usage.js）。
		Capabilities: []Capability{CapabilityModelCatalog, CapabilitySessionHistory, CapabilityAccountSessionStore, CapabilityQuotaUsage, CapabilityUsageScan},
		AuthOptions: []AuthOption{
			// WebUI 不再默认走 Builder ID：认证方式先选「OAuth 登录」，弹窗里再并排选
			// Builder ID / Google / GitHub，**选定之后**才开始取授权链接。
			authOption(AuthModeOAuthDevice, "OAuth 登录", "Builder ID / Google / GitHub 账号：选定登录方式后再获取授权链接（设备码授权，任意设备都能完成，不需要本地 kiro CLI）。"),
			authOption(AuthModeOAuthRefreshToken, "Kiro Desktop / refresh_token", "Kiro Desktop（Google / GitHub）账号：粘贴 Kiro IDE 的 refresh_token 完成导入。"),
		},
		SessionSync: SessionSync{Mode: SessionSyncPolling, Events: []string{}},
		CLI: &CLIConfig{
			Order:      10,
			GlobalDir:  ".kiro",
			ConfigFile: "config.json",
			LoginArgs:  []string{"login", "--license", "free", "--use-device-flow"},
			BinaryName: "kiro-cli",
			Package:    "",
			EnvKeys:    []string{"KIRO_HOME", "KIRO_TEST_DB_PATH", "KIRO_API_KEY"},
			// Kiro 桌面端现为 Kiro.app（bundle id dev.kiro.desktop，2026-11-21
			// 实装确认）。旧版随 CLI 分发的 Kiro CLI.app 只是历史落点：官方
			// kiro-cli 安装包现在只含二进制，仍保留为旧安装的回落。
			DesktopClient: withDesktopCatalog(describeDesktopClient(desktopClient(
				"Kiro",
				[]string{"Kiro", "kiro_cli_desktop"},
				[]string{"/Kiro.app/Contents/MacOS/", "/Kiro CLI.app/Contents/MacOS/"},
				[]string{"/Applications/Kiro.app", "{hostHomeDir}/Applications/Kiro.app", "/Applications/Kiro CLI.app", "{hostHomeDir}/Applications/Kiro CLI.app"},
				[]string{"Kiro.exe"},
				[]string{"Kiro.exe"},
				[]string{"kiro", "Kiro"},
			), "dev.kiro.desktop", []string{"Kiro"}),
				"kiro", "",
				[]string{"Kiro.app", "Kiro CLI.app"},
				[]string{"com.amazon.codewhisperer"},
			),
		},
		NativeBoundary: nativeKiro(),
	}
}

// builtinZcode 定义 ZCode Desktop / CLI 的 Z.AI OAuth 与 API Key 双账号模式。
// ZCode 原生使用 Anthropic 协议（/v1/messages），凭据保存在
// ~/.zcode/v2/credentials.json（官方 3.18+ / 4.x 值使用 enc:v2 封装）；
// 个人模型配置在 ~/.zcode/v2/provider_config.json，运行与会话配置在
// ~/.zcode/cli/config.json，会话库在 ~/.zcode/cli/db/db.sqlite。
func builtinZcode() Definition {
	return Definition{
		ID:             "zcode",
		NativeBoundary: nativeZcode(),
		Upstream:       &Upstream{OfficialHosts: []string{"open.bigmodel.cn", "api.z.ai", "zcode.z.ai"}, DefaultBaseURLs: map[string]string{"default": ZCodeBaseURL}},
		Presentation:   withAPIHost(presentation("zcode", "ZCode", "ZC", "◈", "geekblue"), "z.ai"),
		Gateway:        GatewayActive,
		// cli=true：ZCode CLI（官方仓库 apps/zcode-cli，当前 0.18.x；Desktop 分发
		// Resources/glm/zcode.cjs，独立发行包装器在 ~/.local/bin/zcode）已接入 aih 的
		// 启动/会话/非交互链路；此前声明为 false，于是 `aih zcode` 是「未识别的命令」，
		// 只能开 Desktop。
		Clients:     clientSupport(true, true),
		Credentials: &CredentialFacts{APIKeyEnv: []string{"ZCODE_API_KEY"}, BaseURLEnv: []string{"ZCODE_BASE_URL"}},
		Storage: &StorageFacts{
			AuthArtifacts: []AuthArtifactFacts{
				{Field: "credentials", Base: ArtifactBaseNative, Path: "v2/credentials.json", Format: "json"},
				{Field: "config", Base: ArtifactBaseNative, Path: "v2/config.json", Format: "json", Optional: true},
			},
			PrivateArtifacts: []PrivateArtifactFacts{
				{Base: ArtifactBaseHome, Path: "electron-user-data"},
				{Base: ArtifactBaseHome, Path: "Library/Keychains"},
			},
			AttachmentSubdir: defaultAttachmentSubdir(),
			HostAuthRoot:     &[]string{},
		},
		RelayHosts:   relayHostsGoRelay("gateway.openai.chat_completions"),
		Capabilities: []Capability{CapabilityAPIKeyAccount, CapabilityModelCatalog, CapabilityGatewayProfile, CapabilitySessionHistory, CapabilityQuotaUsage, CapabilityUsageScan},
		// 目录登记裸 id（glm-5.3），客户端会用 `zcode/glm-5.3` / `zai/glm-5.3`
		// 这种显式归属写法；声明后入口把它还原成裸 id 并钉死本 Provider。
		ModelPrefix: &ModelPrefix{Supported: true, Aliases: []string{"zai"}},
		// API Key 账号走官方 CLI 的 personal provider 配置
		// （~/.zcode/v2/provider_config.json）：协议与 personalModelIds 由启动器写入。
		// 官方 CLI 0.18.x 支持下列五种 api.type；Anthropic Messages 是 aih 既有默认，
		// 其余协议没有 ZCode 内置默认接入点，必须由账号显式提供 Base URL。
		APIKeyClientProfile: &APIKeyClientProfile{
			DefaultProtocol: "anthropic-messages",
			Protocols: []APIKeyClientProtocol{
				{ID: "anthropic-messages", Label: "Anthropic Messages", DefaultBaseURL: ZCodeBaseURL},
				{ID: "openai-chat-completions", Label: "OpenAI Chat Completions"},
				{ID: "openai-responses", Label: "OpenAI Responses"},
				{ID: "google-interactions", Label: "Google Interactions"},
				{ID: "google-generative-ai", Label: "Google Generative AI"},
			},
			DefaultModels: []string{"GLM-5.4", "GLM-5.3", "GLM-5.3-Flash"},
		},
		AuthOptions: []AuthOption{
			// 两个**正交维度**，策略名是 `<区域>:<流程>`：
			//   区域：zai（国际站 chat.z.ai）/ bigmodel（国内站 bigmodel.cn）——
			//         决定授权入口、凭据键前缀（oauth:<region>:*）与套餐目录；
			//   流程：只保留 server-flow（官方服务端中介；无需本机回调地址/协议处理器/本机浏览器）。
			//   custom-scheme（zcode:// 手填回调）已从产品入口移除，Go 仅保留对旧客户端的兼容处理。
			// loopback 不可用：该 client 的 redirect_uri 白名单已不再接受任何 http://localhost 地址。
			// 维度正交：新增区域或流程各加一条，不在派发代码里写 if。
			authOptionWithStrategy(AuthModeOAuthBrowser, "zai:server-flow", "ZCode 登录（Z.AI 国际站 · 官方 CLI 流程）", "chat.z.ai 服务端中介授权：无需本机回调地址、不需协议处理器、也不需本机浏览器。"),
			authOptionWithStrategy(AuthModeOAuthBrowser, "bigmodel:server-flow", "ZCode 登录（BigModel 国内站 · 官方 CLI 流程）", "bigmodel.cn 服务端中介授权：无需本机回调地址、不需协议处理器、也不需本机浏览器。"),
			authOption(AuthModeAPIKey, "Z.ai 密钥", "绑定 ZCODE_API_KEY / ZCODE_BASE_URL（支持 open.bigmodel.cn 与 api.z.ai 双 Anthropic 端点）。"),
		},
		SessionSync: SessionSync{
			Mode:       SessionSyncHook,
			Adapter:    "zcode_config_hooks",
			TargetKind: "config.json",
			// ZCode reads Claude-compatible hook stdin (hook_event_name,
			// session_id, cwd, transcript_path) from its own config under
			// hooks.events.<Event>; timeouts are milliseconds.
			Hook: &HookFormat{
				Target:      []string{".zcode", "cli", "config.json"},
				TimeoutUnit: HookTimeoutMilliseconds,
				FeatureFlag: hookFeatureFlag(false),
			},
			Events: []string{"SessionStart", "UserPromptSubmit", "PermissionRequest", "PostToolUseFailure", "Stop"},
		},
		CLI: &CLIConfig{
			Order:      11,
			GlobalDir:  ".zcode",
			LoginArgs:  []string{"login"},
			BinaryName: "zcode",
			Package:    "",
			EnvKeys:    []string{"ZCODE_API_KEY", "ZCODE_BASE_URL", "ZCODE_DATA_BASE_DIR"},
			// 非交互入口：`-p/--prompt <text>`（必须带非空文本）；输出可用
			// `--output-format text|json|stream-json`，恢复会话用 `--resume <sessionId>`。
			Headless: &HeadlessConfig{TriggerFlags: []string{"-p", "--prompt"}},
			DesktopClient: withDesktopCatalog(describeDesktopClient(desktopClient(
				"ZCode",
				[]string{"ZCode"},
				[]string{"/ZCode.app/Contents/MacOS/"},
				[]string{"/Applications/ZCode.app", "{hostHomeDir}/Applications/ZCode.app"},
				[]string{"ZCode.exe"},
				[]string{"ZCode.exe"},
				[]string{"zcode"},
			), "dev.zcode.app", []string{"ZCode"}),
				"zcode", "zcode-shadow",
				[]string{"ZCode.app", "ZCode Desktop.app"},
				nil,
			),
		},
	}
}

// builtinCodebuddy 定义 CodeBuddy Code CLI 与 CodeBuddy IDE 桌面端。
//
// 原生事实（2026-09-14 实测 @tencent-ai/codebuddy-code@2.150.0 + 官方 Homebrew cask）：
//   - CLI 包：npm `@tencent-ai/codebuddy-code`，bin 别名 codebuddy / cbc / codebuddy-code。
//   - 配置根目录：`~/.codebuddy`，只能由环境变量 `CODEBUDDY_CONFIG_DIR` 覆盖
//     （CLI 没有 --config-dir 参数，故本定义刻意不填 ConfigDirFlag）；账号隔离
//     因此在 launch-profile 里走环境变量注入，而不是命令行注入。
//   - configDir 不涵盖共享登录态；内嵌 CLI 读取 HOME 下的 CodeBuddyExtension
//     auth/*.info，启动隔离必须同时重定向 HOME，凭据导入链仍需单独适配。
//   - 登录入口：CLI 没有 `login` 子命令。首次交互式启动会打印
//     "Select login method:" 选择国内站 / 国际站 / 企业域名 / iOA，TUI 内另有
//     `/login`、`/logout` 斜杠命令。因此 LoginArgs 为空数组，登录形态即
//     "裸启动 + CLI 自己弹出登录方式选择"，与官方文档描述一致。
//   - 非交互入口：`-p/--print`（配合 `--output-format json|stream-json`）。
//   - 会话恢复：`-c/--continue`、`-r/--resume <sessionId>`、`--session-id <uuid>`。
//   - 桌面端：CodeBuddy IDE（VS Code 内核）。macOS 安装包名 `CodeBuddy.app`、
//     bundle id 前缀 `com.tencent.codebuddy`，官方 Homebrew cask 为 `codebuddy`。
//
// 本次刻意不声明的能力（能力 = 已落地适配器的声明，未实现就不声明，避免出现
// "声称支持但无实现"的链路）：
//   - account_session_store：见 session_history 的说明——会话读的是宿主地区目录，
//     不是账号隔离沙箱，所以不能声明这个能力。
//   - session_runtime / gateway_profile：原生会话 runtime 与内置网关 profile 路由未接入。
//     上述每一项都应作为独立的后续迭代，而不是在这里提前声明。
//
// session_history **已接入**（2026-09-15）：适配器在
// lib/sessions/session-reader-codebuddy.js，站点合并口径见该文件头部注释——
// 同一站点的 WorkBuddy 与 CodeBuddy 跑同一套 runtime、共用一份会话存储，
// 读取时把两个数据根合并成一份地区历史。
//
// 站点边界：本 Provider 代表**国际站**（codebuddy.ai）。国内站是独立 Provider
// `codebuddycn`，原因见 builtinCodebuddyCN 的说明。
//
// CLI/IDE 可能共享 HOME 下的 .info 登录态；本批不接管宿主凭据文件。
// reloadsHostAuth=false 表示尚未接通自动导入，并不表示上游凭据必然不通用。
// HOME 与 --user-data-dir 均按账号隔离，首次登录由原生程序完成。
func builtinCodebuddy() Definition {
	reloadsHostAuth := false
	return Definition{
		ID:             "codebuddy",
		NativeBoundary: nativeCodebuddyCLI(),
		RelayHosts:     relayHostsGoRelay("gateway.openai.chat_completions"),
		Upstream:       &Upstream{OfficialHosts: []string{"codebuddy.ai"}, DefaultBaseURLs: map[string]string{"default": CodeBuddyBaseURL}},
		Presentation:   withAPIHost(presentation("codebuddy", "CodeBuddy", "CB", "❖", "blue"), "codebuddy.ai"),
		Gateway:        GatewayActive,
		Clients:        clientSupport(true, true),
		Credentials:    &CredentialFacts{APIKeyEnv: []string{"CODEBUDDY_API_KEY"}, BaseURLEnv: []string{"CODEBUDDY_BASE_URL"}},
		Storage: &StorageFacts{
			AuthArtifacts: []AuthArtifactFacts{
				{Field: "credentials", Base: ArtifactBaseHome, Path: codebuddySharedAuthPath("Tencent-Cloud.coding-copilot.info"), Format: "json"},
			},
			PrivateArtifacts: codebuddyFamilyPrivateFacts(true),
			AttachmentSubdir: defaultAttachmentSubdir(),
			HostAuthRoot:     &[]string{},
			DefaultAuthFile:  "Tencent-Cloud.coding-copilot.info",
			IDEDataName:      "CodeBuddy",
			SessionRoots:     []string{".codebuddy", ".workbuddy-ai"},
		},
		// session_history：会话读取适配器已落地
		// （lib/sessions/session-reader-codebuddy.js）。**刻意不声明 account_session_store**：
		// 会话读的是宿主地区目录而不是账号沙箱（见 SessionSync 的说明）。
		// quota_usage：家族四支共用同一个余额接口（POST {endpoint}/billing/meter/
		// get-user-resource-summary，无 /v2 前缀），同地区 work/code 是同一个账号、
		// 同一份积分，因此四支一起声明。适配器在 lib/cli/services/usage/
		// codebuddy-quota-probe.js，端点/鉴权头见 lib/account/codebuddy-billing.js。
		// model_catalog：从会话使用的 CLI `--help` 读取该账号支持的模型，家族四支共用
		// lib/server/workbuddy-model-discovery.js，运行时与账号环境保持一致。
		Capabilities: []Capability{CapabilityAPIKeyAccount, CapabilityModelCatalog, CapabilityGatewayProfile, CapabilitySessionHistory, CapabilityQuotaUsage, CapabilityUsageScan},
		AuthOptions: []AuthOption{
			authOption(
				AuthModeOAuthBrowser,
				"CodeBuddy 登录",
				"使用 CodeBuddy Code 原生浏览器登录流程（首次启动选择国内站 / 国际站 / 企业域名）。",
			),
			authOption(
				AuthModeAPIKey,
				"CodeBuddy 密钥",
				"绑定 CODEBUDDY_API_KEY / CODEBUDDY_BASE_URL（非交互模式固定使用该密钥）。",
			),
		},
		// 会话同步：CLI 把会话落在 `<configDir>/projects/<project>/<sessionId>.jsonl`
		// （CodeBuddy 私有 JSONL 形态），AIH 已有读取适配器，因此声明 polling。
		// 无官方 hook，事件清单为空，不会产生空轮询。
		SessionSync: SessionSync{Mode: SessionSyncPolling, Events: []string{}},
		CLI: &CLIConfig{
			Order:      12,
			GlobalDir:  ".codebuddy",
			ConfigFile: "settings.json",
			// 空数组而非 nil：CLI 无 login 子命令，登录由裸启动的交互式选择完成。
			LoginArgs:  []string{},
			BinaryName: "codebuddy",
			Package:    "@tencent-ai/codebuddy-code",
			// CODEBUDDY_CONFIG_DIR：唯一的 configDir 覆盖手段（无 --config-dir 参数）。
			// CODEBUDDY_INTERNET_ENVIRONMENT：国内站（internal）/ 内网 iOA（ioa）与
			// API Key 搭配使用时必须显式指定，否则国内密钥会被路由到国际站而鉴权失败。
			// CODEBUDDY_COPILOT_INTERNET_ENVIRONMENT：IDE / Copilot 侧读取的同义开关
			// （2026-09-14 在 WorkBuddy.app 的 app.asar 内实测到 ENV_KEY_ 常量），
			// CLI 与 IDE 各自读自己的键，所以两个都要声明，避免只配一个时出现
			// "CLI 走国内站、IDE 仍打国际站"的静默分裂。
			// CODEBUDDY_AUTH_TOKEN：平台级 token（Token 刷新 / 计费查询），属账号私有。
			EnvKeys: []string{
				"CODEBUDDY_API_KEY",
				"CODEBUDDY_BASE_URL",
				"CODEBUDDY_AUTH_TOKEN",
				"CODEBUDDY_INTERNET_ENVIRONMENT",
				"CODEBUDDY_COPILOT_INTERNET_ENVIRONMENT",
				"CODEBUDDY_CONFIG_DIR",
			},
			// 命中 `-p` / `--print` 即判定为非交互调用（读取 stdin 后打印退出）。
			Headless: &HeadlessConfig{TriggerFlags: []string{"-p", "--print"}},
			// 桌面端声明：macOS 有可验证的免交互安装源（官方 Homebrew cask
			// `codebuddy`）；Windows 官方只有浏览器下载页，Toolkit 只给人工安装提示，
			// 但已安装的 IDE 必须能被 WebUI 识别并打开，因此仍声明 DesktopPlatform
			// 供安装探测使用。Linux 仍不声明（没有安装源也没有已安装事实）。
			//
			// ExecNames 必须是 bundle 内真实存在的可执行名。2026-09-14 实测
			// `CodeBuddy.app/Contents/MacOS/` 下只有 `Electron`（VS Code 内核的
			// Electron 主程序），没有以产品命名的可执行文件；`findDesktopClientRecord`
			// 会用 `execNames.find(存在者) || execNames[0]` 取值，若只写 "CodeBuddy"
			// 会解析出一个不存在的可执行路径，桌面端重启链路随之整体失效。
			// 同族的 CodeBuddy CN / WorkBuddy 也都是 `Electron`。
			DesktopClient: &DesktopClient{
				// 凭据不通用：桌面端只做账号隔离，不做 host auth 投影（独立登录）。
				Key:             "codebuddy",
				ReloadsHostAuth: &reloadsHostAuth,
				MacOS: &DesktopPlatform{
					ClientName:   "CodeBuddy",
					ExecNames:    []string{"Electron"},
					BundleID:     "com.tencent.codebuddy",
					BundleNames:  []string{"CodeBuddy.app"},
					PathIncludes: []string{"/CodeBuddy.app/Contents/MacOS/"},
					InstallPaths: []string{
						"/Applications/CodeBuddy.app",
						"{hostHomeDir}/Applications/CodeBuddy.app",
					},
				},
				// Windows 官方只有浏览器下载页（Toolkit 给人工安装提示），但已安装的
				// IDE 仍要能被 WebUI 识别并打开。默认落点是
				// %LOCALAPPDATA%\Programs\CodeBuddy；也兼容自定义到 Program Files。
				// ExecNames 只写 IDE 可执行名，探测时还会校验 GUI 子系统，避免把
				// 同目录的 console CLI（codebuddy.exe，Windows 不区分大小写）当成桌面端。
				Windows: &DesktopPlatform{
					ClientName:   "CodeBuddy",
					ProcessNames: []string{"CodeBuddy.exe"},
					ExecNames:    []string{"CodeBuddy.exe"},
					InstallPaths: []string{
						`{localAppData}\Programs\CodeBuddy\CodeBuddy.exe`,
						`{programFiles}\CodeBuddy\CodeBuddy.exe`,
					},
					DisplayNames: []string{"CodeBuddy"},
				},
			},
		},
	}
}

// builtinCodebuddyCN 定义 CodeBuddy **国内站**（copilot.tencent.com / codebuddy.cn）。
//
// 为什么国内站是独立 Provider，而不是同一个 Provider 的第二个站点：
//   - 账号体系不互通。国内站与国际站各自发凭据，同一个自然人两边是不同的账号；
//     AIH 的账号身份轴就是 Provider（accountRef 绑定 Provider、展示标签形如
//     `<provider>-<n>`、存储策略按 Provider 分派），把两套互不互认的身份塞进同一个
//     Provider 会出现"同 Provider 下两个无法互认的 OAuth 身份"，且 identitySeed
//     无法区分站点。
//   - 实机佐证（2026-09-14）：国内/国际是**两个独立 App、两个 bundle id**——
//     `CodeBuddy.app`（com.tencent.codebuddy，codebuddy.ai）与
//     `CodeBuddy CN.app`（com.tencent.codebuddycn，copilot.tencent.com），
//     官方 Homebrew cask 也分别维护 `codebuddy` 与 `codebuddy-cn`。
//   - 与既有先例一致：`qoder`（全球站）与 `qodercn`（国内站）就是两个 Provider。
//
// CLI 侧是**同一个 npm 包**（`@tencent-ai/codebuddy-code`，官方 install.sh 从
// myqcloud 拉同一份 releases），站点在首次登录时选择，并由
// CODEBUDDY_INTERNET_ENVIRONMENT=internal 显式固定。因此这里刻意声明
// `InstallRegion: "cn"`、复用同一个 Package/BinaryName，只用默认站点 env 与
// 独立的 GlobalDir 表达"国内站账号"——不伪造第二个二进制。
func builtinCodebuddyCN() Definition {
	reloadsHostAuth := false
	return Definition{
		ID:             "codebuddycn",
		NativeBoundary: nativeCodebuddyCNCLI(),
		RelayHosts:     relayHostsGoRelay("gateway.openai.chat_completions"),
		Upstream:       &Upstream{OfficialHosts: []string{"copilot.tencent.com"}, DefaultBaseURLs: map[string]string{"default": TencentCopilotBaseURL}},
		Presentation:   withAPIHost(presentation("codebuddycn", "CodeBuddy CN", "CBCN", "✦", "purple"), "copilot.tencent.com"),
		Gateway:        GatewayActive,
		Clients:        clientSupport(true, true),
		Credentials:    &CredentialFacts{APIKeyEnv: []string{"CODEBUDDY_API_KEY"}, BaseURLEnv: []string{"CODEBUDDY_BASE_URL"}},
		Storage: &StorageFacts{
			AuthArtifacts: []AuthArtifactFacts{
				{Field: "credentials", Base: ArtifactBaseHome, Path: codebuddySharedAuthPath("Tencent-Cloud.coding-copilot.info"), Format: "json"},
			},
			PrivateArtifacts: codebuddyFamilyPrivateFacts(true),
			AttachmentSubdir: defaultAttachmentSubdir(),
			HostAuthRoot:     &[]string{},
			DefaultAuthFile:  "Tencent-Cloud.coding-copilot.info",
			IDEDataName:      "CodeBuddy CN",
			SessionRoots:     []string{".codebuddy-cn", ".workbuddy"},
		},
		// 与 codebuddy 同口径：会话历史已接入，账号隔离存储不声明（读的是宿主地区目录）。
		// quota_usage：家族四支共用同一个余额接口（POST {endpoint}/billing/meter/
		// get-user-resource-summary，无 /v2 前缀），同地区 work/code 是同一个账号、
		// 同一份积分，因此四支一起声明。适配器在 lib/cli/services/usage/
		// codebuddy-quota-probe.js，端点/鉴权头见 lib/account/codebuddy-billing.js。
		// model_catalog：与 codebuddy 同一适配器，CLI 与凭据严格取本地区、本账号。
		Capabilities: []Capability{CapabilityAPIKeyAccount, CapabilityModelCatalog, CapabilityGatewayProfile, CapabilitySessionHistory, CapabilityQuotaUsage, CapabilityUsageScan},
		AuthOptions: []AuthOption{
			authOption(
				AuthModeOAuthBrowser,
				"CodeBuddy CN 登录",
				"使用 CodeBuddy Code 原生登录流程并选择国内站（copilot.tencent.com）。",
			),
			authOption(
				AuthModeAPIKey,
				"CodeBuddy CN 密钥",
				"绑定 CODEBUDDY_API_KEY / CODEBUDDY_BASE_URL，并固定 CODEBUDDY_INTERNET_ENVIRONMENT=internal。",
			),
		},
		// 与 codebuddy 共用同一个二进制与同一套会话落盘形态，因此同为 polling。
		// 国内站的历史归属见 workbuddycn 的说明：codebuddycn 与 WorkBuddy.app 共用
		// 一份地区会话（~/.codebuddy-cn 与 ~/.workbuddy 合并读取）。
		SessionSync: SessionSync{Mode: SessionSyncPolling, Events: []string{}},
		CLI: &CLIConfig{
			Order:      13,
			GlobalDir:  ".codebuddy-cn",
			ConfigFile: "settings.json",
			// 与 codebuddy 同理：CLI 无 login 子命令，登录由裸启动的交互式选择完成。
			LoginArgs:  []string{},
			BinaryName: "codebuddy",
			Package:    "@tencent-ai/codebuddy-code",
			// 国内站安装计划只走官方国内入口（copilot.tencent.com）。
			InstallRegion: "cn",
			// EnvKeys 与 codebuddy 完全一致：同一个二进制读同一组键，区别只在
			// 账号为国内站时把 INTERNET_ENVIRONMENT 固定成 internal。
			EnvKeys: []string{
				"CODEBUDDY_API_KEY",
				"CODEBUDDY_BASE_URL",
				"CODEBUDDY_AUTH_TOKEN",
				"CODEBUDDY_INTERNET_ENVIRONMENT",
				"CODEBUDDY_COPILOT_INTERNET_ENVIRONMENT",
				"CODEBUDDY_CONFIG_DIR",
			},
			Headless: &HeadlessConfig{TriggerFlags: []string{"-p", "--print"}},
			// 桌面端只声明 macOS：国内官方 Homebrew cask `codebuddy-cn` 可免交互
			// 安装/更新/卸载 CodeBuddy CN.app；Windows 官方只给浏览器下载页
			// （安装器里留了 hint），但已安装的 IDE 仍要能被识别和打开，故声明
			// DesktopPlatform 供安装探测使用。Linux 不声明。
			DesktopClient: &DesktopClient{
				Key:             "codebuddy-cn",
				ReloadsHostAuth: &reloadsHostAuth,
				MacOS: &DesktopPlatform{
					ClientName:   "CodeBuddy CN",
					ExecNames:    []string{"Electron"},
					BundleID:     "com.tencent.codebuddycn",
					BundleNames:  []string{"CodeBuddy CN.app"},
					PathIncludes: []string{"/CodeBuddy CN.app/Contents/MacOS/"},
					InstallPaths: []string{
						"/Applications/CodeBuddy CN.app",
						"{hostHomeDir}/Applications/CodeBuddy CN.app",
					},
				},
				Windows: &DesktopPlatform{
					ClientName:   "CodeBuddy CN",
					ProcessNames: []string{"CodeBuddy CN.exe", "CodeBuddyCN.exe", "CodeBuddy.exe"},
					ExecNames:    []string{"CodeBuddy CN.exe", "CodeBuddyCN.exe", "CodeBuddy.exe"},
					InstallPaths: []string{
						`{localAppData}\Programs\CodeBuddy CN\CodeBuddy CN.exe`,
						`{localAppData}\Programs\CodeBuddyCN\CodeBuddyCN.exe`,
						`{localAppData}\Programs\CodeBuddy\CodeBuddy.exe`,
						`{programFiles}\CodeBuddy CN\CodeBuddy CN.exe`,
						`{programFiles}\CodeBuddyCN\CodeBuddyCN.exe`,
						`{programFiles}\CodeBuddy\CodeBuddy.exe`,
					},
					DisplayNames: []string{"CodeBuddy CN", "CodeBuddyCN"},
				},
			},
		},
	}
}

// builtinWorkbuddy 定义 WorkBuddy **国际站**（workbuddy.ai）桌面端。
//
// 与 CodeBuddy / Qoder 的关系（2026-09-15 实测纠正）：
//   - WorkBuddy 自己就是一条双站点产品线，与 CodeBuddy 的双站点是**平行的两条**，
//     不是 CodeBuddy 的第二个构建。官方 Homebrew cask 分别维护
//     `workbuddy-cn`（WorkBuddy.app，workbuddy.cn，com.tencent.workbuddy.mac）
//     与 `workbuddy-ai`（WorkBuddy AI.app，workbuddy.ai，com.workbuddy.workbuddy-ai）。
//   - 两个构建共用同一套 CodeBuddy Code 运行时，`CODEBUDDY_HOST` 字面量都是
//     `workbuddy-desktop`，但**登录态文件不同名**：国内站写
//     `workbuddy-desktop.info`，国际站写 `workbuddy-desktop-ai.info`
//     （实测两文件并存于 CodeBuddyExtension 的 auth 目录，realm 分别是
//     www.workbuddy.cn 与 www.workbuddy.ai，uid 也不同）。
//   - 因此国内/国际必须拆成两个 Provider：账号体系不互通，投影根也必须分开。
//     本 Provider 是国际站；国内站见 builtinWorkbuddyCN()。
//
// 只声明桌面端：WorkBuddy 不对外分发独立 CLI——它把 CodeBuddy Code runtime
// 内嵌在 App 内（app.asar 里读取 CODEBUDDY_CONFIG_DIR），所以不声明可安装 CLI。
func builtinWorkbuddy() Definition {
	reloadsHostAuth := false
	return Definition{
		ID:             "workbuddy",
		NativeBoundary: nativeWorkbuddy(),
		RelayHosts:     relayHostsGoRelay("gateway.openai.chat_completions"),
		Upstream:       &Upstream{OfficialHosts: []string{"workbuddy.ai"}, DefaultBaseURLs: map[string]string{"default": WorkBuddyBaseURL}},
		Presentation:   withAPIHost(presentation("workbuddy", "WorkBuddy", "WB", "◉", "green"), "workbuddy.ai"),
		Gateway:        GatewayActive,
		Clients:        clientSupport(false, true),
		// BaseURLEnv：家族四支共用同一套 CodeBuddy Code runtime，Base URL 覆盖与
		// codebuddy 同源（认证方式的说明文案本来就写着「绑定 CODEBUDDY_API_KEY /
		// CODEBUDDY_BASE_URL」，缺了这条声明会让 WebUI 编辑账号时**写不进接口地址**
		// —— 2026-10-29 真机：applyCredentialPatch 只对契约声明过的键写入）。
		Credentials: &CredentialFacts{APIKeyEnv: []string{"CODEBUDDY_API_KEY"}, BaseURLEnv: []string{"CODEBUDDY_BASE_URL"}},
		Storage: &StorageFacts{
			AuthArtifacts: []AuthArtifactFacts{
				{Field: "credentials", Base: ArtifactBaseHome, Path: codebuddySharedAuthPath("workbuddy-desktop-ai.info"), Format: "json"},
			},
			PrivateArtifacts: codebuddyFamilyPrivateFacts(false),
			AttachmentSubdir: defaultAttachmentSubdir(),
			HostAuthRoot:     &[]string{},
			DefaultAuthFile:  "workbuddy-desktop-ai.info",
			IDEDataName:      "WorkBuddy AI",
			SessionRoots:     []string{".workbuddy-ai", ".codebuddy"},
		},
		// 会话历史已接入：WorkBuddy AI.app 与 codebuddy 跑同一套 CodeBuddy Code runtime，
		// 写的是同一份地区会话存储，读取时两个数据根合并成一个项目列表。
		// 客户端能力仍是 desktop-only（没有可安装的独立 CLI），因此可读历史、不可自行启动。
		// quota_usage：家族四支共用同一个余额接口（POST {endpoint}/billing/meter/
		// get-user-resource-summary，无 /v2 前缀），同地区 work/code 是同一个账号、
		// 同一份积分，因此四支一起声明。适配器在 lib/cli/services/usage/
		// codebuddy-quota-probe.js，端点/鉴权头见 lib/account/codebuddy-billing.js。
		// model_catalog：个人账号没有模型接口，模型列表取 App 内嵌 CLI `--help` 里按当前登录
		// 给出的「当前支持」列表（会话 --model 校验的也是它），适配器在
		// lib/server/workbuddy-model-discovery.js，家族四支共用。
		Capabilities: []Capability{CapabilityAPIKeyAccount, CapabilityModelCatalog, CapabilityGatewayProfile, CapabilitySessionHistory, CapabilityQuotaUsage, CapabilityUsageScan},
		AuthOptions: []AuthOption{
			authOption(
				AuthModeOAuthBrowser,
				"WorkBuddy 登录",
				"使用 WorkBuddy 原生浏览器登录流程（国际站 workbuddy.ai 账号体系）。",
			),
			authOption(
				AuthModeAPIKey,
				"WorkBuddy 密钥",
				"绑定 CODEBUDDY_API_KEY / CODEBUDDY_BASE_URL（国际站不要固定 CODEBUDDY_INTERNET_ENVIRONMENT）。",
			),
		},
		// 会话同步：WorkBuddy AI.app 内嵌的就是 CodeBuddy Code runtime，会话落在
		// `~/.workbuddy-ai/projects`，与 codebuddy 的 `~/.codebuddy/projects` 合并成
		// 一份国际站历史。桌面端没有独立 CLI，所以这里只声明"可读"的 polling。
		SessionSync: SessionSync{Mode: SessionSyncPolling, Events: []string{}},
		// Clients.CLI=false 时仍然需要 CLIConfig：DesktopClient 挂在它下面，
		// 且 globalDir 是账号投影根。这里如实声明 WorkBuddy 自己的数据根。
		CLI: &CLIConfig{
			Order: 14,
			// 国际站的数据根是 `.workbuddy-ai`（官方 cask workbuddy-ai 的 zap 清单
			// 与 ~/.workbuddy-ai 实机目录一致），与国内站的 `.workbuddy` 不同名。
			GlobalDir:  ".workbuddy-ai",
			ConfigFile: "settings.json",
			LoginArgs:  []string{},
			// 没有独立 CLI 分发，因此不声明 BinaryName / Package：
			// provider-registry 只按 clients.cli 判定可安装 CLI，这里为 false，
			// 不会出现"声称可安装但装不了"的条目。
			EnvKeys: []string{
				"WORKBUDDY_CONFIG_DIR",
				"WORKBUDDY_USER_DATA_DIR",
				"CODEBUDDY_CONFIG_DIR",
				"CODEBUDDY_INTERNET_ENVIRONMENT",
				// 凭据键必须声明（2026-10-29 真机）：lib/profile/credential-config.js 的
				// deriveCliSpec 按命名约定**从 EnvKeys 派生** api-key 映射
				// （`*_API_KEY` / `*_BASE_URL`），漏了它们 WebUI 新增 api-key 账号会直接
				// `unknown_cli: Unsupported cli name`，而契约里本来就提供了「WorkBuddy 密钥」
				// 这个认证方式、Credentials.BaseURLEnv 也声明了 CODEBUDDY_BASE_URL。
				"CODEBUDDY_API_KEY",
				"CODEBUDDY_BASE_URL",
				"CODEBUDDY_AUTH_TOKEN",
			},
			DesktopClient: &DesktopClient{
				// 共享 .info 的宿主凭据导入尚未接通；连接器 credentials 不属于主站登录态。
				Key:             "workbuddy",
				ReloadsHostAuth: &reloadsHostAuth,
				// 实测进程 env 中的真实键：WorkBuddy 用它解析 userData 根。
				// 把它指向账号隔离目录 = 每个账号一份独立登录态（独立扫码）。
				UserDataEnvKey: "WORKBUDDY_USER_DATA_DIR",
				MacOS: &DesktopPlatform{
					ClientName:   "WorkBuddy AI",
					ExecNames:    []string{"Electron"},
					BundleID:     "com.workbuddy.workbuddy-ai",
					BundleNames:  []string{"WorkBuddy AI.app"},
					PathIncludes: []string{"/WorkBuddy AI.app/Contents/MacOS/"},
					InstallPaths: []string{
						"/Applications/WorkBuddy AI.app",
						"{hostHomeDir}/Applications/WorkBuddy AI.app",
					},
				},
				// Windows 官方只提供浏览器下载页（Toolkit 有人工安装提示），但已安装
				// 的桌面端要能被 WebUI 识别并打开。国内站与 WorkBuddy AI 的安装目录名
				// 不同，分别由 workbuddy / workbuddycn 声明。
				Windows: &DesktopPlatform{
					ClientName:   "WorkBuddy AI",
					ProcessNames: []string{"WorkBuddy AI.exe", "WorkBuddy.exe"},
					ExecNames:    []string{"WorkBuddy AI.exe", "WorkBuddy.exe"},
					InstallPaths: []string{
						`{localAppData}\Programs\WorkBuddy AI\WorkBuddy AI.exe`,
						`{localAppData}\Programs\WorkBuddy AI\WorkBuddy.exe`,
						`{programFiles}\WorkBuddy AI\WorkBuddy AI.exe`,
						`{programFiles}\WorkBuddy AI\WorkBuddy.exe`,
					},
					DisplayNames: []string{"WorkBuddy AI"},
				},
			},
		},
	}
}

// builtinWorkbuddyCN 定义 WorkBuddy **国内站**（workbuddy.cn）桌面端。
//
// 与 codebuddycn 的关系：两者是**不同产品、不同 App**，但共用同一账号体系与
// 同一份主站登录态文件（`workbuddy-desktop.info`）——WorkBuddy.app 与它内嵌的
// CodeBuddy Code CLI 读写的就是这一份。所以国内侧的"CLI 与 App 同一账号"不需要
// 任何开关：两个 Provider 声明同一个 auth artifact 即可。
//
// 与 builtinWorkbuddy() 的差别只在站点：国际站用 `workbuddy-desktop-ai.info`
// 与 `.workbuddy-ai`，国内站用 `workbuddy-desktop.info` 与 `.workbuddy`，
// 投影根分开，避免同一台机器上两个站点的账号看到同一个目录。
func builtinWorkbuddyCN() Definition {
	reloadsHostAuth := false
	return Definition{
		ID: "workbuddycn",
		// WorkBuddy CN owns the same embedded CodeBuddy runtime as WorkBuddy AI,
		// but uses the domestic provider's HOME/config root and auth projection.
		// Keep the native boundary aligned with the actual WorkBuddy app bundle:
		// native marketplace resources, `.codebuddy.json` MCP projection and the
		// descriptor-declared lite bundle runtime. The provider-specific identity
		// and storage scope remain on this Definition/CLI descriptor.
		NativeBoundary: nativeWorkbuddy(),
		RelayHosts:     relayHostsGoRelay("gateway.openai.chat_completions"),
		Upstream:       &Upstream{OfficialHosts: []string{"copilot.tencent.com"}, DefaultBaseURLs: map[string]string{"default": TencentCopilotBaseURL}},
		Presentation:   withAPIHost(presentation("workbuddycn", "WorkBuddy CN", "WBCN", "◍", "gold"), "copilot.tencent.com"),
		Gateway:        GatewayActive,
		Clients:        clientSupport(false, true),
		// 与 workbuddy 同源：Base URL 覆盖与 codebuddy 家族一致（见上面那条说明）。
		Credentials: &CredentialFacts{APIKeyEnv: []string{"CODEBUDDY_API_KEY"}, BaseURLEnv: []string{"CODEBUDDY_BASE_URL"}},
		Storage: &StorageFacts{
			AuthArtifacts: []AuthArtifactFacts{
				{Field: "credentials", Base: ArtifactBaseHome, Path: codebuddySharedAuthPath("workbuddy-desktop.info"), Format: "json"},
			},
			PrivateArtifacts: codebuddyFamilyPrivateFacts(false),
			AttachmentSubdir: defaultAttachmentSubdir(),
			HostAuthRoot:     &[]string{},
			DefaultAuthFile:  "workbuddy-desktop.info",
			IDEDataName:      "WorkBuddy",
			SessionRoots:     []string{".workbuddy", ".codebuddy-cn"},
		},
		// 与 workbuddy 同口径：国内站 WorkBuddy.app 与 codebuddycn 共用同一份地区会话存储。
		// quota_usage：家族四支共用同一个余额接口（POST {endpoint}/billing/meter/
		// get-user-resource-summary，无 /v2 前缀），同地区 work/code 是同一个账号、
		// 同一份积分，因此四支一起声明。适配器在 lib/cli/services/usage/
		// codebuddy-quota-probe.js，端点/鉴权头见 lib/account/codebuddy-billing.js。
		// model_catalog：个人账号没有模型接口，模型列表取 App 内嵌 CLI `--help` 里按当前登录
		// 给出的「当前支持」列表（会话 --model 校验的也是它），适配器在
		// lib/server/workbuddy-model-discovery.js，家族四支共用。
		Capabilities: []Capability{CapabilityAPIKeyAccount, CapabilityModelCatalog, CapabilityGatewayProfile, CapabilitySessionHistory, CapabilityQuotaUsage, CapabilityUsageScan},
		AuthOptions: []AuthOption{
			authOption(
				AuthModeOAuthBrowser,
				"WorkBuddy CN 登录",
				"使用 WorkBuddy 原生浏览器登录流程（国内站 workbuddy.cn 账号体系）。",
			),
			authOption(
				AuthModeAPIKey,
				"WorkBuddy CN 密钥",
				"绑定 CODEBUDDY_API_KEY / CODEBUDDY_BASE_URL，并固定 CODEBUDDY_INTERNET_ENVIRONMENT=internal。",
			),
		},
		// 会话同步：国内站 WorkBuddy.app 与 codebuddycn 共用同一份地区会话
		// （~/.workbuddy/projects 与 ~/.codebuddy-cn/projects 合并读取），因此也声明 polling。
		// 两个 Provider 都会读到同一批会话；展示层按会话 id 去重，只保留一份
		// （见 lib/server/webui-project-cache.js 的 buildProjectsSnapshot）。
		SessionSync: SessionSync{Mode: SessionSyncPolling, Events: []string{}},
		CLI: &CLIConfig{
			Order: 15,
			// 国内站的数据根是 `.workbuddy`（官方 cask workbuddy-cn 的 zap 清单
			// 与 ~/.workbuddy 实机目录一致）。
			GlobalDir:  ".workbuddy",
			ConfigFile: "settings.json",
			LoginArgs:  []string{},
			// EnvKeys 与 builtinWorkbuddy() 一致：同一套内嵌 runtime 读同一组键，
			// 区别只在国内站账号把 INTERNET_ENVIRONMENT 固定成 internal。
			// 凭据键同理必须声明（见 builtinWorkbuddy() 的说明）。
			EnvKeys: []string{
				"WORKBUDDY_CONFIG_DIR",
				"WORKBUDDY_USER_DATA_DIR",
				"CODEBUDDY_CONFIG_DIR",
				"CODEBUDDY_INTERNET_ENVIRONMENT",
				"CODEBUDDY_API_KEY",
				"CODEBUDDY_BASE_URL",
				"CODEBUDDY_AUTH_TOKEN",
			},
			DesktopClient: &DesktopClient{
				Key:             "workbuddy-cn",
				ReloadsHostAuth: &reloadsHostAuth,
				UserDataEnvKey:  "WORKBUDDY_USER_DATA_DIR",
				MacOS: &DesktopPlatform{
					ClientName:   "WorkBuddy",
					ExecNames:    []string{"Electron"},
					BundleID:     "com.tencent.workbuddy.mac",
					BundleNames:  []string{"WorkBuddy.app"},
					PathIncludes: []string{"/WorkBuddy.app/Contents/MacOS/"},
					InstallPaths: []string{
						"/Applications/WorkBuddy.app",
						"{hostHomeDir}/Applications/WorkBuddy.app",
					},
				},
				// 2026-12-25 Windows 实机：官方安装器落点是
				// C:\Program Files\WorkBuddy\WorkBuddy.exe，卸载注册表 DisplayName
				// "WorkBuddy x.y.z"，DisplayIcon 指向同一个 exe。此前契约没有 Windows
				// 平台，WebUI 对已安装的 WorkBuddy 既不给打开也不给安装提示。
				Windows: &DesktopPlatform{
					ClientName:   "WorkBuddy",
					ProcessNames: []string{"WorkBuddy.exe"},
					ExecNames:    []string{"WorkBuddy.exe"},
					InstallPaths: []string{
						`{programFiles}\WorkBuddy\WorkBuddy.exe`,
						`{localAppData}\Programs\WorkBuddy\WorkBuddy.exe`,
					},
					DisplayNames: []string{"WorkBuddy"},
				},
			},
		},
	}
}

// builtinCline 定义 Cline 的 API Key 与 Cline Pass 订阅两种账号模式。
//
// 推理面是 api.cline.bot 的 OpenAI 兼容 REST（/api/v1/chat/completions），
// 成功路径就是标准 OpenAI SSE，因此网关侧按 openai_chat 直通。
// 账号凭据两种：API Key（providers.cline.apiKey）与 Cline Pass OAuth
// （providers["cline-pass"].auth 的 accessToken/refreshToken）。
// 原生 CLI 只有一个可执行文件（npm 包 cline），隔离根是 CLINE_DIR——
// CLINE_DATA_DIR 只是它下面 <CLINE_DIR>/data 的覆盖点，不是第二个根。
// 非交互入口是 `cline --json "<prompt>"`（Headless 声明见 CLI.Headless）：
// 一次性跑完即退，stdout 是 NDJSON agent 事件；`--id` 续聊仍必须 TTY。
// 会话恢复走原生 `--id <session-id>`（见 nativeCline）：会话身份与历史在
// <CLINE_DATA_DIR>/db/sessions.db，持久会话重启恢复因此能精确续接同一段对话。
func builtinCline() Definition {
	return Definition{
		ID:           "cline",
		Upstream:     &Upstream{OfficialHosts: []string{"api.cline.bot"}, DefaultBaseURLs: map[string]string{"default": ClineBaseURL}},
		Presentation: withAPIHost(presentation("cline", "Cline", "CLN", "⟡", "magenta"), "cline.bot"),
		Gateway:      GatewayActive,
		Clients:      clientSupport(true, false),
		Credentials:  &CredentialFacts{VendorID: "cline", APIKeyEnv: []string{"CLINE_API_KEY"}, BaseURLEnv: []string{"CLINE_API_BASE_URL"}, CLIRequiresAuthFile: true},
		// cline 的运行时状态直接写在 ~/.cline，不使用 .aih-runtime-home。
		Storage: &StorageFacts{
			NoRuntimeHome: true,
			AuthArtifacts: []AuthArtifactFacts{
				{Field: "auth", Base: ArtifactBaseNative, Path: "data/settings/providers.json", Format: "json"},
			},
			PrivateArtifacts: []PrivateArtifactFacts{
				{Base: ArtifactBaseHome, Path: "electron-user-data"},
				{Base: ArtifactBaseNative, Path: "data/settings"},
				{Base: ArtifactBaseNative, Path: "data/secrets.json"},
				{Base: ArtifactBaseHome, Path: "Library/Keychains"},
			},
			AttachmentSubdir: defaultAttachmentSubdir(),
			HostAuthRoot:     &[]string{},
		},
		NativeBoundary: nativeCline(),
		// cline 走 relaycore 的同协议透传通道（internal/transport/http/clinerelay）：
		// 上游就是标准 OpenAI 兼容端点（POST {base}/chat/completions + Bearer workos:<JWT>），
		// 没有任何硬约束，因此它是「多数派零覆盖」的验证用例——Provider 只声明端点与
		// 凭据取法，改写/请求头/错误分类全部沿用 relaycore.BaseProvider 的默认实现。
		// 账号层由 nativeaccount 的 clineIdentity 解码，导入走原生信封。
		RelayHosts: relayHostsGoRelay("gateway.openai.chat_completions"),
		// session_history + account_session_store：会话读的是账号沙箱里的
		// <CLINE_DATA_DIR>/db/sessions.db 与 sessions/<id>/<id>.messages.json
		// （lib/sessions/session-reader-cline.js）。共享存储落地后同一条路径就是宿主
		// 那份会话（软链接），因此 aih 会话历史与宿主 `cline /history` 看到的是同一批。
		// session_runtime：WebUI 聊天可驱动 cline CLI —— 新会话走 `cline --json <prompt>`
		// 的 NDJSON 事件流，续聊只能 `cline --id <id>` 进 TUI（CLI 要求 TTY），
		// 两条路径的声明见 lib/server/native-session-chat-transport.js。
		// usage_scan：cline 自己把每轮 token 记账写在会话文件里
		// （sessions/<id>/<id>.messages.json 的 messages[].metrics = inputTokens /
		// outputTokens / cacheReadTokens / cacheWriteTokens，2026-10-15 实测 3.0.71），
		// 因此不需要网关流量也能统计该账号的 token 用量；账号归属取自持久会话注册表的
		// 账号作用域（lib/usage/cline-usage-ownership.js）。
		//
		// gateway_profile（2026-11-01）：裸 `aih cline` 不指定账号时用 AIH Server 当账号
		// （与裸 `aih opencode` 同口径）。cline 没有「推理端点由 env 决定」的开关：
		// CLINE_API_BASE_URL 只改 Cline 自己的控制面（mcpBaseUrl 会跟着拼 /v1/mcp），
		// 推理端点来自 providers.json 里的槽位。因此网关 profile 走配置注入——
		// 在账号沙箱的 <CLINE_DIR>/data/settings/providers.json 写一个
		// openai-compatible 槽位（baseUrl → AIH 网关 /v1、apiKey → 服务端 key），
		// 启动时再推导 `-P openai-compatible`（见 launch-profile/cline-strategy.js）。
		// 槽位形态与本机实测证据（cline 3.0.74 向 127.0.0.1 的 OpenAI 兼容端点
		// POST /v1/chat/completions、Bearer 为槽位 apiKey）见该策略注释。
		Capabilities: []Capability{CapabilityAPIKeyAccount, CapabilityModelCatalog, CapabilitySessionHistory, CapabilityAccountSessionStore, CapabilitySessionRuntime, CapabilityUsageScan},
		AuthOptions: []AuthOption{
			authOption(AuthModeAPIKey, "Cline API Key", "绑定 CLINE_API_KEY / CLINE_API_BASE_URL。"),
			authOption(AuthModeOAuthBrowser, "Cline Pass 登录", "使用 Cline 原生 auth 流程（需 Cline Pass 订阅）。"),
		},
		SessionSync: SessionSync{Mode: SessionSyncUnavailable, Events: []string{}},
		CLI: &CLIConfig{
			Order:      16,
			GlobalDir:  ".cline",
			LoginArgs:  []string{"auth"},
			BinaryName: "cline",
			Package:    "cline",
			EnvKeys:    []string{"CLINE_DIR", "CLINE_DATA_DIR", "CLINE_API_KEY", "CLINE_API_BASE_URL"},
			// `cline --json "<prompt>"` 是一次性非交互入口：stdout 是 NDJSON agent 事件、
			// 非 TTY 下跑完即退（2026-10-15 实测 3.0.71；README 也把 --json 列为 headless/CI 用法）。
			// 注意 `--id <session-id>` 续聊**要求 TTY**，因此只有新会话能走这条 headless 路径
			// （WebUI 聊天的分流见 lib/server/native-session-chat-transport.js）。
			Headless: &HeadlessConfig{TriggerFlags: []string{"--json"}},
		},
	}
}

// family 标注一个 Provider 所属的产品族与站点。
//
// 只有真正存在国内/国际双站点的产品线才需要显式调用（qoder / codebuddy /
// workbuddy）。站点不同 = 账号体系不互通 = 必须是两个 Provider，因此这里不改
// 身份，只补一层"它们属于同一个产品"的展示归属。
func family(definition Definition, family string, site Site) Definition {
	definition.Family = family
	definition.Site = site
	return definition
}

// withDefaultSite 为未显式标注的 Provider 补齐产品族与站点。
//
// 单站产品的 Family 就是它自己的 ID，Site 默认国际站——绝大多数 Provider 都是
// 单站，逐个写 family(x, x, SiteGlobal) 只会制造噪音和漂移风险。
func withDefaultSite(definitions []Definition) []Definition {
	for index := range definitions {
		if definitions[index].Family == "" {
			definitions[index].Family = definitions[index].ID
		}
		if definitions[index].Site == "" {
			definitions[index].Site = SiteGlobal
		}
	}
	return definitions
}

// clientSupport 是面向产品的客户端形态构造器；安装器和 Toolkit 只读取该合同。
func clientSupport(cli, desktop bool) ClientSupport {
	return ClientSupport{CLI: cli, Desktop: desktop}
}

// builtinDoubao 定义豆包（Doubao Desktop + 官方 doubao-cli）的多账号隔离支持。
//
// 2027-01-02 macOS 真机实测确认：
//   - Desktop：/Applications/Doubao.app（Bundle ID: com.bot.pc.doubao，Saman 原生壳 +
//     Chromium 内核 Doubao Browser.app），支持 --user-data-dir 隔离，并通过按账号独立
//     CFBundleIdentifier 的轻量影子 Bundle 实现同时多开；
//   - CLI：官方 doubao-cli（`doubao login --qr=png` 扫码登录、`doubao auth status`、
//     `doubao -p`、`doubao acp serve`）；
//   - 钥匙串：桌面端写入 `Doubao Browser Safe Storage` / `BDdr_doubao`，CLI 写入
//     `com.bytedance.doubao-cli.session.v1`，两者均使用固定键名；因此每个账号必须绑定
//     专属隔离钥匙串（aih-account.keychain-db）+ CFFIXED_USER_HOME，彻底消除 macOS
//     "keychain not found" 弹窗并保证多账号严格隔离。
func builtinDoubao() Definition {
	client := withDesktopCatalog(describeDesktopClient(desktopClient(
		"Doubao",
		[]string{"Doubao", "Doubao Browser"},
		[]string{"/Doubao.app/Contents/MacOS/", "/Doubao Browser.app/Contents/MacOS/"},
		[]string{"/Applications/Doubao.app", "{hostHomeDir}/Applications/Doubao.app"},
		[]string{"Doubao.exe"},
		[]string{"Doubao.exe"},
		[]string{"doubao-desktop"},
	), "com.bot.pc.doubao", []string{"豆包", "Doubao"}),
		"doubao", "Doubao.app",
		[]string{"Doubao.app"},
		nil,
	)
	client.UserDataEnvKey = "DOUBAO_USER_DATA_DIR"
	return Definition{
		ID:           "doubao",
		Upstream:     &Upstream{OfficialHosts: []string{"www.doubao.com", "doubao.com", "passport.doubao.com"}},
		Presentation: withAPIHost(presentation("doubao", "豆包", "DB", "豆", "blue"), "www.doubao.com"),
		Gateway:      GatewayActive,
		Clients:      clientSupport(true, true),
		Storage: &StorageFacts{
			AuthArtifacts: []AuthArtifactFacts{
				{Field: "session", Base: ArtifactBaseNative, Path: "session.json", Format: "json", Optional: true},
			},
			PrivateArtifacts: []PrivateArtifactFacts{
				{Base: ArtifactBaseHome, Path: "electron-user-data"},
				{Base: ArtifactBaseHome, Path: "Library/Keychains"},
				{Base: ArtifactBaseHome, Path: "Library/Preferences/com.apple.security.plist"},
				{Base: ArtifactBaseHome, Path: "Library/Application Support/Doubao"},
				{Base: ArtifactBaseHome, Path: "Library/Application Support/doubao_cli"},
				{Base: ArtifactBaseHome, Path: "Library/.iphonems"},
				{Base: ArtifactBaseHome, Path: ".aih-runtime"},
			},
			AttachmentSubdir: defaultAttachmentSubdir(),
			HostAuthRoot:     &[]string{},
		},
		RelayHosts: map[string]RelayHost{
			RelayHostGo: {Supported: true, Channel: RelayChannelRelay, Entries: []string{"gateway.openai.chat_completions"}},
		},
		Capabilities: []Capability{CapabilityModelCatalog, CapabilityUsageScan},
		AuthOptions: []AuthOption{
			authOption(AuthModeDesktopProfile, "豆包桌面端独立账号", "立即创建隔离的豆包桌面端账号位，支持同时多开多个 Doubao.app 窗口，独立钥匙串与登录态互不干扰。"),
			authOptionWithStrategy(AuthModeOAuthBrowser, "native-cli", "豆包 App 扫码登录（doubao-cli）", "调用官方 doubao-cli 生成登录二维码，使用豆包移动端扫码确认；支持多账号终端与桌面端隔离。"),
		},
		SessionSync: SessionSync{Mode: SessionSyncUnavailable, Events: []string{}},
		CLI: &CLIConfig{
			Order:         17,
			GlobalDir:     ".doubao",
			ConfigFile:    "config.json",
			BinaryName:    "doubao",
			LoginArgs:     []string{"login", "--qr=png"},
			EnvKeys:       []string{"DOUBAO_USER_DATA_DIR", "DOUBAO_USER_ID"},
			DesktopClient: client,
		},
		NativeBoundary: nativeDoubao(),
	}
}

// presentation 统一构造 Provider 的展示字段，避免十处重复资产命名规则。
func presentation(id, label, short, terminalIcon, tagColor string) Presentation {
	return Presentation{
		ID:                id,
		Label:             label,
		Short:             short,
		TerminalIcon:      terminalIcon,
		TerminalIconAsset: "assets/provider-icons/" + id + ".png",
		AccentVar:         "var(--provider-" + id + ")",
		SoftVar:           "var(--provider-" + id + "-soft)",
		TagColor:          tagColor,
	}
}

// withAPIHost 给描述符补上**默认 API 域名**（展示用，见 Presentation.APIHost）。
// 独立于 presentation() 是为了不改那 17 处既有调用签名。
func withAPIHost(p Presentation, host string) Presentation {
	p.APIHost = host
	return p
}

// authOption 统一构造 Client 认证选项。
func authOption(value AuthMode, label, description string) AuthOption {
	return AuthOption{Value: value, Label: label, Description: description}
}

func authOptionWithStrategy(value AuthMode, strategy, label, description string) AuthOption {
	return AuthOption{Value: value, Strategy: strategy, Label: label, Description: description}
}

// disabledAuthOption 构造已停用并带有停用原因的 Client 认证选项。
func disabledAuthOption(value AuthMode, label, description, disabledReason string) AuthOption {
	return AuthOption{
		Value:          value,
		Label:          label,
		Description:    description,
		Disabled:       true,
		DisabledReason: disabledReason,
	}
}

// describeDesktopClient 为已构造的桌面客户端补充安装后探测所需的强身份：
// macOS bundle id 与 Windows 卸载注册表产品名。两者都存在时，探测不必依赖
// 固定的安装目录（实际包名/安装位置由厂商安装器决定）。
func describeDesktopClient(client *DesktopClient, macBundleID string, windowsDisplayNames []string) *DesktopClient {
	if client == nil {
		return nil
	}
	if client.MacOS != nil && macBundleID != "" {
		client.MacOS.BundleID = macBundleID
	}
	if client.Windows != nil && len(windowsDisplayNames) > 0 {
		client.Windows.DisplayNames = windowsDisplayNames
	}
	return client
}

// withDesktopCatalog 声明 AIH 桌面目录所需的展示事实。
//
// 只有声明了 Key 的桌面客户端才进入 `aih desktop` 的管理集合；其余客户端
// （agy / opencode / qoder / kimi 等）仍可被原生启动器使用，但不由桌面目录管理。
// BundleNames 是 .app 文件名（按优先级），LegacyBundleIDs 只用于显示回落。
func withDesktopCatalog(
	client *DesktopClient,
	key string,
	shadowDirName string,
	bundleNames []string,
	legacyBundleIDs []string,
) *DesktopClient {
	if client == nil {
		return nil
	}
	client.Key = key
	client.ShadowDirName = shadowDirName
	if client.MacOS != nil {
		client.MacOS.BundleNames = bundleNames
		client.MacOS.LegacyBundleIDs = legacyBundleIDs
	}
	return client
}

// desktopClient 统一构造结构相同的跨平台桌面客户端定义。
func desktopClient(
	clientName string,
	macExecNames []string,
	macPathIncludes []string,
	macInstallPaths []string,
	windowsProcessNames []string,
	windowsExecNames []string,
	linuxExecNames []string,
) *DesktopClient {
	client := &DesktopClient{
		MacOS: &DesktopPlatform{
			ClientName:   clientName,
			ExecNames:    macExecNames,
			PathIncludes: macPathIncludes,
			InstallPaths: macInstallPaths,
		},
		Windows: &DesktopPlatform{
			ClientName:   clientName,
			ProcessNames: windowsProcessNames,
			ExecNames:    windowsExecNames,
		},
	}
	// Windows 卸载注册表的产品名通常包含客户端名；默认只填 clientName，
	// 让安装目录名与产品名不一致/自定义安装目录也能被发现。调用方可以覆盖。
	if clientName != "" {
		client.Windows.DisplayNames = []string{clientName}
	}
	if len(linuxExecNames) > 0 {
		client.Linux = &DesktopPlatform{
			ClientName: clientName,
			ExecNames:  linuxExecNames,
		}
	}
	return client
}
