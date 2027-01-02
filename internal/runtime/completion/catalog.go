package completion

// 本文件是补全命令面的唯一数据源。新增/调整命令只改这里：
//   n(名字, 说明)             一个命令节点
//   .withAliases(别名...)     别名
//   .withChildren(子命令...)  子命令
//   .withOptions(选项...)     该层选项
//   .withPositionals(位...)   自由参数位
// 选项用 f(无值) / vf(取值) / mf(可重复取值)，参数位用 p / pr。

func n(name, summary string) commandNode {
	return commandNode{Name: name, Summary: summary}
}

func (node commandNode) withAliases(aliases ...string) commandNode {
	node.Aliases = append([]string(nil), aliases...)
	return node
}

func (node commandNode) withChildren(children ...commandNode) commandNode {
	node.Children = append([]commandNode(nil), children...)
	return node
}

func (node commandNode) withOptions(options ...optionSpec) commandNode {
	node.Options = append([]optionSpec(nil), options...)
	return node
}

func (node commandNode) withPositionals(positionals ...positionalSpec) commandNode {
	node.Positionals = append([]positionalSpec(nil), positionals...)
	return node
}

func (node commandNode) withAlwaysOptions() commandNode {
	node.AlwaysOptions = true
	return node
}

// plusOptions 在子命令现有选项之后追加父级通用选项，保持顺序稳定。
func (node commandNode) plusOptions(options ...optionSpec) commandNode {
	node.Options = append(append([]optionSpec(nil), node.Options...), options...)
	return node
}

func f(name, summary string) optionSpec {
	return optionSpec{Name: name, Summary: summary}
}

func vf(name, summary string, kind valueKind, values ...string) optionSpec {
	return optionSpec{Name: name, Summary: summary, Kind: kind, Values: values}
}

func mf(name, summary string) optionSpec {
	return optionSpec{Name: name, Summary: summary, Kind: kindProvider, Multi: true}
}

func p(kind valueKind) positionalSpec {
	return positionalSpec{Kind: kind}
}

func positionEnum(values ...string) positionalSpec {
	return positionalSpec{Kind: kindEnum, Values: values}
}

func failureStatusPosition() positionalSpec {
	return positionEnum("*", "400", "401", "403", "404", "408", "409", "413", "422", "429", "500", "502", "503", "504")
}

func pr(kind valueKind) positionalSpec {
	return positionalSpec{Kind: kind, Repeat: true}
}

func buildCommandCatalog() []commandNode {
	jsonFlag := f("--json", "以 JSON 输出")
	usageOptions := []optionSpec{
		f("--from", "起始时间（含）"), f("--to", "结束时间（含）"),
		vf("--provider", "指定 Provider", kindProvider), vf("--model", "限定模型", kindModel),
		f("--session-id", "限定某个会话"), f("--no-scan", "不重新扫描历史记录"), jsonFlag,
		f("--reindex-codex-forks", "重建 codex fork 的索引"),
	}
	mcpOptions := []optionSpec{vf("--provider", "指定 Provider", kindProvider), jsonFlag}
	skillOptions := []optionSpec{vf("--provider", "指定 Provider", kindProvider), f("--all-supported", "对所有支持的 Provider 生效"), jsonFlag}
	claimOptions := []optionSpec{f("--dry-run", "只预览"), vf("--account", "指定账号", kindAccount), jsonFlag, f("--quiet", "安静模式")}
	pluginOptions := []optionSpec{jsonFlag}
	appOptions := []optionSpec{
		f("--proxy", "按应用挂代理，可带节点/地区选择器"),
		f("--no-remember", "本次启动不覆盖已记住的网络设置"),
		f("--profile", "查看或编辑应用启动配置"),
		f("--forget-profile", "重置应用启动配置"),
		vf("--network-mode", "direct / cooperative / strict_proxy（严格模式须从看台启动）", kindFree),
		vf("--proxy-selector", "临时入口选择器：auto/节点ID/地区范围 us,jp,exclude:cn", kindProxy),
		vf("--proxy-url", "覆盖代理地址（默认 127.0.0.1:6152）", kindFree),
		f("--list", "列出本机应用（与 alt+space 工作台同源）"),
		f("--history", "查看已结束实例的历史记录"),
		f("--status", "以纯文本输出应用看台（非交互）"),
		f("--refresh", "重新扫描本机应用"),
		jsonFlag,
	}
	proxyOptions := []optionSpec{
		vf("--selector", "代理选择器 auto|pool|ssh:<id>|节点ID|地区范围 us,sg / lax / exclude:cn", kindProxy),
		f("--server", "远端 AIH Server 管理面地址"),
		f("--ssh", "用已保存的 SSH 连接建立本地转发（连接 ID）"),
		f("--ssh-via", "SSH 跳板连接 ID"),
		f("--ssh-remote-address", "SSH 远端管理面 loopback 地址"),
		f("--listen", "本地监听地址（仅 loopback）"),
		f("--peer", "在远端 aih 上启动入口并经 SSH 转发（连接 ID）"),
		f("--peer-via", "peer 的 SSH 跳板连接 ID"),
		f("--peer-aih", "远端 aih 可执行文件路径"),
		f("--no-socks", "只提供 HTTP 代理，不启动 SOCKS5"),
		vf("--http-port", "HTTP 入口端口（默认 6152）", kindFree),
		vf("--socks-port", "SOCKS5 入口端口（默认 6153）", kindFree),
		f("--anonymous", "loopback 客户端免代理凭据（默认开启；=false 恢复认证）"),
		f("--system", "写入系统 HTTP/HTTPS 代理，退出时恢复"),
		vf("--system-service", "系统网络服务名（macOS 必填）", kindEnum, "Wi-Fi", "Ethernet"),
		f("--system-dry-run", "只打印系统代理动作"),
		f("--system-force", "强制接管已有系统代理"),
		f("--renew-interval", "租约续期间隔；0 表示关闭"),
		f("--management-key-file", "从 0600 文件读取 Management Key"),
		f("--tun", "创建本地 TUN 并接管系统流量"),
		f("--tun-interface", "TUN 接口名"),
		f("--tun-address", "TUN 地址 CIDR"),
		f("--tun-mtu", "TUN MTU"),
		f("--tun-no-auto-route", "不安装 TUN 路由"),
		f("--tun-strict-route", "启用 strict_route"),
		f("--tun-stack", "TUN 栈 system|gvisor|mixed"),
		f("--tun-dns", "TUN 直连 DNS"),
		f("--tun-singbox", "sing-box 内核路径"),
		f("--tun-log-file", "TUN 内核日志路径"),
		f("--tun-dry-run", "只校验 TUN 配置"),
		jsonFlag,
	}
	remoteTargetOptions := []optionSpec{
		vf("--server", "目标 Server profile", kindRemoteServer),
		f("--server-id", "Server id"),
		vf("--workspace", "工作区 Connector", kindRemoteWorkspace),
		f("--connection", "连接 id"),
		vf("--harness", "harness", kindHarness),
		vf("--provider", "指定 Provider", kindProvider),
		vf("--account", "账号编号或 accountRef", kindAccount),
		vf("--model", "模型", kindModel),
		jsonFlag,
	}
	return append([]commandNode{
		n("ls", "列出所有工具、账号与状态（provider 位支持通配，也可 --scope）").withAliases("list").
			withOptions(mf("--scope", "按 provider 过滤（支持 * 与 ? 通配）"), vf("--server", "只读查看 Server；不带名称时交互选择", kindRemoteServer), jsonFlag).
			withPositionals(p(kindProvider), p(kindAccount)),
		n("models", "浏览模型目录、能力与账号范围；支持 Server 选择").withOptions(
			vf("--provider", "指定 Provider", kindProvider), vf("--account", "账号编号或 accountRef", kindAccount),
			vf("--server", "只读查看 Server；不带名称时交互选择", kindRemoteServer), jsonFlag,
		).withPositionals(p(kindProvider), p(kindAccount)),
		n("resume", "跨 provider 选择一段会话并续聊（不记得 id 时用这个）").
			withOptions(vf("--provider", "只看某个 Provider", kindProvider), vf("--account", "指定账号", kindAccount), f("--limit", "最多返回多少条"), jsonFlag).
			withPositionals(p(kindResume)),
		n("ss", "选择并进入一个活跃的持久会话").withAliases("sessions").
			withOptions(f("--list", "按项目预览所有活跃会话"), f("--detail", "列出活跃会话的完整状态"), f("--refresh", "强制重新采集"), f("--all-projects", "查看全部项目"), f("--all", "查看全部项目"), f("--limit", "最多返回多少条")).
			withPositionals(p(kindPersistent)).withAlwaysOptions(),
		n("usage", "按 provider / 模型统计 token 与成本").withChildren(
			n("stats", "总览").plusOptions(usageOptions...),
			n("models", "按模型汇总").plusOptions(usageOptions...),
			n("sessions", "按会话汇总").plusOptions(usageOptions...),
			n("session-detail", "单个会话明细").withPositionals(p(kindFree)).plusOptions(usageOptions...),
			n("scan", "重新扫描历史记录").plusOptions(usageOptions...),
			n("recalculate-costs", "用当前定价重算历史成本").plusOptions(usageOptions...),
		).withOptions(usageOptions...),
		n("summary", "模型用量总览（等价 aih usage stats）").plusOptions(usageOptions...),
		n("man", "在浏览器打开离线命令手册（命令 + 说明 + 搜索），并更新 man aih 手册页").withOptions(
			vf("--out", "输出文件路径", kindFile),
			f("--no-open", "只生成文件，不打开浏览器"),
			jsonFlag,
		).withPositionals(p(kindFree)),
		n("md", "用 AIH Markdown 打开文档（默认预览，全部代码高亮）").withAliases("markdown").withPositionals(p(kindFile)),
		n("todo", "交互式待办清单工作台（与 WebUI Markdown 编辑器实时同步）").withAliases("todolist").withChildren(
			n("ls", "列出或进入交互式待办清单").withAliases("list").withOptions(f("--open", "仅未完成"), f("--done", "仅已完成"), f("--all", "全部待办"), f("--group", "按分组筛选"), f("--plain", "静态纯文本输出"), jsonFlag),
			n("add", "新增一条待办").withOptions(f("--group", "所属分组"), f("--priority", "优先级 p0|p1|p2"), f("--note", "补充说明"), f("--done", "创建时即标记已完成")),
			n("done", "标记待办已完成"),
			n("reopen", "重新打开已完成待办"),
			n("toggle", "切换待办完成状态"),
			n("rm", "删除待办"),
			n("group", "管理待办分组（ls / add / rm）"),
		),
		n("update", "检查更新或通过 npm 更新 ai-home").withOptions(f("--check", "只检查是否有更新"), f("--dry-run", "只打印将要做的改动"), f("--force", "跳过确认强制执行")),
		n("uninstall", "预览或卸载本机 AIH，保留账号与会话").withOptions(f("--yes", "确认执行"), f("--dry-run", "只预览"), jsonFlag),
		n("install", "安装 / 升级 aih 发行包与托管服务").withOptions(
			vf("--home", "AIH 数据目录", kindFile),
			vf("--host-home", "宿主用户目录", kindFile),
			vf("--package-root", "发行包根目录", kindFile),
			vf("--launcher", "发行包启动器", kindFile),
			vf("--bin-dir", "命令安装目录", kindFile),
			f("--no-service", "只安装命令与数据，不启用后台服务"),
			jsonFlag,
		),
		n("account", "Server 账号管理：增删启停、默认账号、模型与额度").withOptions(f("--from-env", "从官方环境变量读取凭据"), f("--yes", "跳过确认"), f("--limit", "最多返回多少条"), vf("--after", "从某个 account_ref 之后继续", kindAccountTarget), jsonFlag).withChildren(
			n("add", "从环境变量添加静态账号").withOptions(f("--from-env", "从官方环境变量读取凭据")).withPositionals(p(kindProvider)),
			n("list", "分页列出公开账号信息").withOptions(f("--limit", "最多返回多少条"), vf("--after", "从某个 account_ref 之后继续", kindAccountTarget), jsonFlag),
			n("show", "查看一个账号详情").withPositionals(p(kindAccountTarget)),
			n("enable", "启用账号并加入 Server 路由").withPositionals(p(kindAccountTarget)),
			n("disable", "停用账号并移出 Server 路由").withPositionals(p(kindAccountTarget)),
			n("delete", "删除账号及全部从属状态").withOptions(f("--yes", "跳过确认")).withPositionals(p(kindAccountTarget)),
			n("credential", "原地更新静态凭据").withChildren(n("update", "更新静态凭据").withOptions(f("--from-env", "从官方环境变量读取凭据")).withPositionals(p(kindAccountTarget))),
			n("default", "管理 Provider 默认启动账号").withChildren(
				n("show", "查看 Provider 默认账号").withPositionals(p(kindProvider)),
				n("set", "设置 Provider 默认账号").withPositionals(p(kindProvider), p(kindAccountTarget)),
				n("clear", "清除 Provider 默认账号").withPositionals(p(kindProvider)),
			),
			n("models", "查看 / 刷新账号模型目录与策略").withChildren(
				n("list", "查看已物化账号模型").withPositionals(p(kindAccountTarget)),
				n("refresh", "刷新账号模型目录").withPositionals(p(kindAccountTarget)),
				n("set-policy", "设置人工模型策略").withPositionals(p(kindAccountTarget), p(kindModel), positionEnum("inherit", "force_enable", "force_disable")),
			),
			n("usage", "查看 / 刷新账号额度快照").withChildren(
				n("show", "查看最近额度快照").withPositionals(p(kindAccountTarget)),
				n("refresh", "真实刷新账号额度").withPositionals(p(kindAccountTarget)),
			),
			n("import", "导入官方 CLI 当前登录态").withOptions(vf("--artifact-file", "显式原生 artifact envelope", kindFile)).withPositionals(p(kindProvider)),
		),
		n("limits", "并发与速率上限：全局配置 + Provider / 账号覆盖").withOptions(jsonFlag).withChildren(
			n("show", "查看生效上限").withOptions(jsonFlag),
			n("set-global", "设置全局并发与排队参数").withOptions(f("--system-max", ""), f("--queue-limit", ""), f("--queue-wait-ms", ""), f("--retry-after", ""), f("--account-default", ""), jsonFlag),
			n("set-provider", "设置某 Provider 的并发上限").withOptions(f("--max", ""), jsonFlag).withPositionals(p(kindProvider)),
			n("unset-provider", "清除某 Provider 的覆盖").withOptions(jsonFlag).withPositionals(p(kindProvider)),
			n("set-account", "设置账号级并发 / RPM / TPM").withOptions(vf("--model", "限定模型", kindModel), f("--max", ""), f("--rpm", ""), f("--tpm", ""), jsonFlag).withPositionals(p(kindAccountTarget)),
			n("unset-account", "清除账号级覆盖").withOptions(vf("--model", "限定模型", kindModel), jsonFlag).withPositionals(p(kindAccountTarget)),
			n("preview", "预览某次请求会命中的上限").withOptions(vf("--provider", "指定 Provider", kindProvider), vf("--account", "账号", kindAccountTarget), vf("--model", "限定模型", kindModel), f("--key", "客户端 key id"), jsonFlag),
		),
		n("statusline", "定制会话底部状态栏：默认精美布局、模板或外部 statusLine 命令").withOptions(jsonFlag).withChildren(
			n("show", "查看当前生效状态栏配置").withOptions(jsonFlag),
			n("on", "开启底部状态栏"),
			n("off", "关闭底部状态栏"),
			n("preset", "切换内置预设").withPositionals(positionEnum("default", "plain")),
			n("interval", "设置刷新间隔秒数（1..60）").withPositionals(p(kindFree)),
			n("template", "设置左右模板（--left/--right）").withOptions(f("--left", "左侧模板（空串恢复内置左栏）"), f("--right", "右侧模板（空串恢复内置右栏）"), f("--interval", "刷新间隔秒数")),
			n("command", "使用外部 statusLine 命令（JSON stdin 协议）").withOptions(vf("--cmd", "statusLine 命令", kindFree)).withPositionals(pr(kindFree)),
			n("reset", "恢复默认状态栏"),
		),
		n("effort-binding", "设置/查看 effort 绑定（客户端档位 → 目标档位/账号分层映射）").withAliases("effort-bindings").withChildren(
			n("list", "列出全部 effort 连线").withAliases("ls").withOptions(jsonFlag),
			n("add", "新增一条 effort 连线").withOptions(
				vf("--source", "客户端源档位", kindEnum, canonicalEffortValues()...),
				vf("--target", "目标档位", kindEnum, canonicalEffortValues()...),
				vf("--account", "限定目标账号（codex:48 或 acct_…；缺省为池内账号）", kindAccountTarget),
				vf("--provider", "限定目标 Provider（默认 auto）", kindProvider),
				f("--priority", "优先级层（越大越先，同值同层合池，默认 0）"),
				f("--note", "备注"),
				f("--disabled", "创建为禁用状态"),
			),
			n("update", "更新指定连线（只改给出的字段）").withOptions(
				f("--id", "规则 ID（必填）"),
				vf("--source", "客户端源档位", kindEnum, canonicalEffortValues()...),
				vf("--target", "目标档位", kindEnum, canonicalEffortValues()...),
				vf("--account", "限定目标账号（codex:48 或 acct_…）", kindAccountTarget),
				vf("--provider", "目标 Provider", kindProvider),
				f("--priority", "优先级层"),
				f("--note", "备注"),
				f("--enabled", "true 或 false"),
			),
			n("rm", "删除指定连线").withAliases("delete", "remove").withOptions(f("--id", "规则 ID")).withPositionals(p(kindFree)),
			n("replace", "原子替换某源档位的全部连线（不带 --json-rules 则清空该档位）").withOptions(
				vf("--source", "客户端源档位", kindEnum, canonicalEffortValues()...),
				f("--json-rules", "连线 JSON 数组，元素含 target/priority/account 等"),
			),
			n("clear", "清空某源档位的全部持久化绑定（回到自动对齐）").withOptions(
				vf("--source", "客户端源档位", kindEnum, canonicalEffortValues()...),
			),
			n("preview", "模拟指定 effort 在某模型上的分层命中与线上发送档位").withOptions(
				vf("--effort", "high 或 high:xhigh", kindEnum, canonicalEffortValues()...),
				vf("--model", "目标模型", kindModel),
				vf("--account", "只看指定账号", kindAccountTarget),
				vf("--provider", "限定目标 Provider", kindProvider),
				jsonFlag,
			),
		),
		n("failure-policy", "上游失败语义覆盖：账号规则 > 全局覆盖 > 内置合同").withOptions(jsonFlag).withChildren(
			n("list", "列出当前生效规则").withOptions(vf("--provider", "只看某个 Provider", kindProvider), jsonFlag),
			n("explain", "解释某个状态码会怎么处理").withOptions(f("--code", ""), f("--type", ""), f("--retry-after-ms", ""), jsonFlag).withPositionals(p(kindProvider), failureStatusPosition()),
			n("set", "覆盖某 Provider 的状态语义").withOptions(f("--semantic", ""), vf("--block-scope", "阻断范围", kindEnum, "account", "account_model")).withPositionals(p(kindProvider), failureStatusPosition()),
			n("set-policy", "设置全局阈值 / 窗口 / 冷却").withOptions(f("--threshold", ""), f("--window-ms", ""), f("--cooldown-ms", "")).withPositionals(p(kindFree)),
			n("unset", "删除一条覆盖").withPositionals(p(kindFailureSignal)),
			n("unset-policy", "删除一条全局策略").withPositionals(p(kindFailureKind)),
			n("disable", "停用一条规则").withPositionals(p(kindFailureSignal)),
			n("enable", "启用一条规则").withPositionals(p(kindFailureSignal)),
		),
		n("client-keys", "网关客户端 key：创建 / 轮换 / 限额 / 统计").withAliases("apikeys").withOptions(jsonFlag).withChildren(
			n("list", "列出 key（只显示前缀）").withOptions(jsonFlag),
			n("create", "创建 key（secret 只输出一次）").withOptions(f("--name", "key 名称"), f("--max-concurrency", ""), f("--rpm", ""), f("--tpm", "")),
			n("show", "查看 key 详情").withOptions(jsonFlag).withPositionals(p(kindClientKey)),
			n("rename", "重命名 key").withOptions(f("--name", "新名称")).withPositionals(p(kindClientKey)),
			n("enable", "启用 key").withPositionals(p(kindClientKey)),
			n("disable", "停用 key").withPositionals(p(kindClientKey)),
			n("delete", "删除 key").withPositionals(p(kindClientKey)),
			n("rotate", "轮换 key secret").withPositionals(p(kindClientKey)),
			n("limits", "设置 key 的并发 / 速率 / 日额度").withOptions(f("--max-concurrency", ""), f("--rpm", ""), f("--tpm", ""), f("--daily-tokens", "")).withPositionals(p(kindClientKey)),
			n("stats", "查看 key 用量统计").withOptions(vf("--key", "key id", kindClientKey), vf("--granularity", "统计粒度", kindEnum, "minute", "hour"), f("--from-ms", ""), f("--to-ms", ""), jsonFlag),
		),
		n("zcode-url", "处理 zcode:// 登录回调（交给登录任务）").withPositionals(p(kindFree)),
		n("app", "本机应用看台 / 按需启动；按应用记住网络设置，看台显示出口国家/城市").withOptions(appOptions...).withPositionals(p(kindFree)),
		n("exec", "通过代理运行外部命令；常用简写 aih git pull、aih brew install、aih apt update").withOptions(
			vf("--proxy", "仅本次命令：auto、节点、地区或 HTTP(S) 地址", kindProxy),
			f("--", "后面是外部命令与原生参数"),
		),
		n("proxy", "把远端出口租约变成本机 HTTP / SOCKS5 代理").withOptions(proxyOptions...).withChildren(
			n("serve", "建立代理入口（默认命令）").withOptions(proxyOptions...),
			n("pool", "只读查看全局出口、节点 ID 和所属池").withOptions(jsonFlag, vf("--pool-id", "按池 ID 筛选", kindFree), vf("--query", "节点 ID、名称、协议或地址", kindFree), vf("--page", "页码", kindFree)),
			n("regions", "列出地区码与中文名（2 字国家 / 3 字城市）").withOptions(jsonFlag, f("--all", "展开全部城市码")),
			n("service", "代理入口的托管服务").withChildren(
				n("install", "安装代理守护服务"),
				n("uninstall", "移除代理守护服务"),
				n("status", "查看代理守护服务状态"),
			),
		),
		n("remote", "远程执行目标、Server/Workspace/Harness/Model 选择与预检").withChildren(
			n("target", "解析远程执行目标").withChildren(
				n("ls", "列出远端执行事实（工作区 / Harness / 账号 / 模型）").withAliases("list").withOptions(remoteTargetOptions...),
				n("resolve", "解析一个远程目标").withOptions(remoteTargetOptions...).withPositionals(p(kindFree)),
				n("doctor", "预检远程目标能力").withOptions(remoteTargetOptions...).withPositionals(p(kindFree)),
			),
		),
		n("workspace", "本地工作区 Connector：只暴露显式目录，不启动模型").withChildren(
			n("connect", "连接本地目录并从远程 Server 观测").withOptions(vf("--server", "目标 Server profile", kindRemoteServer), vf("--root", "本地目录", kindFile), f("--label", ""), f("--code", ""), f("--no-reconnect", ""), f("--no-command", ""), vf("--approval", "", kindEnum, "destructive", "never", "all"), jsonFlag),
			n("ls", "列出已登记的工作区").withAliases("list").withOptions(vf("--server", "目标 Server profile", kindRemoteServer), jsonFlag),
			n("enroll", "生成一次性 enrollment code").withOptions(vf("--server", "目标 Server profile", kindRemoteServer), f("--label", ""), jsonFlag),
			n("revoke", "撤销工作区登记").withOptions(vf("--server", "目标 Server profile", kindRemoteServer)).withPositionals(p(kindRemoteWorkspace)),
			n("approvals", "审批远程命令请求").withChildren(
				n("ls", "列出待审批请求").withOptions(vf("--server", "目标 Server profile", kindRemoteServer), jsonFlag),
				n("approve", "批准一个请求").withOptions(vf("--server", "目标 Server profile", kindRemoteServer), jsonFlag).withPositionals(p(kindRemoteWorkspace), p(kindFree)),
				n("deny", "拒绝一个请求").withOptions(vf("--server", "目标 Server profile", kindRemoteServer), jsonFlag).withPositionals(p(kindRemoteWorkspace), p(kindFree)),
			),
			n("sessions", "列出工作区会话").withOptions(vf("--server", "目标 Server profile", kindRemoteServer), jsonFlag),
		),
		n("server", "管理本机 OpenAI 兼容网关").withAliases("serve", "daemon").withOptions(jsonFlag).withChildren(
			n("start", "启动（daemon 模式）").withOptions(f("--graceful", "平滑停止/重启")),
			n("restart", "重启").withOptions(f("--graceful", "平滑停止/重启")),
			n("stop", "停止").withOptions(f("--graceful", "平滑停止/重启")),
			n("status", "查看状态").withOptions(jsonFlag),
			n("serve", "前台运行"),
			n("add", "保存并选中一个远程 Server").withOptions(vf("--url", "Server HTTP(S) 地址", kindFree), vf("--endpoint", "--url 别名", kindFree), vf("--management-key", "管理凭据（优先使用 stdin）", kindFree), f("--management-key-stdin", "从非 TTY 标准输入读取管理凭据"), jsonFlag).withPositionals(p(kindFree)),
			n("ls", "选择并查看已保存的 Server").withAliases("list").withOptions(jsonFlag),
			n("use", "切换当前 Server").withOptions(jsonFlag).withPositionals(p(kindRemoteServer)),
			n("remove", "移除已保存的 Server").withAliases("rm").withOptions(jsonFlag).withPositionals(p(kindRemoteServer)),
			n("config", "查看/设置服务端配置").withOptions(serverConfigOptionSpecs()...).withAlwaysOptions().withChildren(
				n("show", "显示配置").withOptions(f("--show-secrets", ""), f("--one-line", ""), f("--qr", ""), f("--qr-url", ""), jsonFlag),
				n("get", "读取单个配置项").withOptions(f("--show-secrets", ""), jsonFlag),
				n("set", "设置配置项"),
				n("unset", "清除配置项").withPositionals(p(kindFree)),
				n("list", "列出配置项").withOptions(jsonFlag),
			),
			n("autostart", "开机自启").withChildren(n("install", "安装自启"), n("uninstall", "移除自启").withAliases("remove"), n("status", "查看自启状态")),
			n("env", "打印可用的网关环境变量"),
			n("sync-codex", "同步 Codex 账号到远端 Server").withAliases("sync_codex"),
		),
		n("desktop", "桌面端版本总览（canonical / 影子 / 运行中）").withOptions(jsonFlag).withChildren(n("status", "canonical 版本、影子副本、运行中实例与漂移").withOptions(jsonFlag)),
		n("edge", "本机入口转发（nginx / caddy / frpc）").withOptions(f("--dry-run", "只打印将要做的改动"), jsonFlag).withChildren(
			n("status", "当前入口与转发状态").withChildren(n("frpc", "frpc 入口").withOptions(jsonFlag), n("nginx", "nginx 入口").withOptions(jsonFlag), n("caddy", "caddy 入口").withOptions(jsonFlag)),
			n("plan", "只打印将要写入的配置").withChildren(n("frpc", "frpc 入口").withOptions(f("--dry-run", ""), jsonFlag), n("nginx", "nginx 入口").withOptions(f("--dry-run", ""), jsonFlag), n("caddy", "caddy 入口").withOptions(f("--dry-run", ""), jsonFlag)),
			n("apply", "写入配置并校验/重载").withChildren(n("frpc", "frpc 入口").withOptions(f("--dry-run", ""), f("--no-reload", ""), jsonFlag), n("nginx", "nginx 入口").withOptions(f("--dry-run", ""), f("--no-reload", ""), jsonFlag), n("caddy", "caddy 入口").withOptions(f("--dry-run", ""), f("--no-reload", ""), jsonFlag)),
			n("remove", "移除受管条目").withChildren(n("frpc", "frpc 入口").withOptions(f("--name", ""), f("--dry-run", ""), jsonFlag)),
		),
		n("claim", "领取账号福利 / 活动（签到）").withOptions(claimOptions...).withChildren(
			n("qoder", "Qoder 每日签到").plusOptions(claimOptions...),
			n("qodercn", "Qoder 国内站每日签到").plusOptions(claimOptions...),
			n("zcode", "ZCode 活动领取").plusOptions(claimOptions...),
			n("all", "全部可领取项（默认）").plusOptions(claimOptions...),
		),
		n("collab", "本地 Agent 会话协作邮箱").withChildren(n("catalog", "客户端与 Harness 目录"), n("init", "创建私有房间"), n("enroll", "注册会话成员"), n("config", "生成客户端 MCP 配置片段"), n("pi-extension", "生成绑定原生 Pi 会话的扩展"), n("dsh-extension", "生成绑定原生 DSH 会话的扩展").withOptions(f("--auto-turn", "显式允许消息唤醒模型回合")), n("claude-bridge", "显式启动常驻 Claude 协作会话"), n("codex-bridge", "显式启动常驻 Codex 协作会话"), n("canonical-bridge", "显式授权向现有 Canonical 会话队列投递").withOptions(f("--watch", "持续监听，最多受理四条新消息")), n("mcp", "启动成员 MCP 邮箱")),
		n("harness", "用某个 Provider 的某个账号跑外部 harness（经本地网关 relay）").withChildren(buildHarnessNodes()...).withOptions(vf("--provider", "指定 Provider", kindProvider), vf("--account", "账号编号或 accountRef", kindAccount), vf("--model", "模型", kindModel), vf("--model-alias", "临时转发", kindAlias), jsonFlag, f("--list", "只列出 harness")),
		n("shell", "终端集成：补全、拼写纠正、rc 片段管理").withOptions(vf("--shell", "目标 shell", kindShell), f("--rc-file", "写入哪个 shell rc 文件"), f("--all", "对所有已安装 shell 执行"), f("--completion", "开启 TAB 补全"), f("--typo", "开启纠错建议"), f("--wrapper", "开启 aih 包装函数"), f("--no-typo", "不安装拼写纠正"), f("--no-completion", "不安装 TAB 补全"), f("--no-wrapper", "不安装包装函数"), f("--dry-run", "只打印将要做的改动"), jsonFlag).withChildren(
			n("status", "当前 shell 集成状态").withOptions(jsonFlag),
			n("plan", "打印将要写入 rc 的片段（不写文件）").withOptions(vf("--shell", "目标 shell", kindShell), f("--rc-file", ""), jsonFlag),
			n("apply", "写入 shell 集成（带备份）").withOptions(vf("--shell", "目标 shell", kindShell), f("--rc-file", ""), f("--all", ""), f("--completion", ""), f("--typo", ""), f("--wrapper", ""), f("--no-typo", ""), f("--no-completion", ""), f("--no-wrapper", ""), f("--dry-run", ""), jsonFlag),
			n("remove", "移除 aih 写入的片段").withOptions(vf("--shell", "目标 shell", kindShell), f("--rc-file", ""), f("--all", ""), f("--dry-run", ""), jsonFlag),
			n("snippet", "只打印片段（可 eval）").withOptions(vf("--shell", "目标 shell", kindShell), f("--rc-file", ""), jsonFlag),
			n("doctor", "检查实际安装、语法与补全入口").withOptions(vf("--shell", "目标 shell", kindShell), jsonFlag),
			n("typo", "查看/遗忘已学习的拼写纠正").withChildren(n("list", "列出已学习纠正"), n("forget", "遗忘一条纠正").withPositionals(p(kindTypo))),
		),
		n("agent", "TUI harness 的会话适配层：用哪个 adapter、三种交互从哪来").withOptions(jsonFlag).withChildren(
			n("adapters", "每个 harness 的 adapter 候选与实现状态").withOptions(jsonFlag),
			n("capabilities", "某 harness 的审批/提问/计划确认支持级别").withOptions(jsonFlag).withPositionals(p(kindProvider)),
			n("probe", "现在实际会选中哪个 adapter").withOptions(jsonFlag).withPositionals(p(kindProvider)),
		),
		n("export", "导出账号（aih 原生 JSON，含明文凭据）").withPositionals(p(kindFile), pr(kindFile)),
		n("import", "导入 aih 账号文件").withOptions(f("--dry-run", "只打印将要做的改动")).withPositionals(pr(kindFile)),
		n("clip", "跨设备剪贴板历史、终端选择器、采集与 Vim 粘贴").withChildren(
			n("ls", "列出最近的剪贴板历史").withAliases("list").withOptions(
				f("--limit", "最多返回多少条"),
				vf("--kind", "按内容类型过滤", kindEnum, "text", "link", "image", "file"),
				jsonFlag,
			),
			n("show", "查看单条剪贴板详情").withOptions(jsonFlag, f("--raw", "输出原始字节")).withPositionals(p(kindClipboardItem)),
			n("paste", "输出剪贴板原始内容到标准输出（默认最新一条）").withOptions(f("--stdout", "输出到标准输出"), jsonFlag).withPositionals(p(kindClipboardItem)),
			n("copy", "将历史条目写回本机系统剪贴板").withPositionals(p(kindClipboardItem)),
			n("pin", "置顶或取消置顶条目").withOptions(f("--off", "取消置顶")).withPositionals(p(kindClipboardItem)),
			n("rm", "软删除一条或多条历史").withAliases("remove", "delete").withPositionals(pr(kindClipboardItem)),
			n("clear", "清空剪贴板历史（默认保留置顶）").withOptions(f("--yes", "确认清空"), f("--all", "连同置顶条目一并清空")),
			n("status", "查看本机剪贴板采集、同步与设备状态").withOptions(jsonFlag),
			n("pick", "打开终端交互选择器").withOptions(
				vf("--kind", "按内容类型过滤", kindEnum, "text", "link", "image", "file"),
				f("--query", "初始搜索词"),
				f("--limit", "最多加载条数"),
				f("--stdout", "选中后将内容输出到标准输出"),
			),
			n("ui", "pick 的别名：打开终端交互选择器").withOptions(
				vf("--kind", "按内容类型过滤", kindEnum, "text", "link", "image", "file"),
				f("--query", "初始搜索词"),
				f("--limit", "最多加载条数"),
				f("--stdout", "选中后将内容输出到标准输出"),
			),
			n("enable", "启用本机剪贴板采集"),
			n("disable", "停用本机剪贴板采集"),
			n("sync", "与远端 Server 加密同步剪贴板").withOptions(
				f("--once", "只同步一次（默认）"),
				f("--watch", "持续循环同步"),
				vf("--server", "目标 Server profile", kindRemoteServer),
			),
			n("orbit", "在工作区或桌面 Quick Orbit 中打开 Paste Nexus").withAliases("quick").withOptions(
				f("--workspace", "打开完整工作区而不是 Quick Orbit"),
				vf("--position", "Quick Orbit 锚点位置", kindEnum, "bottom", "left", "right"),
				f("--print", "只打印将要运行的命令"),
				f("--browser", "指定 Chromium 浏览器路径"),
			),
			n("workspace", "打开 Paste Nexus 完整工作区").withOptions(f("--print", "只打印将要运行的命令"), f("--browser", "指定 Chromium 浏览器路径")),
			n("shortcut", "安装桌面 Quick Orbit 启动器").withAliases("hotkey").withChildren(
				n("install", "写入 Windows .lnk 或 Linux .desktop 启动器"),
				n("print", "打印启动器内容而不写入"),
			),
			n("vim", "安装或打印 Vim 粘贴插件").withChildren(
				n("install", "幂等写入 ~/.vim/plugin/aih_clipboard.vim"),
				n("print", "打印 Vim 插件脚本"),
			),
		),
		n("backup", "导出 / 导入 / 远程自动备份").withOptions(f("--name", "目标名称"), f("--port", "SSH 端口"), f("--key", "SSH 私钥"), f("--remote-dir", "远端目录"), f("--password-env", "密码环境变量"), f("--strategy", "备份策略"), f("--interval", "备份间隔"), f("--debounce", "防抖秒数"), vf("--enabled", "是否启用", kindEnum, "on", "off"), f("--full", "全量备份"), f("--dry-run", "只打印将要做的改动"), f("--remote", "读取远端清单"), jsonFlag).withChildren(
			n("add", "添加 SSH 备份目标").withOptions(f("--name", ""), f("--port", ""), f("--key", ""), f("--remote-dir", ""), f("--password-env", ""), f("--strategy", "")).withPositionals(p(kindFree)),
			n("list", "列出目标与最近结果").withAliases("ls"),
			n("remove", "删除目标").withAliases("rm").withPositionals(p(kindBackupTarget)),
			n("enable", "启用目标").withPositionals(p(kindBackupTarget)),
			n("disable", "暂停目标").withPositionals(p(kindBackupTarget)),
			n("run", "立即备份（默认增量）").withOptions(f("--full", ""), f("--dry-run", "")).withPositionals(pr(kindBackupTarget)),
			n("status", "查看本地状态 / 远端清单").withOptions(f("--remote", ""), jsonFlag),
			n("test", "测试 SSH 连接").withPositionals(p(kindBackupTarget)),
			n("restore", "从远端恢复账号").withOptions(f("--dry-run", "")).withPositionals(p(kindBackupTarget)),
			n("recover", "从本地快照恢复").withOptions(f("--dry-run", ""), f("--confirm-stopped", "")).withPositionals(p(kindBackupTarget)),
			n("config", "修改自动备份参数").withOptions(f("--interval", ""), f("--debounce", ""), vf("--enabled", "", kindEnum, "on", "off")),
			n("show", "打印配置与状态"),
		),
		n("provider", "Provider 目录、资源边界与诊断").withOptions(mf("--scope", "按 provider 过滤"), jsonFlag).withChildren(
			n("ls", "列出 provider 与各自的账号数（支持通配）").withOptions(mf("--scope", "按 provider 过滤"), jsonFlag),
			n("capabilities", "列出各 provider 的资源边界").withOptions(jsonFlag),
			n("doctor", "本机可用性与受管资源状态").withOptions(jsonFlag),
			n("models", "查看某个 Provider 的账号模型目录").withOptions(vf("--server", "只读查看 Server；不带名称时交互选择", kindRemoteServer), jsonFlag).withPositionals(p(kindProvider), p(kindAccountTarget)),
		),
		n("native", "原生宿主投影（plugin）").withChildren(n("plugin", "Codex/Claude/OpenCode 原生插件投影").withChildren(
			n("list", "列出原生插件"),
			n("install", "安装投影").withPositionals(p(kindFile)),
			n("enable", "启用").withPositionals(p(kindNativePlugin)),
			n("disable", "停用").withPositionals(p(kindNativePlugin)),
			n("remove", "移除").withPositionals(p(kindNativePlugin)),
			n("inspect", "查看详情").withPositionals(p(kindFile)),
			n("project", "重新投影").withPositionals(p(kindFile)),
			n("doctor", "检查一致性"),
		).withOptions(vf("--provider", "指定 Provider", kindProvider), jsonFlag)),
		n("mcp", "管理并测试原生 MCP 投影").withOptions(mcpOptions...).withChildren(
			n("list", "列出已登记 MCP").plusOptions(mcpOptions...),
			n("add", "登记一个 stdio MCP").withPositionals(p(kindFree), p(kindFree)).plusOptions(mcpOptions...),
			n("test", "运行并握手测试").withPositionals(p(kindFree)).plusOptions(mcpOptions...),
			n("tools", "列出工具").withPositionals(p(kindFree)).plusOptions(mcpOptions...),
			n("call", "调用一个工具").withPositionals(p(kindFree), p(kindFree), pr(kindFree)).plusOptions(mcpOptions...),
			n("enable", "写入原生配置").withPositionals(p(kindFree)).plusOptions(mcpOptions...),
			n("disable", "停用原生投影").withPositionals(p(kindFree)).plusOptions(mcpOptions...),
			n("remove", "移除登记").withPositionals(p(kindFree)).plusOptions(mcpOptions...),
			n("doctor", "检查投影一致性").plusOptions(mcpOptions...),
		),
		n("skill", "管理原生 skill 与指令投影").withOptions(skillOptions...).withChildren(
			n("list", "列出 skill").plusOptions(skillOptions...),
			n("install", "安装并启用").withPositionals(p(kindFile)).plusOptions(skillOptions...),
			n("enable", "启用").withPositionals(p(kindSkill)).plusOptions(skillOptions...),
			n("disable", "停用").withPositionals(p(kindSkill)).plusOptions(skillOptions...),
			n("remove", "移除").withPositionals(p(kindSkill)).plusOptions(skillOptions...),
			n("doctor", "检查投影一致性").plusOptions(skillOptions...),
		),
		n("plugin", "AIH 插件包与实例").withOptions(pluginOptions...).withChildren(
			n("validate", "校验插件包").withPositionals(p(kindFile)).plusOptions(pluginOptions...),
			n("pack", "打包成离线插件包").withPositionals(p(kindFile)).plusOptions(pluginOptions...),
			n("keygen", "生成发布密钥对").plusOptions(pluginOptions...),
			n("trust", "把发布公钥加入本机信任根").withOptions(f("--trust-key", "")).plusOptions(pluginOptions...),
			n("untrust", "移除发布公钥").withPositionals(p(kindFree)).plusOptions(pluginOptions...),
			n("trusted", "列出信任的发布公钥").plusOptions(pluginOptions...),
			n("install", "安装插件包").withOptions(f("--trust-key", ""), f("--require-signed", "")).withPositionals(p(kindFile)).plusOptions(pluginOptions...),
			n("list", "已安装插件与实例").withAliases("status").plusOptions(pluginOptions...),
			n("enable", "启用实例").withOptions(vf("--instance", "实例 ID", kindPluginInstance), f("--version", ""), f("--accept-permissions", "")).withPositionals(p(kindPluginID)).plusOptions(pluginOptions...),
			n("disable", "停用实例").withOptions(f("--remove", "")).withPositionals(p(kindPluginInstance)).plusOptions(pluginOptions...),
			n("uninstall", "卸载插件").withOptions(f("--version", "")).withPositionals(p(kindPluginID)).plusOptions(pluginOptions...),
			n("call", "调试调用一个贡献项").withOptions(f("--value-json", ""), f("--timeout", ""), f("--timeout-ms", "")).withPositionals(p(kindPluginContribution)).plusOptions(pluginOptions...),
			n("doctor", "检查制品/签名/权限").plusOptions(pluginOptions...),
		),
		n("ssh", "非零客户端 SSH 图片粘贴包装").withPositionals(pr(kindFree)),
		n("ssh-clipboard", "严格零客户端终端图片剪贴板探针").withOptions(jsonFlag, f("--paste-event", "用真实粘贴事件测试"), f("--timeout-ms", "超时毫秒数")).withChildren(n("probe", "诊断真实粘贴路径").withOptions(jsonFlag, f("--paste-event", ""), f("--timeout-ms", ""))),
		n("clip-agent", "SSH RemoteForward 剪贴板图片提供方").withChildren(n("start", "启动本机剪贴板代理")),
		n("help", "打印用法").withAliases("--help", "-h").withPositionals(p(kindProvider)),
	}, operationalCommandNodes()...)
}

func buildHarnessNodes() []commandNode {
	items := harnessSubcommands()
	nodes := make([]commandNode, 0, len(items))
	harnessOptions := []optionSpec{
		vf("--provider", "指定 Provider", kindProvider),
		vf("--account", "账号编号或 accountRef", kindAccount),
		vf("--model", "模型", kindModel),
		vf("--model-alias", "临时转发", kindAlias),
		jsonFlagOnly(),
		f("--list", "只列出 harness"),
	}
	for _, item := range items {
		nodes = append(nodes, n(item.Name, item.Summary).withOptions(harnessOptions...).withChildren(
			n("models", "只读 harness 可选模型").withOptions(
				vf("--server", "只读查看 Server；不带名称时交互选择", kindRemoteServer),
				vf("--provider", "指定 Provider", kindProvider),
				vf("--account", "账号", kindAccount),
				jsonFlagOnly(),
			),
		))
	}
	return nodes
}

func jsonFlagOnly() optionSpec {
	return f("--json", "以 JSON 输出")
}
