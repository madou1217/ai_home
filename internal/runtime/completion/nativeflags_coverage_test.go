package completion

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNativeFlagCachePathsAndSanitizers(t *testing.T) {
	home := t.TempDir()
	if got := nativeFlagCacheFile(home, "Codex-Family!"); !strings.HasSuffix(got, filepath.Join("run", "cache", "complete", "native-flags-codex-family_.json")) {
		t.Fatalf("cache file=%q", got)
	}
	if got := nativeFlagCacheFile("", "codex"); got != "" {
		t.Fatalf("空 home 应返回空路径: %q", got)
	}
	if got := nativeFlagCacheFile(home, "!!!"); !strings.HasSuffix(got, "native-flags-___.json") {
		t.Fatalf("特殊字符应替换为下划线: %q", got)
	}
	if got := sanitizeCacheToken("  Codex/CN  "); got != "codex_cn" {
		t.Fatalf("sanitizeCacheToken=%q", got)
	}
	if got := pendingNativeFlagFile(""); got != "" {
		t.Fatalf("空 cacheFile 应返回空: %q", got)
	}
	if got := pendingNativeFlagFile("/x/a.json"); got != "/x/a.json.pending" {
		t.Fatalf("pending file=%q", got)
	}
	for _, provider := range []string{"codebuddy", "codebuddycn", "workbuddy", "workbuddycn"} {
		if got := nativeFlagBinaryName(provider); got != "codebuddy" {
			t.Fatalf("%s 二进制名=%q", provider, got)
		}
	}
	if nativeFlagBinaryName("") != "" || nativeFlagBinaryName("unknown-provider") != "" {
		t.Fatal("空或未知 Provider 应返回空二进制名")
	}
	if got := nativeFlagBinaryName("codex"); got == "" {
		t.Fatal("codex 应声明二进制名")
	}
}

func TestNativeFlagCacheReadWriteAndTTL(t *testing.T) {
	file := filepath.Join(t.TempDir(), "cache.json")
	now := time.Unix(1_700_000_000_000, 0)
	entries := []nativeFlagEntry{{Value: "--model", Description: "模型", Values: []string{"a", "b"}}}
	writeNativeFlagCache(file, nativeFlagCache{
		Binary:            "/bin/demo",
		BinarySize:        10,
		BinaryModUnixNano: 20,
		RefreshedAt:       now.UnixMilli(),
		Flags:             entries,
	})
	got, ok := readNativeFlagCache(file, "/bin/demo", 10, 20, now.Add(time.Hour))
	if !ok || len(got) != 1 || got[0].Value != "--model" || len(got[0].Values) != 2 {
		t.Fatalf("缓存读取失败: ok=%v entries=%+v", ok, got)
	}
	if _, ok := readNativeFlagCache(file, "/bin/demo", 10, 20, now.Add(25*time.Hour)); ok {
		t.Fatal("超过 TTL 应失效")
	}
	if _, ok := readNativeFlagCache(file, "/bin/other", 10, 20, now); ok {
		t.Fatal("二进制不同应失效")
	}
	if _, ok := readNativeFlagCache(file, "/bin/demo", 11, 20, now); ok {
		t.Fatal("大小不同应失效")
	}
	if _, ok := readNativeFlagCache(file, "/bin/demo", 10, 21, now); ok {
		t.Fatal("mtime 不同应失效")
	}
	if _, ok := readNativeFlagCache("", "/bin/demo", 10, 20, now); ok {
		t.Fatal("空文件路径应返回不可用")
	}
	if _, ok := readNativeFlagCache(file, "", 10, 20, now); ok {
		t.Fatal("空二进制路径应返回不可用")
	}
	if _, ok := readNativeFlagCache(filepath.Join(t.TempDir(), "missing.json"), "/bin/demo", 10, 20, now); ok {
		t.Fatal("缺失文件应返回不可用")
	}
	bad := filepath.Join(t.TempDir(), "bad.json")
	if err := os.WriteFile(bad, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := readNativeFlagCache(bad, "/bin/demo", 10, 20, now); ok {
		t.Fatal("损坏 JSON 应返回不可用")
	}
	writeNativeFlagCache("", nativeFlagCache{})
}

func TestParseNativeFlagChoicesAndHelp(t *testing.T) {
	cases := map[string][]string{
		`Output format (choices: json, text, "stream-json")`: {"json", "text", "stream-json"},
		"choices: 'a' | `b` | A":                             {"a", "b", "A"},
		"choices: a b, c":                                    {"c"},
		"no choices here":                                    nil,
		"choices: bad value, good-value, good-value":         {"good-value"},
	}
	for input, want := range cases {
		got := parseNativeFlagChoices(input)
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Fatalf("parseNativeFlagChoices(%q)=%v want %v", input, got, want)
		}
	}
	if got := parseNativeFlagChoices("choices: " + strings.Repeat("a,", 40)); len(got) > 16 {
		t.Fatalf("枚举取值应封顶 16: %d", len(got))
	}
	if got := trimChoiceQuotes(" `\"'value'\"` "); got != "value" {
		t.Fatalf("trimChoiceQuotes=%q", got)
	}
	if got := trimChoiceQuotes(""); got != "" {
		t.Fatalf("空值应保持空: %q", got)
	}

	help := "\x1b[1mUsage: demo [options]\x1b[0m\n" +
		"  --model <name>     Model to use (choices: a, b)\n" +
		"                     continued description\n" +
		"  -p, --print       Print mode\n" +
		"  --model           duplicate should be ignored\n" +
		"not a flag line\n" +
		"\n" +
		"  --after-blank  still parsed\n"
	entries := parseNativeHelpFlags(help)
	if len(entries) != 3 {
		t.Fatalf("help 解析条目数=%d entries=%+v", len(entries), entries)
	}
	if entries[0].Value != "--model" || !strings.Contains(entries[0].Description, "continued description") {
		t.Fatalf("续行拼接失败: %+v", entries[0])
	}
	if len(entries[0].Values) != 2 || entries[0].Values[0] != "a" {
		t.Fatalf("choices 未解析: %+v", entries[0])
	}
	if entries[1].Value != "--print" {
		t.Fatalf("长旗标解析失败: %+v", entries)
	}
	if entries[2].Value != "--after-blank" {
		t.Fatalf("空行后的旗标应继续解析: %+v", entries[2])
	}

	filtered := filterNativeFlags(entries, "--m")
	if len(filtered) != 1 || filtered[0].Value != "--model" {
		t.Fatalf("filterNativeFlags=%+v", filtered)
	}
	if got := filterNativeFlags(entries, "abc"); len(got) != 0 {
		t.Fatalf("非旗标词应返回空: %+v", got)
	}
	if got := filterNativeFlags(nil, "--x"); len(got) != 0 {
		t.Fatalf("空输入应返回空: %+v", got)
	}
}

func TestNativeFlagRefreshAndListWithCache(t *testing.T) {
	if binary, _, _ := resolveNativeFlagBinary("unknown-provider"); binary != "" {
		t.Fatal("未知 Provider 不应解析出二进制")
	}
	binDir := t.TempDir()
	script := filepath.Join(binDir, "claude")
	content := "#!/bin/sh\ncat <<'EOF'\n  --model <model>  Model (choices: sonnet, opus)\n  --resume <id>    Resume session\nEOF\n"
	if err := os.WriteFile(script, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("AIH_CLAUDE_BINARY", script)
	home := t.TempDir()
	now := time.Unix(1_700_000_000, 0)
	env := Environment{
		Getenv: func(name string) string {
			if name == "AIH_HOME_DIR" {
				return home
			}
			return ""
		},
		Now: func() time.Time { return now },
	}
	refreshNativeFlags("claude", env)
	if _, err := os.Stat(pendingNativeFlagFile(nativeFlagCacheFile(home, "claude"))); !os.IsNotExist(err) {
		t.Fatalf("pending 文件应在刷新后清理: %v", err)
	}
	binary, size, mod := resolveNativeFlagBinary("claude")
	rawCache, rawErr := os.ReadFile(nativeFlagCacheFile(home, "claude"))
	if flags := listNativeFlags(env, "claude"); len(flags) != 2 || flags[0].Value != "--model" {
		t.Fatalf("listNativeFlags=%+v binary=%q size=%d mod=%d cache=%s err=%v resolved=%q", flags, binary, size, mod, rawCache, rawErr, func() string { p, _ := filepath.Abs(script); return p }())
	}
	if values := listNativeFlagValues(env, "claude", "--model"); len(values) != 2 || values[0] != "sonnet" {
		t.Fatalf("listNativeFlagValues=%v", values)
	}
	if values := listNativeFlagValues(env, "claude", "--missing"); len(values) != 0 {
		t.Fatalf("未知旗标应返回空: %v", values)
	}
	// 未知 Provider 的刷新直接短路。
	refreshNativeFlags("unknown-provider", env)
}

func TestAddNativeDynamicValues(t *testing.T) {
	context := resolverForTest()
	target := newCollector("")
	addNativeDynamicValues(target, context, "codex", "--model", []string{"codex"}, "")
	assertCandidate(t, target.items, "gpt-6.2-sol")
	unknownTarget := newCollector("")
	addNativeDynamicValues(unknownTarget, context, "codex", "--unknown", nil, "")
	if len(unknownTarget.items) != 0 {
		t.Fatalf("未知旗标不应补全: %+v", unknownTarget.items)
	}

	sessionContext := resolverForTest()
	sessionContext.sessionLister = func(provider, accountRef, current string) []sessionChoice {
		return []sessionChoice{{ID: "sess-1", Title: "", UpdatedAt: "1700000000000"}}
	}
	resumeTarget := newCollector("")
	addNativeDynamicValues(resumeTarget, sessionContext, "codex", "--resume", []string{"codex"}, "")
	assertCandidate(t, resumeTarget.items, "sess-1")
	if len(resumeTarget.items) != 1 || !strings.Contains(resumeTarget.items[0].Description, "(无标题)") {
		t.Fatalf("空标题会话说明=%+v", resumeTarget.items)
	}
	noLister := &resolverContext{}
	empty := newCollector("")
	addNativeDynamicValues(empty, noLister, "codex", "--model", nil, "")
	addNativeDynamicValues(empty, noLister, "codex", "--resume", nil, "")
	if len(empty.items) != 0 {
		t.Fatalf("缺少 lister 应无候选: %+v", empty.items)
	}
}
