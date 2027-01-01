package completion

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/madou1217/ai_home/core/providers"
)

func modelChoiceValues(choices []modelChoice) []string {
	values := make([]string, 0, len(choices))
	for _, choice := range choices {
		values = append(values, choice.Value)
	}
	return values
}

func writeTestFile(dir, name, content string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600)
}

func openCompletionTestDB(t *testing.T, statements ...string) string {
	t.Helper()
	home := t.TempDir()
	database, err := sql.Open("sqlite", filepath.Join(home, "aih.db"))
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	for _, statement := range statements {
		if _, err := database.Exec(statement); err != nil {
			_ = database.Close()
			t.Fatalf("exec %q: %v", statement, err)
		}
	}
	if err := database.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	return home
}

func seedModelsCompletionDB(t *testing.T) string {
	t.Helper()
	return openCompletionTestDB(t,
		`CREATE TABLE accounts (account_ref TEXT PRIMARY KEY, provider_id TEXT NOT NULL, cli_account_id INTEGER NOT NULL, enabled INTEGER NOT NULL DEFAULT 1)`,
		`CREATE TABLE account_models (account_ref TEXT NOT NULL, model_id TEXT NOT NULL, upstream_available INTEGER NOT NULL DEFAULT 0, manual_policy TEXT NOT NULL DEFAULT 'inherit', PRIMARY KEY (account_ref, model_id))`,
		`CREATE TABLE model_alias (id TEXT PRIMARY KEY, alias TEXT NOT NULL, target TEXT NOT NULL, provider TEXT NOT NULL DEFAULT 'all', enabled INTEGER NOT NULL DEFAULT 1, position INTEGER NOT NULL DEFAULT 0)`,
		`CREATE TABLE app_kv (key TEXT PRIMARY KEY, value TEXT NOT NULL)`,
		`INSERT INTO accounts (account_ref, provider_id, cli_account_id, enabled) VALUES
			('acct_c016fd7eee0f64163068','codex',41,1),
			('acct_11111111111111111111','codex',42,1),
			('acct_22222222222222222222','claude',43,1),
			('acct_33333333333333333333','codex',44,0),
			('acct_44444444444444444444','grok',45,1)`,
		`INSERT INTO account_models (account_ref, model_id, upstream_available, manual_policy) VALUES
			('acct_c016fd7eee0f64163068','gpt-6.2-sol',1,'inherit'),
			('acct_c016fd7eee0f64163068','gpt-hidden',0,'force_enable'),
			('acct_c016fd7eee0f64163068','gpt-old',0,'inherit'),
			('acct_c016fd7eee0f64163068','gpt-off',1,'force_disable'),
			('acct_11111111111111111111','gpt-6.2-sol',1,'inherit'),
			('acct_11111111111111111111','codex-only',1,'force_enable'),
			('acct_22222222222222222222','claude-sonnet',1,'inherit'),
			('acct_33333333333333333333','disabled-model',1,'inherit'),
			('acct_44444444444444444444','grok-4',1,'inherit')`,
		`INSERT INTO model_alias (id, alias, target, provider, enabled, position) VALUES
			('a1','fast','gpt-6.2-sol','codex',1,1),
			('a2','bad-scope','claude-x','unknown-id',1,2),
			('a3','disabled-alias','zzz','all',0,3),
			('a4','','nameless','all',1,0)`,
	)
}

func TestModelAliasesAndSnapshotFromDB(t *testing.T) {
	home := seedModelsCompletionDB(t)
	aliases := readModelAliases(home)
	if len(aliases) != 4 {
		t.Fatalf("别名行数=%d %+v", len(aliases), aliases)
	}
	byAlias := make(map[string]modelAliasRow, len(aliases))
	for _, alias := range aliases {
		byAlias[alias.Alias] = alias
	}
	if byAlias["bad-scope"].Provider != "all" {
		t.Fatalf("未知作用域应归一到 all: %+v", byAlias["bad-scope"])
	}
	if !byAlias["fast"].Enabled || byAlias["disabled-alias"].Enabled {
		t.Fatalf("enabled 解析不正确: %+v", aliases)
	}

	snapshot := readModelSnapshot(home)
	if snapshot == nil {
		t.Fatal("snapshot 不应为空")
	}
	if got := snapshot.byProvider["codex"]; len(got) != 3 {
		t.Fatalf("codex 模型=%v", got)
	}
	if _, ok := snapshot.byProvider["claude"]; !ok {
		t.Fatalf("缺少 claude 模型: %+v", snapshot.byProvider)
	}
	if _, ok := snapshot.byProvider["claude"]; !ok || len(snapshot.byProvider["claude"]) != 1 {
		t.Fatalf("claude 模型=%v", snapshot.byProvider["claude"])
	}
	for _, model := range snapshot.byProvider["codex"] {
		if model == "gpt-old" || model == "gpt-off" || model == "disabled-model" {
			t.Fatalf("无效模型不应进入快照: %v", snapshot.byProvider["codex"])
		}
	}
	if len(snapshot.byAccount["acct_c016fd7eee0f64163068"]) != 2 {
		t.Fatalf("账号模型=%v", snapshot.byAccount["acct_c016fd7eee0f64163068"])
	}

	rows := readAccountModelRows(home, "codex")
	if len(rows) != 5 {
		t.Fatalf("codex 行数=%d %+v", len(rows), rows)
	}
	if got := readAccountModelRows(home, ""); got != nil {
		t.Fatalf("空 provider 应返回 nil: %v", got)
	}
	ids := readAccountModelIDs(home)
	joined := strings.Join(ids, ",")
	for _, wanted := range []string{"gpt-6.2-sol", "codex-only", "claude-sonnet", "gpt-hidden"} {
		if !strings.Contains(joined, wanted) {
			t.Fatalf("模型目录缺少 %q: %s", wanted, joined)
		}
	}
	if strings.Contains(joined, "disabled-model") || strings.Contains(joined, "gpt-old") {
		t.Fatalf("无效模型不应出现: %s", joined)
	}
	if got := readModelAliases(filepath.Join(t.TempDir(), "empty")); len(got) != 0 {
		t.Fatalf("缺库应返回空: %+v", got)
	}
}

func TestListModelCandidatesLayersAndFilters(t *testing.T) {
	home := seedModelsCompletionDB(t)
	if got := listModelCandidates("", modelRequest{}); got != nil {
		t.Fatalf("空 aiHome 应返回 nil: %+v", got)
	}
	accountModels := listModelCandidates(home, modelRequest{
		Provider: "codex", AccountRef: "acct_c016fd7eee0f64163068", Mode: "model",
	})
	if len(accountModels) == 0 || accountModels[0].Group != modelGroupAccount || accountModels[0].Value != "gpt-6.2-sol" {
		t.Fatalf("账号模型应排最前: %+v", accountModels)
	}
	var hasHidden, hasOld bool
	for _, choice := range accountModels {
		switch choice.Value {
		case "gpt-hidden":
			hasHidden = true
		case "gpt-old":
			hasOld = true
		}
	}
	if !hasHidden || hasOld {
		t.Fatalf("force_enable/无效模型过滤错误: %+v", accountModels)
	}

	queried := listModelCandidates(home, modelRequest{Provider: "codex", Current: "only", Mode: "model"})
	foundOnly := false
	for _, choice := range queried {
		if choice.Value == "codex-only" {
			foundOnly = true
		}
	}
	if !foundOnly {
		t.Fatalf("前缀查询应命中池尾模型: %+v", queried)
	}

	aliasCandidates := listModelCandidates(home, modelRequest{Provider: "codex", Mode: "alias"})
	values := make([]string, 0, len(aliasCandidates))
	for _, choice := range aliasCandidates {
		values = append(values, choice.Value)
	}
	aliasJoined := strings.Join(values, ",")
	for _, wanted := range []string{"fast", "bad-scope", "gpt-6.2-sol", "claude-x", "nameless"} {
		if !strings.Contains(aliasJoined, wanted) {
			t.Fatalf("别名候选缺少 %q: %s", wanted, aliasJoined)
		}
	}
	if strings.Contains(aliasJoined, "disabled-alias") || strings.Contains(aliasJoined, "zzz") {
		t.Fatalf("禁用别名不应出现: %s", aliasJoined)
	}
	scoped := listModelCandidates(home, modelRequest{Provider: "codex", Mode: "alias", Current: "codex."})
	scopedJoined := strings.Join(modelChoiceValues(scoped), ",")
	if !strings.Contains(scopedJoined, "codex.gpt-6.2-sol") || !strings.Contains(scopedJoined, "codex.41.gpt-6.2-sol") {
		t.Fatalf("命名空间别名候选不完整: %s", scopedJoined)
	}

	// claude 的协议标注路径应运行且不产生空值。
	claudeModels := listModelCandidates(home, modelRequest{Provider: "claude", Mode: "model"})
	for _, choice := range claudeModels {
		if strings.TrimSpace(choice.Value) == "" {
			t.Fatalf("候选值不应为空: %+v", claudeModels)
		}
	}
}

func TestModelProtocolHelpers(t *testing.T) {
	if got := cliClientProtocol(""); got != "" {
		t.Fatalf("空 provider 协议应为空: %q", got)
	}
	if got := cliClientProtocol("unknown-provider"); got != "" {
		t.Fatalf("未知 provider 协议应为空: %q", got)
	}
	for _, provider := range []string{"codex", "claude", "codebuddy", "opencode"} {
		if got := cliClientProtocol(provider); got == "" {
			t.Fatalf("%s 应声明客户端协议", provider)
		}
	}
	if !isResponsesNativeProvider("codex") {
		t.Fatal("codex 应为 Responses 原生")
	}
	for _, provider := range []string{"", "claude", "agy", "unknown"} {
		if isResponsesNativeProvider(provider) {
			t.Fatalf("%s 不应判为 Responses 原生", provider)
		}
	}
	snapshot := loadProviderSnapshot()
	codexDef, found := snapshot.byID["codex"]
	if !found {
		t.Fatal("缺少 codex 合同")
	}
	if !containsEntry([]string{" gateway.openai.chat_completions "}, "gateway.openai.chat_completions") {
		t.Fatal("containsEntry 应忽略首尾空白")
	}
	if containsEntry(nil, "gateway.x") {
		t.Fatal("空 entries 不应命中")
	}
	opencodeDef, ok := snapshot.byID["opencode"]
	if !ok {
		t.Fatal("缺少 opencode 合同")
	}
	if !declaresEntry(opencodeDef, openAIChatCompletionsProtocol) {
		t.Fatal("opencode 合同应显式声明 chat_completions 入口")
	}
	if declaresEntry(codexDef, openAIChatCompletionsProtocol) {
		t.Fatal("codex 合同未点名 chat_completions 入口")
	}
	if declaresEntry(providers.Definition{}, openAIChatCompletionsProtocol) {
		t.Fatal("空合同不应声明入口")
	}
	if anyProviderHasChannel(snapshot, map[string]bool{"unknown-provider": true}, openAIChatCompletionsProtocol) != true {
		t.Fatal("未知 Provider 缺少合同依据时应保守视为可用")
	}
	if !anyProviderHasChannel(snapshot, map[string]bool{"opencode": true}, openAIChatCompletionsProtocol) {
		t.Fatal("opencode 在 chat_completions 上应有通道")
	}
	if anyProviderHasChannel(snapshot, map[string]bool{"opencode": true}, "bogus.protocol") {
		t.Fatal("opencode 不应在未知协议上有通道")
	}
	if modelMatchesQuery("abc", "") != true || !modelMatchesQuery("GPT-6.2-SOL", "gpt-6") || !modelMatchesQuery("x-gpt-6", "gpt") || modelMatchesQuery("abc", "zzz") {
		t.Fatal("modelMatchesQuery 判定不正确")
	}
	if got := aliasChoice(modelAliasRow{Alias: "x"}); got.Description != "别名 → ?" {
		t.Fatalf("空 target 别名说明=%+v", got)
	}
	if got := plainModelChoices([]string{" a ", "", "b"}, modelGroupPool); len(got) != 2 || got[0].Value != "a" || got[0].Group != modelGroupPool {
		t.Fatalf("plainModelChoices=%+v", got)
	}
	if got := accountScopedModelChoices("home", "codex", ""); got != nil {
		t.Fatalf("空 accountRef 应返回 nil: %+v", got)
	}
	siblings := providerSiblingModelChoices([]accountModelRow{
		{AccountRef: "a", ModelID: "m1"},
		{AccountRef: "a", ModelID: "m2"},
		{AccountRef: "b", ModelID: "m1"},
		{AccountRef: "b", ModelID: "m3"},
	}, "a")
	if len(siblings) != 2 || siblings[0].Value != "m1" || siblings[1].Value != "m3" {
		t.Fatalf("providerSiblingModelChoices=%+v", siblings)
	}
	for current, want := range map[string]bool{"": false, "codex": true, "x.": true, "zzz": false} {
		if got := wantsScopedAliasTargets(current); got != want {
			t.Fatalf("wantsScopedAliasTargets(%q)=%v", current, got)
		}
	}
	if got := buildScopedAliasCandidates(nil, nil); got != nil {
		t.Fatalf("nil snapshot=%+v", got)
	}
	if got := buildScopedAliasCandidates(&modelSnapshot{}, nil); got != nil {
		t.Fatalf("nil byProvider=%+v", got)
	}
	built := buildScopedAliasCandidates(
		&modelSnapshot{byProvider: map[string][]string{"codex": {" m1 ", ""}}, byAccount: map[string][]string{"acct_x": {"a1"}}},
		[]accountRow{
			{Provider: "codex", CLIAccountID: "9", AccountRef: "acct_x"},
			{Provider: "codex", CLIAccountID: "10", AccountRef: "acct_fallback"},
			{Provider: "codex", CLIAccountID: "", AccountRef: "acct_skip"},
		},
	)
	joined := strings.Join(modelChoiceValues(built), ",")
	for _, wanted := range []string{"codex.m1", "codex.9.a1", "codex.10.m1"} {
		if !strings.Contains(joined, wanted) {
			t.Fatalf("buildScopedAliasCandidates 缺少 %q: %s", wanted, joined)
		}
	}
	if got := listScopedAliasCandidates(""); len(got) != 0 {
		t.Fatalf("空 home 不应有候选: %+v", got)
	}
	home := seedModelsCompletionDB(t)
	if got := listScopedAliasCandidates(home); len(got) == 0 {
		t.Fatal("数据库应生成命名空间别名候选")
	}
}

func TestModelsWithoutProtocolChannel(t *testing.T) {
	home := seedModelsCompletionDB(t)
	blocked := modelsWithoutProtocolChannel(home, "anthropic.messages")
	if blocked == nil {
		t.Fatal("返回值不应为 nil")
	}
	if !blocked["grok-4"] {
		t.Fatalf("grok 模型在 anthropic 入口应被标注不可用: %+v", blocked)
	}
	for _, model := range []string{"gpt-6.2-sol", "claude-sonnet"} {
		if blocked[model] {
			t.Fatalf("%s 的 owner 在该协议有通道，不应被标注: %+v", model, blocked)
		}
	}
	empty := modelsWithoutProtocolChannel(t.TempDir(), "anthropic.messages")
	if len(empty) != 0 {
		t.Fatalf("无数据应返回空集合: %+v", empty)
	}
}

func TestAccountAndLocalCatalogCandidates(t *testing.T) {
	home := seedModelsCompletionDB(t)
	accounts := listCLIAccounts(home, "codex")
	if len(accounts) != 3 {
		t.Fatalf("listCLIAccounts=%+v", accounts)
	}
	if got := listCLIAccounts(home, ""); got != nil {
		t.Fatalf("空 provider 应返回 nil: %+v", got)
	}
	if raw := listRawCLIAccounts(home); len(raw) != 5 {
		t.Fatalf("listRawCLIAccounts=%+v", raw)
	}

	pluginState := `{"installed":[{"pluginId":"p1","version":"1.2.0","manifest":{"contributes":[{"id":"c1","capability":"net"},{"id":"","capability":"x"},{"id":"c1","capability":"dup"}]}},{"pluginId":"p2","version":""}],"instances":[{"instanceId":"i1","pluginId":"p1","version":"1.2.0","enabled":true},{"instanceId":"i2","pluginId":"p2","enabled":false},{"instanceId":"","pluginId":"p1"}]}`
	database, err := sql.Open("sqlite", filepath.Join(home, "aih.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(`INSERT INTO app_kv (key, value) VALUES (?, ?)`, "plugins.control.v1", pluginState); err != nil {
		_ = database.Close()
		t.Fatal(err)
	}
	_ = database.Close()

	state := readAIHPluginControlState(home)
	if len(state.Installed) != 2 || len(state.Instances) != 3 {
		t.Fatalf("plugin state=%+v", state)
	}
	ids := listAIHPluginIDs(home)
	if len(ids) != 2 || ids[0].Value != "p1" || !strings.Contains(ids[0].Description, "v1.2.0") {
		t.Fatalf("listAIHPluginIDs=%+v", ids)
	}
	if !strings.Contains(ids[1].Description, "installed") {
		t.Fatalf("无启用实例应标记 installed: %+v", ids[1])
	}
	instances := listAIHPluginInstances(home)
	if len(instances) != 2 || instances[0].Value != "i1" || instances[1].Value != "i2" {
		t.Fatalf("listAIHPluginInstances=%+v", instances)
	}
	contributions := listAIHPluginContributions(home)
	if len(contributions) != 1 || contributions[0].Value != "c1" || !strings.Contains(contributions[0].Description, "net") {
		t.Fatalf("listAIHPluginContributions=%+v", contributions)
	}

	correctionsDir := filepath.Join(home, "run", "shell")
	if err := writeTestFile(correctionsDir, "corrections.json", `{"version":1,"entries":{"gt":{"argv":["git","status"]},"":{"argv":["x"]},"empty":{"argv":[]}}}`); err != nil {
		t.Fatal(err)
	}
	corrections := listLearnedCorrections(home)
	if len(corrections) != 1 || corrections[0].Value != "gt" || corrections[0].Description != "git status" {
		t.Fatalf("listLearnedCorrections=%+v", corrections)
	}

	if signals := listFailureSignals(t.TempDir()); len(signals) == 0 {
		t.Fatal("内置失败语义规则不应为空")
	}
	if kinds := listFailurePolicyKinds(t.TempDir()); len(kinds) == 0 {
		t.Fatal("内置失败策略分类不应为空")
	}
	if notes := DocumentationGroupNotes(); notes["Provider · codex"] == "" {
		t.Fatalf("Provider 分组解读缺失: %+v", notes)
	}
}
