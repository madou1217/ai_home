package completion

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestResolveSourcesHistoryAccountAndSessionHelpers(t *testing.T) {
	// addHistoryCandidates：当前词与历史整行完全一致时跳过。
	context := resolverForTest()
	context.historyEntries = []historyEntry{
		{Suffix: "codex ls", Count: 2},
		{Suffix: "codex ls more", Count: 1},
	}
	target := newCollector("ls")
	addHistoryCandidates(target, context, "ls", "codex")
	assertCandidate(t, target.items, "ls more")
	assertNoCandidate(t, target.items, "ls")

	// accountTokenBefore：首个非旗标词不是账号 token 时返回空；-- 之后停止。
	if got := accountTokenBefore([]string{"codex", "relay", "41"}); got != "" {
		t.Fatalf("非账号词应返回空: %q", got)
	}
	if got := accountTokenBefore([]string{"codex", "--", "41"}); got != "" {
		t.Fatalf("-- 之后应返回空: %q", got)
	}

	// addRelayAccountSelectors：nil 上下文/账号列表为空时静默返回。
	emptyTarget := newCollector("")
	addRelayAccountSelectors(emptyTarget, nil, "")
	addRelayAccountSelectors(emptyTarget, &resolverContext{}, "")
	if len(emptyTarget.items) != 0 {
		t.Fatalf("空上下文不应有候选: %+v", emptyTarget.items)
	}
	accounts := &resolverContext{
		accountLister: func(provider string) []accountRow {
			if provider != "codex" {
				return nil
			}
			return []accountRow{
				{Provider: "codex", CLIAccountID: "", AccountRef: "acct_skip"},
				{Provider: "codex", CLIAccountID: "41", AccountRef: "acct_c016fd7eee0f64163068"},
			}
		},
	}
	noMatch := newCollector("")
	addRelayAccountSelectors(noMatch, accounts, "codex:9")
	if len(noMatch.items) != 0 {
		t.Fatalf("账号前缀不匹配不应有候选: %+v", noMatch.items)
	}
	matched := newCollector("")
	addRelayAccountSelectors(matched, accounts, "codex:4")
	assertCandidate(t, matched.items, "codex:41")
	for _, item := range matched.items {
		if item.Value == "codex:41" && !strings.Contains(item.Description, "账号") {
			t.Fatalf("账号选择器描述缺失: %+v", item)
		}
	}

	// addAccounts：空编号跳过；includeProfile 时补 AIH Server 内置档。
	profileContext := &resolverContext{
		accountLister: func(provider string) []accountRow {
			return []accountRow{
				{Provider: "codex", CLIAccountID: "", AccountRef: "acct_skip"},
				{Provider: "codex", CLIAccountID: "41", AccountRef: "acct_c016fd7eee0f64163068"},
			}
		},
		aihServerProfileID: "profile-x",
	}
	accountTarget := newCollector("")
	addAccounts(accountTarget, profileContext, "codex", true)
	assertCandidate(t, accountTarget.items, "41")
	assertCandidate(t, accountTarget.items, "profile-x")
	noProfileTarget := newCollector("")
	addAccounts(noProfileTarget, profileContext, "codex", false)
	assertNoCandidate(t, noProfileTarget.items, "profile-x")

	// addSessionIds：无 sessionLister 静默返回；空 ID 跳过。
	silentTarget := newCollector("")
	addSessionIds(silentTarget, &resolverContext{}, "codex", "", "")
	if len(silentTarget.items) != 0 {
		t.Fatalf("无 sessionLister 不应有候选: %+v", silentTarget.items)
	}
	sessionContext := &resolverContext{
		sessionLister: func(provider, accountRef, current string) []sessionChoice {
			return []sessionChoice{
				{ID: "", Title: "empty"},
				{ID: "sess-1", Title: "", UpdatedAt: "1700000000000", Live: true},
			}
		},
	}
	sessionTarget := newCollector("")
	addSessionIds(sessionTarget, sessionContext, "codex", "", "")
	assertCandidate(t, sessionTarget.items, "sess-1")
	assertNoCandidate(t, sessionTarget.items, "empty")
	for _, item := range sessionTarget.items {
		if item.Value == "sess-1" && (!strings.Contains(item.Description, "活跃") || !strings.Contains(item.Description, "(无标题)")) {
			t.Fatalf("会话描述不完整: %+v", item)
		}
	}

	now := time.Unix(1700000000, 0)
	detail := persistentDetail(persistentChoice{Title: "标题", CreatedAt: now.Add(-2 * time.Minute).Unix()}, now)
	if !strings.Contains(detail, "2 分钟前") {
		t.Fatalf("persistentDetail 应包含相对时间: %q", detail)
	}

	if isAllDigits("") || !isAllDigits("123") || isAllDigits("12a") {
		t.Fatal("isAllDigits 判定不正确")
	}
}

func TestResolveSourcesProviderLsAndRelayBranches(t *testing.T) {
	context := resolverForTest()
	context.modelLister = func(request modelRequest) []modelChoice {
		return []modelChoice{{Value: "gpt-6.2-sol", Description: "模型"}}
	}
	lsCandidates := resolveCompletion([]string{"codex", "ls", ""}, context)
	if len(lsCandidates) == 0 {
		t.Fatalf("provider ls 应返回账号候选: %+v", lsCandidates)
	}
	listCandidates := resolveCompletion([]string{"codex", "list", ""}, context)
	if len(listCandidates) == 0 {
		t.Fatalf("provider list 应返回账号候选: %+v", listCandidates)
	}

	relayModel := resolveCompletion([]string{"codex", "relay", "claude:41", ""}, context)
	assertCandidate(t, relayModel, "gpt-6.2-sol")

	relayTarget := newCollector("")
	addRelayProviders(relayTarget)
	if len(relayTarget.items) == 0 {
		t.Fatal("addRelayProviders 应至少有一个候选")
	}
}

func TestResolveSourcesCommandPositionAndSuggestions(t *testing.T) {
	if got := nextLevelHintForNode(nil); got != "" {
		t.Fatalf("nil node 提示应为空: %q", got)
	}
	if got := nextLevelHintForNode(&commandNode{Name: "leaf"}); got != "" {
		t.Fatalf("无子命令提示应为空: %q", got)
	}
	if got := nextLevelHintForNode(&commandNode{Name: "root", Children: []commandNode{{Name: "a"}, {Name: "b"}}}); !strings.Contains(got, "下一层：a / b") {
		t.Fatalf("子命令提示=%q", got)
	}
	_ = nextLevelHintForProvider("")

	context := resolverForTest()
	binDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(binDir, "mytool"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	external := resolveCompletion([]string{"mytool"}, context)
	assertCandidate(t, external, "mytool")
	foundProxyHint := false
	for _, item := range external {
		if item.Group == groupHint && strings.Contains(item.Value, "--proxy") {
			foundProxyHint = true
		}
	}
	if !foundProxyHint {
		t.Fatalf("外部命令应给 --proxy 提示: %+v", external)
	}

	unknown := resolveCompletion([]string{"zzzzzz"}, context)
	foundUnknownHint := false
	for _, item := range unknown {
		if item.Group == groupHint && strings.Contains(item.Value, "没有 aih zzzzzz 这条命令") {
			foundUnknownHint = true
		}
	}
	if !foundUnknownHint {
		t.Fatalf("未知命令应给近似建议提示: %+v", unknown)
	}

	if got := suggestCommandNames("", 3); got != nil {
		t.Fatalf("空输入应返回 nil: %v", got)
	}
	prefixLimited := suggestCommandNames("c", 1)
	if len(prefixLimited) != 1 {
		t.Fatalf("limit 应截断前缀候选: %v", prefixLimited)
	}
	approximate := suggestCommandNames("codxe", 3)
	foundCodex := false
	for _, name := range approximate {
		if name == "codex" {
			foundCodex = true
		}
	}
	if !foundCodex {
		t.Fatalf("编辑距离建议应包含 codex: %v", approximate)
	}
	suggestTarget := newCollector("")
	addUnknownCommandHint(suggestTarget, "codxe")
	foundSuggestHint := false
	for _, item := range suggestTarget.items {
		if item.Group == groupHint && strings.Contains(item.Value, "你可能要") {
			foundSuggestHint = true
		}
	}
	if !foundSuggestHint {
		t.Fatalf("近似命令提示=%+v", suggestTarget.items)
	}
	addHistoryHints(suggestTarget, nil, "x")
	addHistoryHints(suggestTarget, &resolverContext{}, "x")
	if len(suggestTarget.items) != 1 {
		t.Fatalf("空历史提示不应追加: %+v", suggestTarget.items)
	}
}
