package completion

import (
	"strings"
	"testing"
	"time"

	"github.com/madou1217/ai_home/core/providers"
)

func TestProviderFactsAndExternalHelpers(t *testing.T) {
	names := providerNames()
	if len(names) == 0 {
		t.Fatal("providerNames 不应为空")
	}
	all := allProviderNames()
	if len(all) < len(names) {
		t.Fatalf("allProviderNames 应包含 CLI Provider: %v", all)
	}
	if !isProviderName("codex") || isProviderName("workbuddy") || isProviderName("unknown") || isProviderName("") {
		t.Fatal("isProviderName 判定不正确")
	}
	if !knownProvider("workbuddy") || knownProvider("unknown") {
		t.Fatal("knownProvider 判定不正确")
	}
	if providerLabelOrID("codex") == "" || providerLabelOrID("unknown-provider") == "" {
		t.Fatal("providerLabelOrID 应返回非空展示名或 fallback")
	}
	if providerSiteLabel(providers.SiteGlobal) != "国际站" || providerSiteLabel(providers.SiteCN) != "国内站" || providerSiteLabel(providers.Site("")) != "" {
		t.Fatal("providerSiteLabel 判定不正确")
	}
	if providerMenuLabel("unknown-provider") == "" {
		t.Fatal("未知 Provider 应回落 fallback label")
	}
	if !providerSupportsDesktop("codex") || providerSupportsDesktop("unknown") {
		t.Fatal("providerSupportsDesktop 判定不正确")
	}
	if !providerHasCLI("codex") || providerHasCLI("workbuddy") || providerHasCLI("unknown") {
		t.Fatal("providerHasCLI 判定不正确")
	}
	if !supportsAihServerProfile("codex") || supportsAihServerProfile("agy") || supportsAihServerProfile("unknown") {
		t.Fatal("supportsAihServerProfile 判定不正确")
	}
	if !providerSupportsGatewayRelay("codex") || providerSupportsGatewayRelay("unknown") {
		t.Fatal("providerSupportsGatewayRelay 判定不正确")
	}
	if !providerSupportsCLILogin("codebuddy") || !providerSupportsCLILogin("agy") || providerSupportsCLILogin("unknown") {
		t.Fatal("providerSupportsCLILogin 判定不正确")
	}
	if providerLoginArgs("unknown") != nil {
		t.Fatal("未知 Provider loginArgs 应为空")
	}
	if providerSessionCommand("codex", "resume") == nil || providerSessionCommand("codex", "fork") == nil || providerSessionCommand("unknown", "resume") != nil {
		t.Fatal("providerSessionCommand 判定不正确")
	}
	if !providerSupportsHostDefault("codex") || providerSupportsHostDefault("unknown") {
		t.Fatal("providerSupportsHostDefault 判定不正确")
	}

	if !managesProxyFlag([]string{"codex", "install"}) || !managesProxyFlag([]string{"claude", "update"}) || managesProxyFlag([]string{"codex", "ls"}) {
		t.Fatal("Provider install/update 才管理 --proxy")
	}
	if !managesProxyFlag([]string{"exec"}) || managesProxyFlag([]string{"ls"}) {
		t.Fatal("exec 应管理 --proxy")
	}
	for _, name := range []string{"", "-x", "__x", "a/b", `a\b`, "123", "aih", "aih-go", "version", "doctor", "codex", "ls"} {
		if ExternalCommand(name) {
			t.Fatalf("%q 不应判为外部命令", name)
		}
	}
}

func TestResolveSourceHelpers(t *testing.T) {
	if !managesReadOnlyServerFlag([]string{"ls"}) || !managesReadOnlyServerFlag([]string{"list"}) || !managesReadOnlyServerFlag([]string{"models"}) {
		t.Fatal("根命令读视图应管理 --server")
	}
	if !managesReadOnlyServerFlag([]string{"codex", "ls"}) || !managesReadOnlyServerFlag([]string{"codex", "list"}) || !managesReadOnlyServerFlag([]string{"codex", "models"}) {
		t.Fatal("Provider 读视图应管理 --server")
	}
	if !managesReadOnlyServerFlag([]string{"provider", "models"}) || !managesReadOnlyServerFlag([]string{"harness", "pi", "models"}) {
		t.Fatal("provider/harness models 应管理 --server")
	}
	if managesReadOnlyServerFlag([]string{"codex", "usage"}) || managesReadOnlyServerFlag([]string{"server", "config"}) {
		t.Fatal("非读视图不应管理 --server")
	}
	if !isRelayAccountID("41") || !isRelayAccountID("acct_0123456789abcdef0123") || isRelayAccountID("abc") {
		t.Fatal("isRelayAccountID 判定不正确")
	}
	if got := accountTokenBefore([]string{"codex", "41", "--model"}); got != "41" {
		t.Fatalf("accountTokenBefore=%q", got)
	}
	if got := accountTokenBefore([]string{"codex", "--model"}); got != "" {
		t.Fatalf("无账号应返回空: %q", got)
	}
	if got := accountTokenBefore([]string{"codex", "--", "41"}); got != "" {
		t.Fatalf("-- 之后不应识别账号: %q", got)
	}

	target := newCollector("")
	addTopLevelCommands(target)
	assertCandidate(t, target.items, "ls")
	assertCandidate(t, target.items, "codex")
	addRegisteredProviders(target)
	assertCandidate(t, target.items, "workbuddy")
	relayTarget := newCollector("")
	addRelayProviders(relayTarget)
	assertCandidate(t, relayTarget.items, "codex")

	context := resolverForTest()
	selectors := newCollector("")
	addRelayAccountSelectors(selectors, context, "codex:")
	assertCandidate(t, selectors.items, "codex:41")
	selectorHint := newCollector("")
	addRelayAccountSelectors(selectorHint, context, "")
	if len(selectorHint.items) == 0 || selectorHint.items[0].Group != groupHint {
		t.Fatalf("空输入应给出固定账号提示: %+v", selectorHint.items)
	}

	mcpTarget := newCollector("")
	addMCPChoices(mcpTarget, &resolverContext{
		mcpLister: func(provider, accountToken string) []mcpChoice {
			return []mcpChoice{{Value: "mcp1", Description: "one"}, {Value: "mcp2", Description: "two"}}
		},
	}, "codex", "41", "")
	assertCandidate(t, mcpTarget.items, "mcp1")
	assertCandidate(t, mcpTarget.items, "mcp2")
	selected := newCollector("")
	addMCPChoices(selected, &resolverContext{
		mcpLister: func(provider, accountToken string) []mcpChoice {
			return []mcpChoice{{Value: "mcp1", Description: "one"}, {Value: "mcp2", Description: "two"}}
		},
	}, "codex", "", "mcp1,")
	assertCandidate(t, selected.items, "mcp1,mcp2")
	assertNoCandidate(t, selected.items, "mcp1,mcp1")
	mcpNames := newCollector("")
	addMCPNames(mcpNames, &resolverContext{
		mcpLister: func(provider, accountToken string) []mcpChoice {
			return []mcpChoice{{Value: "mcp1"}}
		},
	}, []string{"codex", "41", "--mcp"}, "codex", "")
	assertCandidate(t, mcpNames.items, "mcp1")

	row := persistentChoice{Name: "sess", Title: "标题", Provider: "codex", Here: true, Live: true}
	detail := persistentDetail(row, time.Now())
	for _, want := range []string{"◆ 当前目录", "标题", "codex", "● 运行中"} {
		if !strings.Contains(detail, want) {
			t.Fatalf("persistentDetail 缺少 %q: %q", want, detail)
		}
	}
	if got := persistentDetail(persistentChoice{}, time.Now()); got != "持久会话" {
		t.Fatalf("空详情应回落: %q", got)
	}

	if got := listCompletionServerProfiles(&resolverContext{}, ""); got != nil {
		t.Fatalf("无 remoteTargetLister 应返回 nil: %v", got)
	}
	profiles := listCompletionServerProfiles(&resolverContext{
		remoteTargetLister: func(request remoteTargetRequest) []remoteTargetChoice {
			return []remoteTargetChoice{{Value: "s1", Description: "Server 1", Group: "远程 Server"}}
		},
	}, "s")
	if len(profiles) != 1 || profiles[0].Value != "s1" {
		t.Fatalf("listCompletionServerProfiles=%+v", profiles)
	}
}

func TestResolveCompletionExtraBranches(t *testing.T) {
	context := resolverForTest()
	context.mcpLister = func(provider, accountToken string) []mcpChoice {
		return []mcpChoice{{Value: "demo", Description: "demo mcp"}}
	}
	providerCandidates := resolveCompletion([]string{"--provider", ""}, context)
	assertCandidate(t, providerCandidates, "codex")
	scopeCandidates := resolveCompletion([]string{"ls", "--scope", ""}, context)
	assertCandidate(t, scopeCandidates, "codex")
	shellCandidates := resolveCompletion([]string{"shell", "--shell", ""}, context)
	assertCandidate(t, shellCandidates, "zsh")
	accountCandidates := resolveCompletion([]string{"codex", "usage", "--account", ""}, context)
	assertCandidate(t, accountCandidates, "41")
	mcpCandidates := resolveCompletion([]string{"codex", "41", "--mcp", ""}, context)
	assertCandidate(t, mcpCandidates, "demo")
	serverCandidates := resolveCompletion([]string{"ls", "--server", ""}, context)
	assertCandidate(t, serverCandidates, "active")
	aliasContext := resolverForTest()
	aliasContext.modelLister = func(request modelRequest) []modelChoice {
		if request.Mode == "alias" {
			return []modelChoice{{Value: "gpt-6.2-sol", Description: "别名"}}
		}
		return nil
	}
	aliasCandidates := resolveCompletion([]string{"codex", "relay", "41", "--model-alias", ""}, aliasContext)
	assertCandidate(t, aliasCandidates, "gpt-6.2-sol")
}
