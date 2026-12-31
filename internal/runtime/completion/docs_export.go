package completion

// 本文件把补全命令树导出成稳定的文档条目，供 `aih man` 页面渲染。
// 页面只消费这里的数据：命令面变化时页面自动跟随，不维护第二份清单。

// DocEntry 是手册页的一行：分组 + 命令路径 + 说明 + 可选旗标/别名。
type DocEntry struct {
	Group       string   `json:"group"`
	Path        string   `json:"path"`
	Description string   `json:"description"`
	Usage       string   `json:"usage,omitempty"`
	Example     string   `json:"example,omitempty"`
	Flags       []string `json:"flags,omitempty"`
	Alias       []string `json:"alias,omitempty"`
	// Detail 是比 Description 更长的使用说明（逐条），用于代理这类需要解释
	// 场景差异的功能；页面直接渲染，不需要另一份手写手册。
	Detail []string `json:"detail,omitempty"`
}

// DocumentationEntries 返回完整命令文档条目（命令树 + Provider 动作 + 启动语法）。
func DocumentationEntries() []DocEntry {
	entries := make([]DocEntry, 0, 256)
	for index := range topLevelCommands {
		command := &topLevelCommands[index]
		entries = append(entries, docEntryForNode("顶层命令", "", command))
		appendChildDocEntries(&entries, "aih "+command.Name, command)
	}
	for _, provider := range allProviderNames() {
		entries = append(entries, DocEntry{
			Group:       "Provider",
			Path:        "aih " + provider,
			Description: describeProvider(provider),
		})
		// 每个 Provider 单独成组：21 个 Provider 动作放同一节会变成 280 张卡的墙。
		actionGroup := "Provider · " + provider
		for _, action := range listProviderActions(provider) {
			entry := DocEntry{
				Group:       actionGroup,
				Path:        "aih " + provider + " " + action.Name,
				Description: action.Summary,
				Flags:       listProviderActionFlagsForProvider(provider, action.Name),
			}
			if sample, ok := docExamples[entry.Path]; ok {
				entry.Usage, entry.Example = sample.Usage, sample.Example
			}
			entries = append(entries, entry)
		}
	}
	entries = append(entries, launchGrammarDocEntries()...)
	entries = append(entries, proxyUsageDocEntries()...)
	for index := range entries {
		if details, ok := docDetails[entries[index].Path]; ok {
			entries[index].Detail = append([]string(nil), details...)
		}
	}
	return entries
}

// proxyUsageDocEntries 是代理功能的场景化指南：端口/匿名、按应用启动、
// 终端环境变量、系统代理与 SSH 借用。它们不是命令树节点，但和命令卡片
// 一起被 `aih man` 渲染与搜索。
func proxyUsageDocEntries() []DocEntry {
	return []DocEntry{
		{
			Group:       "代理用法",
			Path:        "代理入口 · HTTP",
			Description: "把远端出口租约变成本机 HTTP 代理入口，默认只监听 loopback",
			Usage:       "aih proxy serve --selector auto",
			Example:     "aih proxy serve --selector auto",
		},
		{
			Group:       "代理用法",
			Path:        "代理入口 · SOCKS5",
			Description: "同一入口同时提供 SOCKS5；需要 DNS 在远端解析时用 socks5h",
			Usage:       "socks5h://127.0.0.1:6153",
			Example:     "curl --proxy socks5h://127.0.0.1:6153 https://example.com",
		},
		{
			Group:       "代理用法",
			Path:        "代理入口 · 端口与匿名",
			Description: "6152/6153 空闲时默认使用这两个端口；--anonymous=false 恢复用户名密码",
			Usage:       "aih proxy serve --http-port 6152 --socks-port 6153 --anonymous",
			Example:     "aih proxy serve --http-port 6152 --socks-port 6153",
		},
		{
			Group:       "代理用法",
			Path:        "代理入口 · WebUI",
			Description: "设置 → 代理入口：启停入口、改端口/匿名、选择出口与按应用启动",
			Usage:       "WebUI → 设置 → 代理入口",
		},
		{
			Group:       "代理用法",
			Path:        "应用看台 · WebUI",
			Description: "实例、PID、代理状态、续约、批量结束与恢复方式的图形看台",
			Usage:       "WebUI → 开发工具 → 应用看台（/ui/toolkit?panel=app-desk）",
		},
		{
			Group:       "代理用法",
			Path:        "按应用代理 · 浏览器",
			Description: "只为本次启动的浏览器实例挂代理，与普通实例并存",
			Usage:       "aih app \"Microsoft Edge\" --proxy",
			Example:     "aih app \"Microsoft Edge\" --proxy",
		},
		{
			Group:       "代理用法",
			Path:        "按应用代理 · 其它应用",
			Description: "非 Chromium 应用只能继承 HTTP(S)_PROXY；应用不读取时不会生效",
			Usage:       "aih app \"Visual Studio Code\" --proxy",
			Example:     "aih app \"Visual Studio Code\" --proxy",
		},
		{
			Group:       "代理用法",
			Path:        "终端代理 · 当前 shell",
			Description: "把当前终端产生的请求指向本机入口；只影响这个 shell",
			Usage:       "export HTTPS_PROXY=http://127.0.0.1:6152 HTTP_PROXY=http://127.0.0.1:6152",
			Example:     "export HTTPS_PROXY=http://127.0.0.1:6152",
		},
		{
			Group:       "代理用法",
			Path:        "系统代理 · 注意",
			Description: "只有 --system 才改系统代理；loopback 必须绕过，否则本机网关会经远端出口回拨自己",
			Usage:       "sudo aih proxy serve --selector auto --system --system-service \"Wi-Fi\"",
			Example:     "sudo aih proxy serve --system --system-dry-run",
		},
		{
			Group:       "代理用法",
			Path:        "借用远端入口",
			Description: "本机入口经 SSH 借用远端 AIH 的出口；--peer 让远端自己起入口再转发端口",
			Usage:       "aih proxy serve --ssh <connectionId>",
			Example:     "aih proxy serve --ssh aws",
		},
	}
}

func docEntryForNode(group, parentPath string, node *commandNode) DocEntry {
	path := "aih " + node.Name
	if parentPath != "" {
		path = parentPath + " " + node.Name
	}
	entry := DocEntry{Group: group, Path: path, Description: node.Summary}
	if sample, ok := docExamples[path]; ok {
		entry.Usage, entry.Example = sample.Usage, sample.Example
	}
	for _, option := range node.Options {
		entry.Flags = append(entry.Flags, option.Name)
	}
	for _, alias := range node.Aliases {
		if parentPath == "" {
			entry.Alias = append(entry.Alias, "aih "+alias)
			continue
		}
		entry.Alias = append(entry.Alias, parentPath+" "+alias)
	}
	return entry
}

func appendChildDocEntries(entries *[]DocEntry, parentPath string, node *commandNode) {
	for index := range node.Children {
		child := &node.Children[index]
		*entries = append(*entries, docEntryForNode(parentPath, parentPath, child))
		appendChildDocEntries(entries, parentPath+" "+child.Name, child)
	}
}

// launchGrammarDocEntries 描述不在命令树里的启动位语法（Provider 裸启动/relay/跨 Provider）。
func launchGrammarDocEntries() []DocEntry {
	return []DocEntry{
		{Group: "启动语法", Path: "aih <provider>", Description: "裸启动：按健康度自动选号（Native Direct）", Usage: "aih codex", Example: "aih codex"},
		{Group: "启动语法", Path: "aih <provider> <cliID> [原生参数...]", Description: "指定账号启动（伪 HOME 投影）"},
		{Group: "启动语法", Path: "aih <provider> pool [原生参数...]", Description: "网关账号池（BYOK）：经 AIH Server；不支持的 Provider 会阻断并提示切换账号模式"},
		{Group: "启动语法", Path: "aih <provider> relay [<cliID>] [原生参数...]", Description: "网关档：经 AIH Server，固定账号不换号"},
		{Group: "启动语法", Path: "aih <client> relay <provider> <cliID> [原生参数...]", Description: "跨 Provider：Codex/Claude 客户端跑别的 Provider 账号"},
		{Group: "启动语法", Path: "aih <cliID> [原生参数...]", Description: "裸数字：编号只在一个 Provider 内唯一时才解释"},
		{Group: "启动语法", Path: "aih <provider> [<cliID>] --desktop", Description: "打开桌面端（同一账号单例；与 CLI 启动二选一）"},
		{Group: "启动语法", Path: "aih <provider> --dry-run [-m|--model {ModelID}]", Description: "预演自动选号概率与降级原因（不启动会话；共享会话的 CodeBuddy 国际/国内站合并预演）", Example: "aih codebuddy --dry-run --model deepseek-v4.1-flash"},
		{Group: "启动语法", Path: "aih <provider> -m|--model {ModelID}", Description: "指定本次会话模型（TAB 按账号模型目录补全）"},
		{Group: "启动语法", Path: "aih <provider> --model-alias {AliasID}", Description: "临时转发：请求 A 实际用 B（不落库）"},
		{Group: "启动语法", Path: "aih <provider> -- {原生参数...}", Description: "逃生门：之后的参数原样交给原生 CLI"},
	}
}

// docExample 是一条命令的手写用法与示例；页面只展示这里登记的内容。
type docExample struct {
	Usage   string
	Example string
}

// docExamples 覆盖高频命令；未登记的命令不编造示例。
var docExamples = map[string]docExample{
	"aih ls": {
		Usage:   "aih ls [provider] [account] [--server [name|id|active]] [--scope <glob>] [--json]",
		Example: "aih ls codex --server windows",
	},
	"aih models": {
		Usage:   "aih models [provider] [account] [--provider <p>] [--account <id|ref>] [--server [name|id|active]] [--json]",
		Example: "aih models codex --server windows",
	},
	"aih server ls": {
		Usage:   "aih server ls [--json]",
		Example: "aih server ls",
	},
	"aih resume": {
		Usage:   "aih resume [sessionID] [--provider <p>] [--account <id>]",
		Example: "aih resume --provider claude",
	},
	"aih ss": {
		Usage:   "aih ss [name] [--list|--detail] [--all-projects]",
		Example: "aih ss --detail",
	},
	"aih usage stats": {
		Usage:   "aih usage stats [--from YYYY-MM-DD] [--to YYYY-MM-DD] [--provider <p>]",
		Example: "aih usage stats --from 2026-11-01 --json",
	},
	"aih usage models": {
		Usage:   "aih usage models [--provider <p>] [--model <m>]",
		Example: "aih usage models --provider codex",
	},
	"aih summary": {
		Usage:   "aih summary [--from <date>] [--to <date>] [--json]",
		Example: "aih summary --no-scan",
	},
	"aih man": {
		Usage:   "aih man [aih] [--out <file>] [--no-open] [--json]",
		Example: "aih man",
	},
	"aih install": {
		Usage:   "aih install [--no-service] [--json]",
		Example: "aih install --no-service",
	},
	"aih account show": {
		Usage:   "aih account show <account_ref|provider:id>",
		Example: "aih account show codex:41",
	},
	"aih account add": {
		Usage:   "aih account add <provider> --from-env",
		Example: "OPENAI_API_KEY=... aih account add codex --from-env",
	},
	"aih account models refresh": {
		Usage:   "aih account models refresh <account_ref|provider:id>",
		Example: "aih account models refresh claude:20",
	},
	"aih account default set": {
		Usage:   "aih account default set <provider> <account_ref|provider:id>",
		Example: "aih account default set codex codex:41",
	},
	"aih limits show": {
		Usage:   "aih limits show [--json]",
		Example: "aih limits show",
	},
	"aih limits set-global": {
		Usage:   "aih limits set-global --system-max <n> --queue-limit <n>",
		Example: "aih limits set-global --system-max 8 --queue-limit 32",
	},
	"aih failure-policy explain": {
		Usage:   "aih failure-policy explain <provider> <status|*>",
		Example: "aih failure-policy explain codex 429",
	},
	"aih failure-policy set": {
		Usage:   "aih failure-policy set <provider> <status> --semantic <s>",
		Example: "aih failure-policy set claude 401 --semantic credential_rejected",
	},
	"aih client-keys create": {
		Usage:   "aih client-keys create --name <name> [--rpm <n>] [--tpm <n>]",
		Example: "aih client-keys create --name laptop --rpm 60",
	},
	"aih client-keys stats": {
		Usage:   "aih client-keys stats [--key <id>] [--granularity minute|hour]",
		Example: "aih client-keys stats --granularity hour",
	},
	"aih exec": {
		Usage:   "aih exec [--proxy=选择器] -- <命令> [原生参数...]",
		Example: "aih git pull --proxy",
	},
	"aih proxy serve": {
		Usage:   "aih proxy serve [--selector auto|pool|ssh:<id>|地区范围 us,sg / lax / exclude:cn] [--http-port 6152] [--socks-port 6153] [--anonymous] [--no-socks]",
		Example: "aih proxy serve --selector auto",
	},
	"aih app": {
		Usage:   "aih app [<应用名或前缀>] [--proxy] [--proxy-url <url>] [--list|--status|--history] [--refresh] [--json]",
		Example: "aih app \"Microsoft Edge\" --proxy-url http://127.0.0.1:6156",
	},
	"aih proxy service install": {
		Usage:   "aih proxy service install [--selector auto] [--no-socks]",
		Example: "aih proxy service install --selector auto",
	},
	"aih proxy service status": {
		Usage:   "aih proxy service status",
		Example: "aih proxy service status",
	},
	"aih remote target resolve": {
		Usage:   "aih remote target resolve [--server <profile>] [--harness <id>]",
		Example: "aih remote target resolve --server aws",
	},
	"aih workspace connect": {
		Usage:   "aih workspace connect --server <profile> --root <dir>",
		Example: "aih workspace connect --server aws --root .",
	},
	"aih server start": {
		Usage:   "aih server start [--graceful]",
		Example: "aih server start",
	},
	"aih server status": {
		Usage:   "aih server status [--json]",
		Example: "aih server status --json",
	},
	"aih server add": {
		Usage:   "aih server add [name] --url <url> --management-key-stdin [--json]",
		Example: "aih server add windows --url https://aih.example.com --management-key-stdin < management-key.txt",
	},
	"aih server config set": {
		Usage:   "aih server config set --port <n> --host <addr>",
		Example: "aih server config set --port 9527",
	},
	"aih desktop status": {
		Usage:   "aih desktop status [--json]",
		Example: "aih desktop status",
	},
	"aih edge apply nginx": {
		Usage:   "aih edge apply nginx [--dry-run] [--no-reload]",
		Example: "aih edge apply nginx --dry-run",
	},
	"aih claim all": {
		Usage:   "aih claim all [--dry-run]",
		Example: "aih claim all --dry-run",
	},
	"aih harness pi models": {
		Usage:   "aih harness pi models [--provider <p>] [--account <id|ref>] [--server [name|id|active]] [--json]",
		Example: "aih harness pi models --provider codex --server windows",
	},
	"aih shell apply": {
		Usage:   "aih shell apply [--shell zsh] [--completion --typo --wrapper]",
		Example: "aih shell apply --shell zsh",
	},
	"aih shell doctor": {
		Usage:   "aih shell doctor [--shell zsh] [--json]",
		Example: "aih shell doctor --shell zsh",
	},
	"aih clip pick": {
		Usage:   "aih clip pick [--kind image] [--stdout]",
		Example: "aih clip pick --kind image --stdout",
	},
	"aih clip sync": {
		Usage:   "aih clip sync [--once|--watch] [--server <profile>]",
		Example: "aih clip sync --once",
	},
	"aih backup add": {
		Usage:   "aih backup add user@host [--port 22] [--key <file>]",
		Example: "aih backup add deploy@example.com --remote-dir /backups",
	},
	"aih backup run": {
		Usage:   "aih backup run [target] [--full]",
		Example: "aih backup run --full",
	},
	"aih provider models": {
		Usage:   "aih provider models <provider> [account] [--server [name|id|active]] [--json]",
		Example: "aih provider models codex 4 --server windows",
	},
	"aih native plugin enable": {
		Usage:   "aih native plugin enable <pluginId> [--provider <p>|--host <h>]",
		Example: "aih native plugin enable aih-dsh-gateway --host deepseek",
	},
	"aih native plugin list": {
		Usage:   "aih native plugin list [--json]",
		Example: "aih native plugin list --json",
	},
	"aih mcp add": {
		Usage:   "aih mcp add <name> \"<command> [args...]\" [--provider <p>]",
		Example: "aih mcp add demo \"npx -y demo-mcp\" --provider codex",
	},
	"aih mcp test": {
		Usage:   "aih mcp test <name> [--provider <p>]",
		Example: "aih mcp test demo --provider codex",
	},
	"aih skill install": {
		Usage:   "aih skill install <skillDir> [--provider <p>|--all-supported]",
		Example: "aih skill install ./skills/review --all-supported",
	},
	"aih plugin validate": {
		Usage:   "aih plugin validate <file> [--json]",
		Example: "aih plugin validate ./plugin.json",
	},
	"aih plugin install": {
		Usage:   "aih plugin install <file> [--trust-key <key>] [--require-signed]",
		Example: "aih plugin install ./plugin.zip",
	},
	"aih provider doctor": {
		Usage:   "aih provider doctor [--json]",
		Example: "aih provider doctor",
	},
	"aih codex": {
		Usage:   "aih codex [<cliID>] [--model <model>] [原生参数...]",
		Example: "aih codex --model gpt-6.2-sol",
	},
	"aih codex relay": {
		Usage:   "aih codex relay [<provider>] <cliID> [--model <model>]",
		Example: "aih codex relay 41 --model gpt-6.2-sol",
	},
	"aih claude relay": {
		Usage:   "aih claude relay [<provider>] <cliID> [--model <model>]",
		Example: "aih claude relay 20 --model claude-opus-5-5-high",
	},
	"aih codex model": {
		Usage:   "aih codex model [show|<model>]",
		Example: "aih codex model gpt-6.2-sol",
	},
	"aih codex effort": {
		Usage:   "aih codex effort [show|low|medium|high|xhigh|max|fast on|off]",
		Example: "aih codex effort high",
	},
	"aih codex policy": {
		Usage:   "aih codex policy [show|set <sandbox>]",
		Example: "aih codex policy set workspace-write",
	},
	"aih agy session": {
		Usage:   "aih agy session <open|ls|show|say|tail|resume|close> [args]",
		Example: "aih agy session open \"检查日志\" --model gemini-4-neon-xhigh",
	},
	"aih <provider> relay [<cliID>] [原生参数...]": {
		Usage:   "aih <provider> relay [<cliID>] [--model <model>]",
		Example: "aih codex relay 41 --model gpt-6.2-sol",
	},
}

// docGroupNotes 是页面每个分组的解读；没登记的分组不显示解读。
// docDetails 是按命令路径登记的详细说明，渲染在命令卡片描述之后。
var docDetails = map[string][]string{
	"aih exec": {
		"直接输入 aih brew install wget、aih apt update 等即可。PATH 里的外部命令默认走自动代理；也可用 --proxy=us,sg、节点名、稳定 ID 或 HTTP(S) 地址。",
		"内置命令优先；用 aih exec -- <命令> 原样透传参数，例如 aih exec -- ssh -p 443 user@host。",
		"只配置本次进程及子进程，不改系统设置。忽略代理环境的工具和独立守护进程不保证生效；受管出口只允许公网 80/443。",
	},
	"aih app": {
		"应用清单与 alt+space 工作台同源：同一个 appcatalog 扫描、同一套别名与排序，TAB 补全也是这份目录，不再另猜。",
		"不带 --proxy 时按普通方式打开应用（已有实例会被复用）；带 --proxy 时启动一个独立实例，两个实例可以同时存在。",
		"Chromium 系浏览器（Chrome / Edge / Brave / Chromium / Vivaldi / Opera）使用 --proxy-server 与独立 user-data-dir，代理可靠生效。",
		"其它应用注入 HTTP_PROXY / HTTPS_PROXY / ALL_PROXY；应用自己不读取这些变量时，代理不会生效，CLI 会明确提示。",
		"默认代理地址是匿名入口 http://127.0.0.1:6152；入口文件 run/proxy/entry.json 中的地址也会被探测，--proxy-url 可覆盖。",
		"aih app --list 列出目录并标注每个应用的代理方式；--refresh 强制重新扫描（Windows 的 Shell 枚举可能较慢）。",
		"不带参数进入应用看台：显示通过 aih app 启动的实例、PID、代理与租约状态；↑/↓ 选择，space 标记，r 续约，x 结束，X 全部结束。",
		"aih app --status 输出同一份数据的纯文本表；--json 供脚本/WebUI 消费。",
		"恢复策略固定为“优先原地热替换”：周期续期、手动续约与请求失效都原地替换上游并重试；认证入口或 TUN 等无法原地恢复时才重建入口。",
	},
	"aih proxy serve": {
		"入口默认只监听 loopback，不需要用户名密码；6152/6153 空闲时默认使用这两个端口，被占用会改用临时端口并在输出中说明。",
		"--anonymous=false 恢复租约凭据认证；凭据只出现在返回的 URL 中，不要写进脚本或提交记录。",
		"HTTP 与 SOCKS5 同时提供；需要远端解析 DNS 时使用 socks5h://127.0.0.1:6153。",
		"只有显式 --system 才修改系统代理；loopback（127.0.0.1/localhost/::1）必须绕过，否则本机网关请求会被代理到远端再拨回自己的 loopback。",
		"--ssh <connectionId> 借用已保存 SSH 主机上的出口；--peer 让远端 AIH 自己启动入口，本机只转发端口。",
	},
	"aih proxy service install": {
		"用 launchd / systemd --user / Windows 登录任务托管入口，登录后自动恢复，不需要前台进程。",
		"常驻服务会发布 run/proxy/entry.json；临时前台入口不会覆盖常驻入口的发布文件。",
	},
	"按应用代理 · 浏览器": {
		"独立 profile 目录位于 <AI_HOME>/run/app-proxy/<应用>-<端口>；已有 profile 会被复用，不会污染日常浏览数据。",
		"代理失败时先确认 6152 有监听：nc -z 127.0.0.1 6152，或先运行 aih proxy serve。",
	},
	"按应用代理 · 其它应用": {
		"环境变量只影响本次启动的进程及其子进程；不会修改系统设置，也不会影响已在运行的实例。",
		"若应用完全没有读取 HTTP(S)_PROXY（很多原生 macOS 应用如此），只能改用系统代理或 TUN。",
	},
	"系统代理 · 注意": {
		"系统代理会把所有应用的流量（包括本机 127.0.0.1 的网关调用）纳入，务必保留 loopback 绕过。",
		"用 --system-dry-run 先查看将执行的 networksetup / 系统配置命令；退出入口后应恢复原代理设置。",
	},
	"代理入口 · 端口与匿名": {
		"CLI 与 WebUI 共用同一套端口规则：显式设置端口时若被其它进程占用会阻塞启动；自动分配时只避开占用。",
		"匿名入口只允许 loopback 客户端；不要把监听地址改成 0.0.0.0 暴露到局域网。",
	},
	"应用看台 · WebUI": {
		"每 1.5 秒轮询一次；租约失效→恢复或重连次数增加时播放重连动画，续约按钮带环形进度。",
		"结束全部会二次确认；adopted 实例是复用已有进程的单实例应用，结束它会关闭该应用现有窗口。",
		"已移除热替换开关；恢复方式由入口能力决定（匿名入口通常原地替换，认证/TUN 则重建），不需要用户配置。",
	},
	"借用远端入口": {
		"SSH 借用不会在远端安装常驻服务；连接断开后入口停止。",
		"远端 Management Key 只在 SSH 通道内使用，不写入本机命令参数或 URL 日志。",
	},
}

var docGroupNotes = map[string]string{
	"顶层命令":              "日常入口：看账号、续会话、查用量、装服务。先从这里建立全局地图，再进子命令。",
	"启动语法":              "三种启动形态共用一套账号与模型解析：裸启动自动选号，relay 固定账号且不换号，-- 之后完全交给原生 CLI。",
	"Provider":          "Provider 是实际承载会话的原生 CLI；括号里的动作由合同决定，不是所有 Provider 都支持 resume/fork/relay。",
	"Provider 动作":       "同一组动作用在不同 Provider 上语义一致：ls 看号、usage 看额度、relay 走网关。TAB 会按当前 Provider 过滤可用动作。",
	"aih usage":         "用量是本地扫描 + 账本聚合的结果；scan 负责补历史，recalculate-costs 只重算成本，不改原始 token。",
	"aih account":       "账号管理走目标 Server 的管理面；本机 CLI 只负责把请求送到 AIH_SERVER_BASE_URL。",
	"aih server":        "server 既是本机网关，也是远程 Server 的连接档案：start/stop 管进程，add/use 管连接，config 管监听与密钥。",
	"aih proxy":         "proxy 把远端出口租约变成本机入口；默认只监听 loopback，--system 才动系统代理。",
	"aih app":           "app 与 alt+space 工作台共用同一份应用目录；--proxy 只给本次启动的独立实例挂代理，不会影响已打开的实例。",
	"代理用法":              "代理不是全局开关：入口、按应用、终端环境变量、系统代理是四种独立作用域；按需要选最小的一种。",
	"aih remote":        "remote 只做目标解析与预检，不执行命令；执行能力由 workspace connector 提供。",
	"aih workspace":     "workspace 只暴露显式目录；审批与命令通道是两条独立路径，不要把目录可见当成执行成功。",
	"aih clip":          "剪贴板是跨设备总线：pick 负责选，sync 负责传，vim 负责在远端粘贴。图片走原始字节，不走文本转义。",
	"aih backup":        "备份目标是 SSH 主机；run 增量、restore 回滚账号、recover 用本地快照兜底。",
	"aih mcp":           "MCP 是宿主配置投影：add 登记、test 握手、enable 写配置；投影失败不会偷偷改宿主文件。",
	"aih skill":         "skill 是原生指令包：install 安装并启用，enable/disable 只切投影状态。",
	"aih plugin":        "plugin 是 AIH 自己的插件包体系：validate/pack 在本地，install 需要信任根，call 用于调试贡献项。",
	"aih native plugin": "native plugin 是 Codex/Claude/OpenCode 的宿主投影；enable/disable/remove 只认本机已登记的 pluginId。",
	"aih edge":          "edge 负责本机入口转发；plan 只打印，apply 才写配置并 reload。",
	"aih shell":         "shell 集成负责 TAB、纠错与包装函数；apply 会备份 rc，doctor 检查真实安装与语法。",
	"aih agent":         "agent 描述 TUI harness 的交互适配：审批、提问、计划确认各自支持到什么级别。",
	"aih harness":       "harness 用某个 Provider 的账号跑外部 TUI；模型目录来自该账号，不来自 harness 自己。",
	"aih claim":         "claim 是活动领取入口；--dry-run 只预览，不写账本。",
}

// DocumentationGroupNotes 返回页面分组的解读文案。
func DocumentationGroupNotes() map[string]string {
	notes := make(map[string]string, len(docGroupNotes)*2)
	for group, note := range docGroupNotes {
		notes[group] = note
	}
	// Provider 动作按 Provider 拆组后，共用同一条解读。
	if note, ok := docGroupNotes["Provider 动作"]; ok {
		for _, provider := range allProviderNames() {
			notes["Provider · "+provider] = note
		}
	}
	return notes
}

// RootHelpEntry 是 aih help 的一行：一级命令或 Provider。
type RootHelpEntry struct {
	Name     string
	Summary  string
	Aliases  []string
	Provider bool
}

// RootHelpEntries 返回一级命令（含别名）与全部 Provider，供 aih help 打印基础命令树。
func RootHelpEntries() []RootHelpEntry {
	entries := make([]RootHelpEntry, 0, len(topLevelCommands)+len(allProviderNames()))
	for index := range topLevelCommands {
		command := &topLevelCommands[index]
		entries = append(entries, RootHelpEntry{
			Name:    command.Name,
			Summary: command.Summary,
			Aliases: append([]string(nil), command.Aliases...),
		})
	}
	for _, provider := range allProviderNames() {
		entries = append(entries, RootHelpEntry{
			Name:     provider,
			Summary:  describeProvider(provider),
			Provider: true,
		})
	}
	return entries
}
