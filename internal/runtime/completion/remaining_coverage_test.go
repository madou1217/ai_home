package completion

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/madou1217/ai_home/core/harnesses"
)

func TestSessionsUncachedClaudeListingAndResume(t *testing.T) {
	hostHome := t.TempDir()
	aiHome := filepath.Join(hostHome, ".ai_home")
	workDir := filepath.Join(hostHome, "alpha")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	projectDir := filepath.Join(hostHome, ".claude", "projects", "-work-alpha")
	if err := writeTestFile(projectDir, "s1.jsonl",
		fmt.Sprintf(`{"type":"user","cwd":%q,"message":{"content":"First session"}}`, workDir)+"\n"+
			`{"type":"assistant","message":{"content":"Done"}}`+"\n"); err != nil {
		t.Fatal(err)
	}
	if err := writeTestFile(projectDir, "s2.jsonl",
		fmt.Sprintf(`{"type":"user","cwd":%q,"message":{"content":"Second session"}}`, workDir)+"\n"); err != nil {
		t.Fatal(err)
	}
	accountRef := "acct_c016fd7eee0f64163068"
	if err := writeTestFile(filepath.Join(aiHome, "run", "persistent-sessions"), "live.json",
		fmt.Sprintf(`{"provider":"claude","accountRef":%q,"runtimeScope":%q,"socket":"tmux-1","session":"live-s","nativeSessionId":"s1"}`, accountRef, accountRef)); err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1700000000, 0)
	env := Environment{
		Getenv:      func(string) string { return "" },
		UserHomeDir: func() (string, error) { return hostHome, nil },
		Now:         func() time.Time { return now },
	}
	sessions := listProviderSessions(env, aiHome, hostHome, "claude", accountRef, "", 10)
	if len(sessions) < 1 {
		t.Fatalf("应扫描到 claude 会话: %+v", sessions)
	}
	foundLive := false
	for _, session := range sessions {
		if session.ID == "s1" && session.Live && session.Title == "First session" {
			foundLive = true
		}
	}
	if !foundLive {
		t.Fatalf("s1 应标记 Live 且带标题: %+v", sessions)
	}
	if got := listProviderSessions(env, aiHome, hostHome, "claude", accountRef, "First", 10); len(got) != 1 {
		t.Fatalf("缓存过滤=%+v", got)
	}
	if got := listProviderSessions(env, aiHome, hostHome, "claude", "", "", 10); len(got) < 1 {
		t.Fatalf("无 accountRef 扫描=%+v", got)
	}

	// 跨 Provider 的恢复会话列表（无缓存）：claude + workbuddy。
	resumeHome := t.TempDir()
	resumeAI := filepath.Join(resumeHome, ".ai_home")
	resumeWork := filepath.Join(resumeHome, "beta")
	if err := os.MkdirAll(resumeWork, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := writeTestFile(filepath.Join(resumeHome, ".claude", "projects", "-beta"), "c1.jsonl",
		fmt.Sprintf(`{"type":"user","cwd":%q,"message":{"content":"Claude resume"}}`, resumeWork)+"\n"); err != nil {
		t.Fatal(err)
	}
	if err := writeTestFile(filepath.Join(resumeHome, ".workbuddy", "projects", "projwb"), "wb1.jsonl",
		`{"type":"session_meta","cwd":"/tmp/wb"}`+"\n"+
			`{"type":"message","role":"user","content":"WB go","timestamp":8000}`+"\n"+`{"type":"message","role":"assistant","content":"WB ok","timestamp":9000}`+"\n"); err != nil {
		t.Fatal(err)
	}
	resumeEnv := Environment{
		Getenv:      func(string) string { return "" },
		UserHomeDir: func() (string, error) { return resumeHome, nil },
		Now:         func() time.Time { return now },
	}
	resumed := listResumeSessions(resumeEnv, resumeAI, resumeHome, "")
	ids := make([]string, 0, len(resumed))
	for _, item := range resumed {
		ids = append(ids, item.ID)
	}
	joined := strings.Join(ids, ",")
	if !strings.Contains(joined, "c1") || !strings.Contains(joined, "wb1") {
		t.Fatalf("listResumeSessions 未覆盖 claude/workbuddy: %s %+v", joined, resumed)
	}
	if records := readSessionCache(resumeAI, "resume__all", now); len(records) == 0 {
		t.Fatal("listResumeSessions 应写缓存")
	}
	// 过滤查询应复用结果。
	if filtered := listResumeSessions(resumeEnv, resumeAI, resumeHome, "WB"); len(filtered) == 0 {
		t.Fatalf("resume 过滤结果为空: %+v", filtered)
	}
}

func TestResolveNormalizationAndModelTargets(t *testing.T) {
	normalized := normalizePriorValues([]string{"codex", "--model=x", "--provider=y", "z", "--foo=bar"})
	wantNormalized := []string{"codex", "--model", "x", "--provider", "y", "z", "--foo=bar"}
	if strings.Join(normalized, "|") != strings.Join(wantNormalized, "|") {
		t.Fatalf("normalizePriorValues=%v", normalized)
	}
	separateEquals := normalizePriorValues([]string{"codex", "--model", "=", "x", "rest"})
	if strings.Join(separateEquals, "|") != "codex|--model|x|rest" {
		t.Fatalf("分离 = 归一化=%v", separateEquals)
	}
	trailingEquals := normalizePriorValues([]string{"codex", "--model", "="})
	if strings.Join(trailingEquals, "|") != "codex|--model" {
		t.Fatalf("末尾孤立 = 处理=%v", trailingEquals)
	}
	passthrough := normalizePriorValues([]string{"codex", "--", "--model=x", "="})
	if len(passthrough) != 4 || passthrough[1] != "--" || passthrough[2] != "--model=x" {
		t.Fatalf("-- 之后不应归一化: %v", passthrough)
	}
	caseMap := map[string][]string{
		"codex pool":                            {"", ""},
		"codex relay claude:41":                 {"claude", "41"},
		"codex relay claude 41":                 {"claude", "41"},
		"codex relay claude":                    {"claude", ""},
		"codex relay acct_0123456789abcdef0123": {"", "acct_0123456789abcdef0123"},
		"codex relay 41":                        {"", "41"},
		"codex relay weird":                     {"codex", "weird"},
		"codex relay":                           {"", ""},
		"--provider claude --account acct_c016fd7eee0f64163068": {"claude", "acct_c016fd7eee0f64163068"},
		"--provider claude --account 41":                        {"claude", "41"},
		"codex 41":                                              {"codex", "41"},
		"unknown-provider --account 41":                         {"", ""},
		"--provider unknown-provider":                           {"", ""},
		"unknown-provider codex":                                {"codex", ""},
	}
	for input, want := range caseMap {
		provider, token := resolveModelTarget(strings.Fields(input))
		if provider != want[0] || token != want[1] {
			t.Fatalf("resolveModelTarget(%q)=(%q,%q) want %v", input, provider, token, want)
		}
	}
	if got := resolveAccountRef(&resolverContext{}, "codex", "41"); got != "" {
		t.Fatalf("nil lister 应返回空: %q", got)
	}
	if got := resolveAccountRef(resolverForTest(), "codex", ""); got != "" {
		t.Fatalf("空 token 应返回空: %q", got)
	}
	if got := resolveAccountRef(resolverForTest(), "codex", "99"); got != "" {
		t.Fatalf("无匹配应返回空: %q", got)
	}
	if got := resolveAccountRef(resolverForTest(), "codex", "41"); got != "acct_c016fd7eee0f64163068" {
		t.Fatalf("按 CLI 编号匹配=%q", got)
	}
	if got := resolveAccountRef(resolverForTest(), "codex", "acct_c016fd7eee0f64163068"); got != "acct_c016fd7eee0f64163068" {
		t.Fatalf("按 accountRef 匹配=%q", got)
	}
}

func TestResolveCompletionInlineAndNativeBranches(t *testing.T) {
	context := resolverForTest()
	inlineModels := resolveCompletion([]string{"codex", "--model=gpt"}, context)
	assertCandidate(t, inlineModels, "--model=gpt-6.2-sol")
	if got := resolveCompletion([]string{"codex", "--foo=x"}, context); len(got) != 0 {
		t.Fatalf("非托管内联旗标应返回空: %+v", got)
	}

	enumFlag := ""
	boolFlag := ""
	for _, field := range serverConfigFields {
		if !field.Boolean && len(field.Values) > 0 && enumFlag == "" {
			enumFlag = field.Flag
		}
		if field.Boolean && boolFlag == "" {
			boolFlag = field.Flag
		}
	}
	if enumFlag == "" || boolFlag == "" {
		t.Fatal("缺少可测试的 server config 旗标")
	}
	enumValue := findServerConfigFieldValue(t, enumFlag)
	inlineEnum := resolveCompletion([]string{"server", "config", "set", enumFlag + "="}, context)
	assertCandidate(t, inlineEnum, enumFlag+"="+enumValue)
	if got := resolveCompletion([]string{"server", "config", "set", boolFlag + "="}, context); len(got) != 0 {
		t.Fatalf("开关内联旗标应返回空: %+v", got)
	}
	// 非内联 server config enum 取值。
	enumValues := resolveCompletion([]string{"server", "config", "set", enumFlag, ""}, context)
	assertCandidate(t, enumValues, enumValue)
	freeFlag := ""
	for _, field := range serverConfigFields {
		if !field.Boolean && len(field.Values) == 0 {
			freeFlag = field.Flag
			break
		}
	}
	if freeFlag != "" {
		if got := resolveCompletion([]string{"server", "config", "set", freeFlag, ""}, context); len(got) != 0 {
			t.Fatalf("自由取值旗标不应给枚举值: %+v", got)
		}
	}
	unknownFlagCandidates := resolveCompletion([]string{"server", "config", "set", "--not-a-flag", ""}, context)
	assertCandidate(t, unknownFlagCandidates, "--host")

	native := resolverForTest()
	native.nativeFlagLister = func(provider, current string) []nativeFlagEntry {
		return []nativeFlagEntry{{Value: "--model", Description: "M"}, {Value: "--provider", Description: "P"}}
	}
	native.nativeFlagValueLister = func(provider, flag string) []string {
		if flag == "--model" {
			return []string{"sonnet", "opus"}
		}
		return nil
	}
	nativeFlags := resolveCompletion([]string{"codex", "--", "--m"}, native)
	assertCandidate(t, nativeFlags, "--model")
	inlineNative := resolveCompletion([]string{"codex", "--", "--model=o"}, native)
	assertCandidate(t, inlineNative, "--model=opus")
	valueNative := resolveCompletion([]string{"codex", "--", "--model", "o"}, native)
	assertCandidate(t, valueNative, "opus")
	if noValueNative := resolveCompletion([]string{"codex", "--", "o"}, native); len(noValueNative) != 0 {
		t.Fatalf("-- 后无旗标时不应补取值: %+v", noValueNative)
	}
	if got := resolveCompletion([]string{"codex", "--", "zzz"}, native); len(got) != 0 {
		t.Fatalf("无匹配原生命令词应返回空: %+v", got)
	}
	// 非 Provider 头部的 -- 不进入原生分支。
	if got := resolveCompletion([]string{"echo", "--", "--m"}, native); len(got) != 0 {
		t.Fatalf("非 Provider 的 -- 应返回空: %+v", got)
	}
}

func findServerConfigFieldValue(t *testing.T, flag string) string {
	t.Helper()
	field, ok := findServerConfigField(flag)
	if !ok || len(field.Values) == 0 {
		t.Fatalf("旗标 %q 没有枚举值", flag)
	}
	return field.Values[0]
}

func TestResolveCompletionMoreBranches(t *testing.T) {
	context := resolverForTest()
	context.appLister = func() []namedChoice {
		return []namedChoice{{Value: "myapp", Description: "应用"}}
	}
	context.mcpLister = func(provider, accountToken string) []mcpChoice {
		return []mcpChoice{{Value: "mcp1", Description: "原生 MCP"}}
	}
	context.sessionLister = func(provider, accountRef, current string) []sessionChoice {
		return []sessionChoice{{ID: "sess-x", Title: "会话", UpdatedAt: "1700000000000", Live: true}}
	}
	context.modelLister = func(request modelRequest) []modelChoice {
		return []modelChoice{{Value: "gpt-6.2-sol", Description: "模型"}, {Value: "gpt-6.2-astra", Description: "备用"}}
	}
	context.accountLister = func(provider string) []accountRow {
		return []accountRow{
			{Provider: "codex", CLIAccountID: "41", AccountRef: "acct_c016fd7eee0f64163068"},
			{Provider: "claude", CLIAccountID: "42", AccountRef: "acct_22222222222222222222"},
			{Provider: "workbuddy", CLIAccountID: "43", AccountRef: "acct_33333333333333333333"},
		}
	}
	context.allAccountLister = func() []accountRow { return context.accountLister("all") }
	context.proxyLister = func() []proxyChoice { return []proxyChoice{{Value: "auto", Description: "自动"}} }

	assertCandidate(t, resolveCompletion([]string{"app", ""}, context), "myapp")
	hintItems := resolveCompletion([]string{"ls", "--server", "jp", "--account", ""}, context)
	foundHint := false
	for _, item := range hintItems {
		if item.Group == groupHint && strings.Contains(item.Value, "所选 Server") {
			foundHint = true
		}
	}
	if !foundHint {
		t.Fatalf("--server 后 --account 应给提示: %+v", hintItems)
	}
	allowed := false
	for _, item := range resolveCompletion([]string{"codex", "--account", ""}, context) {
		if item.Group != groupHint {
			allowed = true
		}
	}
	if !allowed {
		t.Fatal("非 server 上下文的 --account 应给账号候选")
	}
	if got := resolveCompletion([]string{"ls", "--server", "jp", ""}, context); len(got) == 0 {
		t.Fatalf("--server 值应给 profile/active: %+v", got)
	}

	harnessList := harnesses.List()
	if len(harnessList) == 0 {
		t.Fatal("harness 列表不应为空")
	}
	harnessCandidates := resolveCompletion([]string{harnessList[0].ID, "models", ""}, context)
	if len(harnessCandidates) == 0 {
		t.Fatalf("harness models 应有候选: %+v", harnessCandidates)
	}

	binDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(binDir, "mytool"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	if got := resolveCompletion([]string{"mytool", ""}, context); len(got) != 0 {
		t.Fatalf("外部命令位置参数应返回空: %+v", got)
	}
	proxyFlag := resolveCompletion([]string{"mytool", "--p"}, context)
	assertCandidate(t, proxyFlag, "--proxy")
	if got := resolveCompletion([]string{"mytool", "--proxy", "auto", "--m"}, context); len(got) != 0 {
		t.Fatalf("已含 --proxy 的后续旗标不应重复给 --proxy: %+v", got)
	}
	proxyValue := resolveCompletion([]string{"mytool", "--proxy", ""}, context)
	assertCandidate(t, proxyValue, "auto")
	if got := resolveCompletion([]string{"mytool", "--proxy", "http://"}, context); len(got) != 0 {
		t.Fatalf("已输入协议头不应再给代理候选: %+v", got)
	}
	if got := resolveCompletion([]string{"shell", "--shell", ""}, context); len(got) == 0 {
		t.Fatalf("--shell 候选为空: %+v", got)
	}
	if got := resolveCompletion([]string{"ls", "--provider", ""}, context); len(got) == 0 {
		t.Fatalf("--provider 候选为空: %+v", got)
	}
	if got := resolveCompletion([]string{"ls", "--scope", ""}, context); len(got) == 0 {
		t.Fatalf("--scope 候选为空: %+v", got)
	}
	mcpNames := resolveCompletion([]string{"codex", "--mcp", ""}, context)
	assertCandidate(t, mcpNames, "mcp1")
	effortPairs := resolveCompletion([]string{"effort-bindings", "--effort", "high:"}, context)
	if len(effortPairs) == 0 {
		t.Fatal("--effort 映射候选不应为空")
	}
	for _, candidate := range effortPairs {
		if !strings.HasPrefix(candidate.Value, "high:") {
			t.Fatalf("映射候选格式错误: %+v", effortPairs)
		}
	}
	if got := resolveCompletion([]string{"effort-bindings", "--effort", "zzz:"}, context); len(got) != 0 {
		t.Fatalf("非法源档位应返回空: %+v", got)
	}
	plainEfforts := resolveCompletion([]string{"opencode", "relay", "--effort", ""}, context)
	if len(plainEfforts) == 0 {
		t.Fatal("opencode relay --effort 应有档位候选")
	}
	codexEffort := resolveCompletion([]string{"codex", "--effort", ""}, context)
	assertNoCandidate(t, codexEffort, "xhigh")
	assertNoCandidate(t, codexEffort, "max")
	modelByProvider := resolveCompletion([]string{"--provider", "codex", "--account", ""}, context)
	assertCandidate(t, modelByProvider, "41")
	modelRelay := resolveCompletion([]string{"codex", "relay", "claude:41", "--model", ""}, context)
	assertCandidate(t, modelRelay, "gpt-6.2-sol")
	if got := resolveCompletion([]string{"codex", "relay", "claude:41", "--model", "astra"}, context); len(got) != 1 {
		t.Fatalf("模型前缀过滤=%+v", got)
	}
}

func TestResolveProviderCompletionBranches(t *testing.T) {
	context := resolverForTest()
	context.sessionLister = func(provider, accountRef, current string) []sessionChoice {
		return []sessionChoice{{ID: "sess-x", Title: "会话", UpdatedAt: "1700000000000"}}
	}
	context.modelLister = func(request modelRequest) []modelChoice {
		return []modelChoice{{Value: "gpt-6.2-sol", Description: "模型"}}
	}
	context.mcpLister = func(provider, accountToken string) []mcpChoice {
		return []mcpChoice{{Value: "mcp1", Description: "原生 MCP"}}
	}
	context.accountLister = func(provider string) []accountRow {
		return []accountRow{{Provider: provider, CLIAccountID: "41", AccountRef: "acct_c016fd7eee0f64163068"}}
	}
	context.allAccountLister = func() []accountRow { return context.accountLister("codex") }

	// 桌面端 Provider：动作、账号、重启旗标。
	desktopActions := resolveCompletion([]string{"workbuddy", ""}, context)
	assertCandidate(t, desktopActions, "ls")
	desktopFlags := resolveCompletion([]string{"workbuddy", "-"}, context)
	assertCandidate(t, desktopFlags, "--restart-client")
	desktopAccount := resolveCompletion([]string{"workbuddy", "41", ""}, context)
	assertCandidate(t, desktopAccount, "--restart-client")

	// 动作子命令层。
	auto := resolveCompletion([]string{"codex", "auto-switch", ""}, context)
	for _, value := range []string{"on", "off", "status", "--remaining"} {
		assertCandidate(t, auto, value)
	}
	autoSub := resolveCompletion([]string{"codex", "auto-switch", "on", ""}, context)
	assertCandidate(t, autoSub, "--remaining")
	sessionSub := resolveCompletion([]string{"codex", "session", ""}, context)
	assertCandidate(t, sessionSub, "open")
	assertCandidate(t, sessionSub, "close")

	// install/update 旗标。
	install := resolveCompletion([]string{"codex", "install", ""}, context)
	assertCandidate(t, install, "--proxy")

	// 账号位置动作与后续旗标。
	setDefault := resolveCompletion([]string{"codex", "set-default", ""}, context)
	assertCandidate(t, setDefault, "41")
	setDefaultFlags := resolveCompletion([]string{"codex", "set-default", "41", ""}, context)
	assertCandidate(t, setDefaultFlags, "--restart-client")
	unsetDefault := resolveCompletion([]string{"codex", "unset-default", ""}, context)
	assertCandidate(t, unsetDefault, "--restart-client")
	unsetDefault2 := resolveCompletion([]string{"codex", "unset-default", "41", ""}, context)
	assertCandidate(t, unsetDefault2, "--restart-client")

	// 会话位置动作、数字账号动作与 takeover。
	resume := resolveCompletion([]string{"codex", "resume", ""}, context)
	assertCandidate(t, resume, "sess-x")
	resumeAfterAccount := resolveCompletion([]string{"codex", "41", "resume", ""}, context)
	assertCandidate(t, resumeAfterAccount, "sess-x")
	numeric := resolveCompletion([]string{"codex", "41", ""}, context)
	assertCandidate(t, numeric, "resume")
	assertCandidate(t, numeric, "fork")
	numericFlags := resolveCompletion([]string{"codex", "41", "-"}, context)
	assertCandidate(t, numericFlags, "--model")
	takeover := resolveCompletion([]string{"codex", "takeover", ""}, context)
	assertCandidate(t, takeover, "sess-x")
	assertCandidate(t, takeover, "--force")

	// relay 固定账号 / 跨 Provider 账号 / 旗标 / 池。
	relayAccounts := resolveCompletion([]string{"codex", "relay", "claude", ""}, context)
	assertCandidate(t, relayAccounts, "41")
	relayFlags := resolveCompletion([]string{"codex", "relay", "41", "-"}, context)
	assertCandidate(t, relayFlags, "--model")
	relayPool := resolveCompletion([]string{"codex", "relay", ""}, context)
	assertCandidate(t, relayPool, "codex")
	assertCandidate(t, relayPool, "--model")
	poolFlags := resolveCompletion([]string{"codex", "pool", "41", "-"}, context)
	assertCandidate(t, poolFlags, "--model")
	unsupportedPool := resolveCompletion([]string{"agy", "pool", ""}, context)
	foundHint := false
	for _, item := range unsupportedPool {
		if item.Group == groupHint && strings.Contains(item.Value, "不支持 pool") {
			foundHint = true
		}
	}
	if !foundHint {
		t.Fatalf("不支持 pool 的 Provider 应给提示: %+v", unsupportedPool)
	}

	// agy session 深度位置只给旗标面。
	agySession := resolveCompletion([]string{"agy", "session", "foo", "bar", ""}, context)
	if len(agySession) == 0 {
		t.Fatalf("agy session 应给旗标候选: %+v", agySession)
	}
	// 未知动作仅给该动作旗标（可能为空）。
	_ = resolveCompletion([]string{"codex", "unknown-action", ""}, context)
	// 裸启动位在 - 时给会话旗标与逃生门。
	codexFlags := resolveCompletion([]string{"codex", "-"}, context)
	assertCandidate(t, codexFlags, "--")
	assertCandidate(t, codexFlags, "--model")
}

func TestCollectorTimestampHelpersAndEnvBranches(t *testing.T) {
	if got := formatSessionTime(""); got != "" {
		t.Fatalf("空时间=%q", got)
	}
	formatted := formatSessionTime("1700000000000")
	if len(formatted) != 16 || !strings.Contains(formatted, ":") || !strings.Contains(formatted, "-") {
		t.Fatalf("毫秒时间格式=%q", formatted)
	}
	seconds := formatSessionTime("1700000000")
	if len(seconds) != 16 || !strings.Contains(seconds, ":") {
		t.Fatalf("秒时间格式=%q", seconds)
	}
	if got := formatSessionTime("000000000"); got != "000000000" {
		t.Fatalf("小于 1e8 的纯数字应原样保留: %q", got)
	}
	if got := formatSessionTime("2026-01-02T03:04:05Z"); got != "2026-01-02T03:04" {
		t.Fatalf("长 ISO 截断=%q", got)
	}
	if got := formatSessionTime("2026-01-02 03:04"); got != "2026-01-02 03:04" {
		t.Fatalf("恰好 16 字符应原样=%q", got)
	}
	numericCases := map[string]bool{
		"123456789":         true,
		"1234567890123456":  true,
		"123456789.5":       true,
		"12345678":          false,
		"12345678901234567": false,
		"123456789.":        false,
		"123456789.1.2":     false,
		"12a456789":         false,
		".":                 false,
		"":                  false,
	}
	for value, want := range numericCases {
		if got := isNumericTimestamp(value); got != want {
			t.Fatalf("isNumericTimestamp(%q)=%v want %v", value, got, want)
		}
	}

	buf := &bytes.Buffer{}
	env := Environment{Stderr: buf}
	if env.stderr() != buf {
		t.Fatal("stderr 应返回注入输出")
	}
	if (Environment{}).stderr() == nil {
		t.Fatal("默认 stderr 不应为 nil")
	}
	fallback := Environment{UserHomeDir: func() (string, error) { return "", errors.New("no home") }}
	t.Setenv("HOME", "")
	if got := fallback.userHome(); got == "" {
		t.Fatal("userHome 应回落到系统用户目录")
	}
	// 无显式 HOME 的 hostHomeDir 仍应给出非空路径。
	plain := Environment{Getenv: func(string) string { return "" }, UserHomeDir: func() (string, error) { return "/tmp/demo-home", nil }}
	if got := plain.hostHomeDir(); got != "/tmp/demo-home" {
		t.Fatalf("hostHomeDir 用户目录回落=%q", got)
	}
}

func TestProxyFormatAndCacheFailureBranches(t *testing.T) {
	yes := true
	rows := []proxySnapshotCandidate{
		{ID: "n1", Available: true, LabelSelectable: &yes},
		{ID: "n2", Name: "n2", Source: "src", Available: true, LabelSelectable: &yes},
		{ID: "n3", Name: "RegionLabel", Available: true, LabelSelectable: &yes},
		{ID: "n4", Name: "bad label", Available: true, LabelSelectable: &yes},
		{ID: "n5", Name: "id:pinned", Available: true, LabelSelectable: &yes},
		{ID: "n6", Name: "node_x", Available: true, LabelSelectable: &yes},
		{ID: "n7", Name: "auto", Available: true, LabelSelectable: &yes},
		{ID: "n8", Name: "pool", Available: true, LabelSelectable: &yes},
		{ID: "n9", Name: "dup", Available: true, LabelSelectable: &yes},
		{ID: "n10", Name: "dup", Available: true, LabelSelectable: &yes},
		{ID: "n11", Name: "n12", Available: true, LabelSelectable: &yes},
		{ID: "n12", Name: "other", Available: true, LabelSelectable: &yes},
		{ID: "n13", Name: "hk", Available: true, LabelSelectable: &yes},
	}
	formatted := formatProxyCandidates(rows)
	values := proxyChoiceValues(formatted)
	joined := strings.Join(values, ",")
	if values[0] != "auto" {
		t.Fatalf("首项应为 auto: %v", values)
	}
	hasLabel := func(label string) bool {
		for _, value := range values {
			if value == label {
				return true
			}
		}
		return false
	}
	if !hasLabel("RegionLabel") || !hasLabel("other") {
		t.Fatalf("合法标签候选缺失: %v", values)
	}
	for _, skipped := range []string{"n2", "bad label", "id:pinned", "node_x", "pool", "n12", "hk", "dup"} {
		if hasLabel(skipped) {
			t.Fatalf("不应出现标签候选 %q: %v", skipped, values)
		}
	}
	if !strings.Contains(joined, "id:n3") && !strings.Contains(joined, "id:") {
		t.Fatalf("缺少 ID 选择器: %v", values)
	}
	// description 为空时回落到 ID。
	for _, choice := range formatted {
		if strings.HasPrefix(choice.Value, "id:") {
			continue
		}
	}
	noDesc := formatProxyCandidates([]proxySnapshotCandidate{{ID: "only-id", Available: true}})
	if len(noDesc) < 2 {
		t.Fatalf("rows 非空时应包含 auto: %+v", noDesc)
	}
	for _, choice := range noDesc {
		if strings.HasPrefix(choice.Value, "id:") && choice.Description != "only-id" {
			t.Fatalf("空描述应回落 ID: %+v", choice)
		}
	}

	tempFile := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(tempFile, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	writeProxySnapshotCache(filepath.Join(tempFile, "cache.json"), []proxySnapshotCandidate{{ID: "x", Available: true}}, time.Now())
	writeNativeFlagCache(filepath.Join(tempFile, "flags.json"), nativeFlagCache{})
	targetDir := filepath.Join(t.TempDir(), "target-dir")
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeNativeFlagCache(targetDir, nativeFlagCache{Binary: "/x"})

	// 近期 pending 文件存在时不重复触发刷新。
	home := t.TempDir()
	cacheFile := nativeFlagCacheFile(home, "claude")
	pending := pendingNativeFlagFile(cacheFile)
	if err := writeTestFile(filepath.Dir(pending), filepath.Base(pending), ""); err != nil {
		t.Fatal(err)
	}
	requestNativeFlagRefresh(home, "claude")
	if _, err := os.Stat(pending); err != nil {
		t.Fatalf("pending 应保留: %v", err)
	}

	// 二进制解析失败路径：显式指向不存在的二进制且 PATH 为空。
	emptyDir := t.TempDir()
	t.Setenv("PATH", emptyDir)
	t.Setenv("AIH_CLAUDE_BINARY", filepath.Join(emptyDir, "missing-claude"))
	if binary, size, mod := resolveNativeFlagBinary("claude"); binary != "" || size != 0 || mod != 0 {
		t.Fatalf("不存在的显式二进制应返回空: %q %d %d", binary, size, mod)
	}
}
