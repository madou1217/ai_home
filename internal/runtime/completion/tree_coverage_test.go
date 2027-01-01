package completion

import (
	"strings"
	"testing"
)

func TestWalkCommandTreeOptionsPositionalsAndEscape(t *testing.T) {
	root := &commandNode{
		Name: "root",
		Children: []commandNode{
			{Name: "Sub", Aliases: []string{"s"}, Summary: "子命令", Positionals: []positionalSpec{
				{Kind: kindProvider},
				{Kind: kindAccountTarget},
				{Kind: kindFree, Repeat: true},
			}},
		},
		Options: []optionSpec{
			{Name: "--provider", Kind: kindProvider, Aliases: []string{"-p"}},
			{Name: "--tags", Kind: kindEnum, Multi: true},
			{Name: "--flag", Kind: kindNone},
			{Name: "--unknown-value", Kind: kindRemoteServer},
		},
		Positionals: []positionalSpec{
			{Kind: kindProvider},
			{Kind: kindAccountTarget},
			{Kind: kindFree, Repeat: true},
		},
	}
	if root.positionalAt(-1) != nil || root.positionalAt(0) == nil || root.positionalAt(5) == nil {
		t.Fatal("positionalAt 边界不正确")
	}
	if got := root.findChild("s"); got == nil || got.Name != "Sub" {
		t.Fatalf("findChild 别名=%+v", got)
	}
	if root.findChild("missing") != nil || root.findOption("--missing") != nil {
		t.Fatal("未知子命令/选项应返回 nil")
	}
	if got := root.findOption("-p"); got == nil || got.Name != "--provider" {
		t.Fatalf("findOption 别名=%+v", got)
	}

	state := walkCommandTree(root, []string{"--provider", "codex"})
	if state.provider != "codex" || state.pending != nil {
		t.Fatalf("选项取值 state=%+v", state)
	}
	state = walkCommandTree(root, []string{"--provider=claude"})
	if state.provider != "claude" {
		t.Fatalf("内联取值 state=%+v", state)
	}
	state = walkCommandTree(root, []string{"--tags", "a", "b", "--provider", "codex"})
	if state.provider != "codex" || state.pending != nil {
		t.Fatalf("multi 选项后遇新旗标 state=%+v", state)
	}
	state = walkCommandTree(root, []string{"--flag", "--provider", "codex"})
	if state.provider != "codex" {
		t.Fatalf("无取值选项不应吞后续旗标 state=%+v", state)
	}
	state = walkCommandTree(root, []string{"--missing", "--unknown-value", "jp", "sub"})
	if state.server != "jp" || state.node.Name != "Sub" || state.positional != 0 {
		t.Fatalf("未知选项/子命令切换 state=%+v", state)
	}
	state = walkCommandTree(root, []string{"sub", "codex", "claude:41", "x", "y"})
	if state.node.Name != "Sub" || state.provider != "claude" || state.account != "claude:41" || state.positional != 2 {
		t.Fatalf("位置参数消费 state=%+v", state)
	}
	state = walkCommandTree(root, []string{"unknown-provider", "41", "x"})
	if state.provider != "" || state.account != "41" {
		t.Fatalf("未知 provider 位置参数 state=%+v", state)
	}
	state = walkCommandTree(root, []string{"--", "--provider", "codex"})
	if !state.escaped || state.provider != "" {
		t.Fatalf("-- 逃生门 state=%+v", state)
	}

	target := newCollector("")
	context := resolverForTest()
	resolved := resolveCommandTree(root, []string{"--", "--provider"}, "", context, target)
	if len(resolved) != 0 {
		t.Fatalf("escaped 应直接返回空: %+v", resolved)
	}
	// 选项待取值时直接给出枚举/Provider 候选。
	pendingRoot := &commandNode{Name: "cmd", Options: []optionSpec{{Name: "--tags", Kind: kindEnum, Values: []string{"a", "b"}}}}
	target = newCollector("")
	resolved = resolveCommandTree(pendingRoot, []string{"--tags"}, "", context, target)
	assertCandidate(t, resolved, "a")
	assertCandidate(t, resolved, "b")
	// 以 - 开头展示选项，包括别名与 --help/-h。
	optRoot := &commandNode{Name: "cmd", AlwaysOptions: true, Options: []optionSpec{{Name: "--provider", Aliases: []string{"-p"}, Summary: "Provider"}}}
	target = newCollector("")
	resolved = resolveCommandTree(optRoot, nil, "-", context, target)
	assertCandidate(t, resolved, "--provider")
	assertCandidate(t, resolved, "-p")
	assertCandidate(t, resolved, "--help")
	assertCandidate(t, resolved, "-h")
	// AlwaysOptions 且非 - 开头：位置参数候选也要出现。
	valueRoot := &commandNode{Name: "cmd", AlwaysOptions: true, Options: []optionSpec{{Name: "--x", Summary: "X"}}, Positionals: []positionalSpec{{Kind: kindShell}}}
	target = newCollector("")
	resolved = resolveCommandTree(valueRoot, nil, "", context, target)
	assertCandidate(t, resolved, "--x")
	assertCandidate(t, resolved, "zsh")
}

func TestEmitTreeValuesAllKinds(t *testing.T) {
	context := resolverForTest()
	context.allAccountLister = func() []accountRow {
		return []accountRow{{Provider: "codex", CLIAccountID: "41", AccountRef: "acct_c016fd7eee0f64163068"}}
	}
	context.sessionLister = func(provider, accountRef, current string) []sessionChoice {
		return []sessionChoice{{ID: "s1", Title: "", UpdatedAt: "1700000000000", Live: true}}
	}
	context.resumeLister = func(current string) []resumeChoice {
		return []resumeChoice{{ID: "r1", Title: "", Provider: "codex", UpdatedAt: 1700000000000}}
	}
	context.persistentLister = func(current string) []persistentChoice {
		return []persistentChoice{{Name: "p1", Title: "标题", Provider: "codex", Here: true, Live: true}}
	}
	var lastModelRequest modelRequest
	context.modelLister = func(request modelRequest) []modelChoice {
		lastModelRequest = request
		return []modelChoice{{Value: "m1", Description: "模型", Group: "组"}}
	}
	context.mcpLister = func(provider, accountToken string) []mcpChoice {
		return []mcpChoice{{Value: "mcp1", Description: "原生 MCP"}}
	}
	context.proxyLister = func() []proxyChoice {
		return []proxyChoice{{Value: "auto", Description: "自动"}, {Value: "exclude:cn", Description: "排除"}}
	}
	context.workspaceLister = func(request workspaceRequest) []remoteTargetChoice {
		return []remoteTargetChoice{{Value: "w1", Description: "工作区"}}
	}
	context.clipboardLister = func(current string) []clipboardChoice {
		return []clipboardChoice{{Value: "abc", Description: "#1 文本"}}
	}
	context.clientKeyLister = func() []namedChoice {
		return []namedChoice{{Value: "ck1", Description: "key"}}
	}
	context.backupTargetLister = func() []namedChoice {
		return []namedChoice{{Value: "jp", Description: "备份"}}
	}
	context.failureSignalLister = func() []namedChoice {
		return []namedChoice{{Value: "sig1", Description: "信号"}}
	}
	context.failureKindLister = func() []string { return []string{"quota"} }
	context.typoLister = func() []namedChoice {
		return []namedChoice{{Value: "gti", Description: "git"}}
	}
	context.nativePluginLister = func() []namedChoice {
		return []namedChoice{{Value: "np1", Description: "native"}}
	}
	context.pluginLister = func() []namedChoice {
		return []namedChoice{{Value: "pl1", Description: "plugin"}}
	}
	context.pluginInstanceLister = func() []namedChoice {
		return []namedChoice{{Value: "pi1", Description: "instance"}}
	}
	context.pluginContributionLister = func() []namedChoice {
		return []namedChoice{{Value: "pc1", Description: "contribution"}}
	}
	context.skillLister = func() []namedChoice {
		return []namedChoice{{Value: "sk1", Description: "skill"}}
	}
	context.remoteTargetLister = func(request remoteTargetRequest) []remoteTargetChoice {
		return []remoteTargetChoice{{Value: "srv1", Description: "远程 Server"}}
	}
	state := &treeState{node: &commandNode{Name: "cmd"}, provider: "codex"}
	base := func() *collector { return newCollector("") }

	check := func(kind valueKind, values []string, wanted string) {
		t.Helper()
		target := base()
		emitTreeValues(target, context, state, kind, values, "")
		assertCandidate(t, target.items, wanted)
	}
	check(kindEnum, []string{"e1", "e2"}, "e1")
	check(kindProvider, nil, "codex")
	check(kindAccount, nil, "41")
	check(kindAccountTarget, nil, "acct_c016fd7eee0f64163068")
	check(kindSession, nil, "s1")
	check(kindResume, nil, "r1")
	check(kindPersistent, nil, "p1")
	check(kindModel, nil, "m1")
	if lastModelRequest.Mode != "model" || lastModelRequest.Provider != "codex" {
		t.Fatalf("model 请求=%+v", lastModelRequest)
	}
	accountState := &treeState{node: &commandNode{Name: "cmd"}, provider: "codex", account: "41"}
	target := base()
	emitTreeValues(target, context, accountState, kindAlias, nil, "")
	assertCandidate(t, target.items, "m1")
	if lastModelRequest.Mode != "alias" || lastModelRequest.AccountRef != "acct_c016fd7eee0f64163068" || lastModelRequest.AccountToken != "41" {
		t.Fatalf("alias 请求=%+v", lastModelRequest)
	}
	accountRefState := &treeState{node: &commandNode{Name: "cmd"}, provider: "codex", account: "acct_c016fd7eee0f64163068"}
	target = base()
	emitTreeValues(target, context, accountRefState, kindModel, nil, "")
	if lastModelRequest.AccountRef != "acct_c016fd7eee0f64163068" {
		t.Fatalf("账号引用应解析 AccountRef: %+v", lastModelRequest)
	}
	check(kindMCP, nil, "mcp1")
	proxyTarget := base()
	emitTreeValues(proxyTarget, context, state, kindProxy, nil, "")
	assertCandidate(t, proxyTarget.items, "auto")
	assertNoCandidate(t, proxyTarget.items, "exclude:cn")
	check(kindShell, nil, "zsh")
	harnessTarget := base()
	emitTreeValues(harnessTarget, context, state, kindHarness, nil, "")
	if len(harnessTarget.items) == 0 {
		t.Fatal("harness 候选不应为空")
	}
	check(kindRemoteServer, nil, "srv1")
	check(kindRemoteWorkspace, nil, "w1")
	check(kindClipboardItem, nil, "abc")
	check(kindClientKey, nil, "ck1")
	check(kindBackupTarget, nil, "jp")
	check(kindFailureSignal, nil, "sig1")
	check(kindFailureKind, nil, "quota")
	check(kindTypo, nil, "gti")
	check(kindNativePlugin, nil, "np1")
	check(kindPluginID, nil, "pl1")
	check(kindPluginInstance, nil, "pi1")
	check(kindPluginContribution, nil, "pc1")
	check(kindSkill, nil, "sk1")

	// remote --server 下本地账号候选必须被屏蔽。
	remoteState := &treeState{node: &commandNode{Name: "ls"}, provider: "codex", server: "jp"}
	target = base()
	emitTreeValues(target, context, remoteState, kindAccount, nil, "")
	if len(target.items) != 0 {
		t.Fatalf("远程 ls 不应给本地账号: %+v", target.items)
	}
	remoteModels := &treeState{node: &commandNode{Name: "models"}, provider: "codex", server: "jp"}
	target = base()
	emitTreeValues(target, context, remoteModels, kindAccountTarget, nil, "")
	if len(target.items) != 0 {
		t.Fatalf("远程 models 不应给本地账号: %+v", target.items)
	}
	// 无 provider 的会话位置、无 lister 的上下文都静默为空。
	noProvider := &treeState{node: &commandNode{Name: "cmd"}}
	target = base()
	emitTreeValues(target, context, noProvider, kindSession, nil, "")
	if len(target.items) != 0 {
		t.Fatalf("无 provider 会话应为空: %+v", target.items)
	}
	target = base()
	emitTreeValues(target, &resolverContext{}, state, kindModel, nil, "")
	emitTreeValues(target, &resolverContext{}, state, kindProxy, nil, "")
	emitTreeValues(target, &resolverContext{}, state, kindRemoteWorkspace, nil, "")
	emitTreeValues(target, &resolverContext{}, state, kindClipboardItem, nil, "")
	emitTreeValues(target, &resolverContext{}, state, kindClientKey, nil, "")
	emitTreeValues(target, &resolverContext{}, state, kindBackupTarget, nil, "")
	emitTreeValues(target, &resolverContext{}, state, kindFailureSignal, nil, "")
	emitTreeValues(target, &resolverContext{}, state, kindFailureKind, nil, "")
	emitTreeValues(target, &resolverContext{}, state, kindTypo, nil, "")
	emitTreeValues(target, &resolverContext{}, state, kindNativePlugin, nil, "")
	emitTreeValues(target, &resolverContext{}, state, kindPluginID, nil, "")
	emitTreeValues(target, &resolverContext{}, state, kindPluginInstance, nil, "")
	emitTreeValues(target, &resolverContext{}, state, kindPluginContribution, nil, "")
	emitTreeValues(target, &resolverContext{}, state, kindSkill, nil, "")
	emitTreeValues(target, &resolverContext{}, state, kindResume, nil, "")
	emitTreeValues(target, &resolverContext{}, state, kindPersistent, nil, "")
	emitTreeValues(target, &resolverContext{}, state, kindMCP, nil, "")
	if len(target.items) != 0 {
		t.Fatalf("缺失 lister / 纯文本位置不应产生候选: %+v", target.items)
	}
	for _, kind := range []valueKind{kindFile, kindFree, kindNone} {
		target = base()
		emitTreeValues(target, context, state, kind, nil, "")
		if len(target.items) != 0 {
			t.Fatalf("%s 应交回 shell: %+v", kind, target.items)
		}
	}
	// 空字符串的持久会话候选被跳过。
	context.persistentLister = func(current string) []persistentChoice {
		return []persistentChoice{{Name: "  "}, {Name: "p2", MatchText: "m"}}
	}
	target = base()
	emitTreeValues(target, context, state, kindPersistent, nil, "")
	if len(target.items) != 1 || target.items[0].Value != "p2" {
		t.Fatalf("空名持久会话应过滤: %+v", target.items)
	}
}

func TestEmitTreeValuesEmptyDescriptions(t *testing.T) {
	context := &resolverContext{
		resumeLister: func(current string) []resumeChoice {
			return []resumeChoice{{ID: "r2", UpdatedAt: 0}}
		},
		persistentLister: func(current string) []persistentChoice {
			return []persistentChoice{{Name: "p3", UpdatedAt: 0}}
		},
	}
	state := &treeState{node: &commandNode{Name: "cmd"}, provider: "codex"}
	target := newCollector("")
	emitTreeValues(target, context, state, kindResume, nil, "")
	emitTreeValues(target, context, state, kindPersistent, nil, "")
	if len(target.items) != 2 {
		t.Fatalf("空标题兜底候选=%+v", target.items)
	}
	joined := target.items[0].Description + "|" + target.items[1].Description
	if !strings.Contains(joined, "(无标题)") {
		t.Fatalf("空标题应显示占位: %q", joined)
	}
}
