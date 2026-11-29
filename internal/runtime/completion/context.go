package completion

import "time"

// accountRow 是 `account_cli_aliases` 的一行（用户可见的 CLI 编号）。
type accountRow struct {
	Provider     string
	CLIAccountID string
	AccountRef   string
}

// modelRequest 描述一次模型候选查询的定位信息。
type modelRequest struct {
	Provider     string
	AccountRef   string
	AccountToken string
	Current      string
	Mode         string
}

// modelChoice 是一条模型/别名候选。Group 决定协议里的分组列：
// zsh 按组名分节显示，组的出现顺序就是优先级顺序。
type modelChoice struct {
	Value       string
	Description string
	Group       string
}

// sessionChoice 是一条 provider 会话候选（updatedAt 保持字符串以对齐 Node 缓存）。
type sessionChoice struct {
	ID        string
	Title     string
	UpdatedAt string
	Live      bool
}

// resumeChoice 是跨 provider 的最近会话候选。
type resumeChoice struct {
	ID          string
	Title       string
	UpdatedAt   int64
	Provider    string
	ProjectPath string
}

// persistentChoice 是一条持久会话候选。
type persistentChoice struct {
	Name      string
	Title     string
	Provider  string
	CreatedAt int64
	UpdatedAt int64
	Here      bool
	Live      bool
	MatchText string
}

// peerChoice 是 peer 收件人/消息候选（Detail 已压平）。
type peerChoice struct {
	Value  string
	Detail string
}

// proxyChoice 是代理节点候选。
type proxyChoice struct {
	Value       string
	Description string
}

// mcpChoice is one selectable MCP id for the current provider/account.
type mcpChoice struct {
	Value       string
	Description string
}

// namedChoice is a generic value + description pair for locally stored ids.
type namedChoice struct {
	Value       string
	Description string
}

// clipboardChoice is one selectable clipboard item id prefix and preview summary.
type clipboardChoice struct {
	Value       string
	Description string
}

// resolverContext 注入所有动态候选来源；每项都允许为空，解析器按位置惰性调用。
type resolverContext struct {
	historyEntries           []historyEntry
	historyLimit             int
	accountLister            func(provider string) []accountRow
	allAccountLister         func() []accountRow
	proxyLister              func() []proxyChoice
	sessionLister            func(provider, accountRef, current string) []sessionChoice
	resumeLister             func(current string) []resumeChoice
	persistentLister         func(current string) []persistentChoice
	peerLister               func(current string) []peerChoice
	peerMessageLister        func(current string) []peerChoice
	modelLister              func(request modelRequest) []modelChoice
	mcpLister                func(provider, accountToken string) []mcpChoice
	remoteTargetLister       func(request remoteTargetRequest) []remoteTargetChoice
	workspaceLister          func(request workspaceRequest) []remoteTargetChoice
	clipboardLister          func(current string) []clipboardChoice
	appLister                func() []namedChoice
	clientKeyLister          func() []namedChoice
	backupTargetLister       func() []namedChoice
	failureSignalLister      func() []namedChoice
	failureKindLister        func() []string
	typoLister               func() []namedChoice
	nativePluginLister       func() []namedChoice
	pluginLister             func() []namedChoice
	pluginInstanceLister     func() []namedChoice
	pluginContributionLister func() []namedChoice
	skillLister              func() []namedChoice
	nativeFlagLister         func(provider, current string) []nativeFlagEntry
	nativeFlagValueLister    func(provider, flag string) []string
	aihServerProfileID       string
	now                      time.Time
}

// remoteTargetRequest describes one progressive remote target lookup.
type remoteTargetRequest struct {
	Action     string
	Server     string
	ServerID   string
	Field      string
	Workspace  string
	Connection string
	Harness    string
	Provider   string
	Account    string
	Model      string
	Current    string
}

// remoteTargetChoice is a sanitized remote candidate used only for completion.
type remoteTargetChoice struct {
	Value       string
	Description string
	Group       string
}

// aihServerProfileID 是内置网关档的稳定标识。
const aihServerProfileID = ".aih-server"
