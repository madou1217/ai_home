package completion

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/remoteexecutionapi"
	"github.com/madou1217/ai_home/internal/remoteexecution"
)

func TestTypoHelpers(t *testing.T) {
	if damerauLevenshtein("ab", "ba") != 1 || damerauLevenshtein("", "abc") != 3 || damerauLevenshtein("abc", "") != 3 || damerauLevenshtein("same", "same") != 0 {
		t.Fatal("damerauLevenshtein 基础用例不正确")
	}
	if minimum(3, 1, 2) != 1 || minimum(5) != 5 {
		t.Fatal("minimum 不正确")
	}
	if !isAdjacentTransposition("ab", "ba") || !isAdjacentTransposition("abc", "acb") || isAdjacentTransposition("abc", "abd") || isAdjacentTransposition("ab", "ab") || isAdjacentTransposition("ab", "abc") {
		t.Fatal("isAdjacentTransposition 判定不正确")
	}
	if !isSubsequence("abc", "aXbXc") || isSubsequence("abc", "ab") || !isSubsequence("", "anything") {
		t.Fatal("isSubsequence 判定不正确")
	}
	if allowedDistance(3) != 1 || allowedDistance(4) != 2 {
		t.Fatal("allowedDistance 不正确")
	}
	cases := []struct {
		input, candidate string
		reason           string
		matched          bool
	}{
		{"", "codex", "", false},
		{"codex", "", "", false},
		{"codex", "codex", "", false},
		{"CODEX", "codex", "case", true},
		{"cod", "codex", "prefix", true},
		{"codxe", "codex", "transposition", true},
		{"codax", "codex", "typo", true},
		{"abcde", "aXbcYde", "abbrev", true},
		{"zzzz", "aaaa", "", false},
	}
	for _, item := range cases {
		_, reason, matched := scoreCandidate(item.input, item.candidate)
		if matched != item.matched || reason != item.reason {
			t.Fatalf("scoreCandidate(%q,%q)=(%q,%v) want (%q,%v)", item.input, item.candidate, reason, matched, item.reason, item.matched)
		}
	}

	ranked := rankSuggestions("codxe", []rankedCandidate{
		{Value: ""},
		{Value: "claude"},
		{Value: "codxe"},
		{Value: "codex", HistoryCount: 1},
		{Value: "codex", HistoryCount: 5},
	}, 5, nil, nil)
	if len(ranked) != 1 || ranked[0].Value != "codex" || ranked[0].Reason != "transposition" {
		t.Fatalf("rankSuggestions=%+v", ranked)
	}
	picked := rankSuggestions("codxe", []rankedCandidate{{Value: "codex"}, {Value: "codey"}}, 2, nil, []string{"codey"})
	if len(picked) != 1 && len(picked) != 2 {
		t.Fatalf("rankSuggestions 数量异常: %+v", picked)
	}
	learned := map[string][]string{"codxe": {"aih", "codex"}}
	withLearned := rankSuggestions("codxe", []rankedCandidate{{Value: "codex"}}, 1, learned, nil)
	if len(withLearned) != 1 || withLearned[0].Reason != "learned" || withLearned[0].Value != "aih codex" {
		t.Fatalf("已学习纠正应排最前: %+v", withLearned)
	}
	if got := rankSuggestions("codxe", nil, 0, nil, nil); len(got) != 0 {
		t.Fatalf("空候选应返回空: %+v", got)
	}

	dir := t.TempDir()
	for name, content := range map[string]string{"alpha": "x", ".hidden": "x", "x": "x", "beta": "x"} {
		path := filepath.Join(dir, name)
		if name == "beta" {
			if err := os.Symlink(filepath.Join(dir, "alpha"), path); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "subdir"), 0o755); err != nil {
		t.Fatal(err)
	}
	commands := listPathCommands(Environment{Getenv: func(name string) string {
		if name == "PATH" {
			return dir + string(os.PathListSeparator) + filepath.Join(dir, "missing")
		}
		return ""
	}})
	joined := strings.Join(commands, ",")
	if !strings.Contains(joined, "alpha") || !strings.Contains(joined, "beta") {
		t.Fatalf("listPathCommands=%v", commands)
	}
	for _, skipped := range []string{"x", ".hidden", "subdir"} {
		if strings.Contains(joined, skipped) {
			t.Fatalf("不应包含 %q: %v", skipped, commands)
		}
	}

	items := pushSuggestion(nil, nil, "typo", "")
	if len(items) != 0 {
		t.Fatalf("空 argv 不应生成建议: %+v", items)
	}
	items = pushSuggestion(items, []string{"git", "status"}, "typo", "")
	items = pushSuggestion(items, []string{"git", "status"}, "other", "")
	if len(items) != 1 || items[0].Value != "git status" {
		t.Fatalf("pushSuggestion 去重失败: %+v", items)
	}
	items = pushSuggestion(items, []string{"x"}, "prefix", "explicit")
	if len(items) != 2 || items[1].Value != "explicit" {
		t.Fatalf("显式 value 应优先: %+v", items)
	}

	baseEnv := Environment{
		Getenv: func(name string) string {
			switch name {
			case "PATH":
				return dir
			case "AIH_HOME_DIR":
				return t.TempDir()
			}
			return ""
		},
		UserHomeDir: func() (string, error) { return t.TempDir(), nil },
	}
	if got := suggestCommand(nil, nil, nil, nil, baseEnv); got != nil {
		t.Fatalf("空 tokens 应返回 nil: %+v", got)
	}
	if got := suggestCommand([]string{"ab"}, nil, nil, nil, baseEnv); got != nil {
		t.Fatalf("短命令不应纠正: %+v", got)
	}
	aihSuggestions := suggestCommand([]string{"aihh", "codex"}, []string{"aih"}, []historyEntry{{Suffix: "codex ls", Count: 2}}, map[string][]string{
		"aihh": {"aih", "claude"},
	}, baseEnv)
	if len(aihSuggestions) == 0 || aihSuggestions[0].Reason != "learned" || aihSuggestions[0].Value != "aih codex" {
		t.Fatalf("aih 纠正建议=%+v", aihSuggestions)
	}
	foundAih := false
	for _, entry := range aihSuggestions {
		if entry.Value == "aih codex" || (len(entry.Argv) >= 2 && entry.Argv[0] == "aih") {
			foundAih = true
		}
	}
	if !foundAih {
		t.Fatalf("应含 aih 纠正: %+v", aihSuggestions)
	}
	noRest := suggestCommand([]string{"aihh"}, []string{"aih"}, []historyEntry{{Suffix: "codex ls", Count: 2}}, nil, baseEnv)
	if len(noRest) == 0 || noRest[len(noRest)-1].Reason != "history" {
		t.Fatalf("无剩余参数时应补历史建议: %+v", noRest)
	}
	generic := suggestCommand([]string{"alhpa", "run"}, nil, []historyEntry{{Suffix: "alpha version", Count: 1}}, map[string][]string{
		"alhpa": {"alpha", "run"},
	}, baseEnv)
	if len(generic) == 0 || generic[0].Reason != "learned" || generic[0].Argv[0] != "alpha" {
		t.Fatalf("PATH 命令纠正=%+v", generic)
	}

	if got := suggestInsideArgv([]string{"aih"}, nil, nil); got != nil {
		t.Fatalf("缺目标词应返回 nil: %+v", got)
	}
	if got := suggestInsideArgv([]string{"aih", "ab"}, []string{"codex"}, nil); got != nil {
		t.Fatalf("短目标词应返回 nil: %+v", got)
	}
	mytoolDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(mytoolDir, "mytool"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", mytoolDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	if got := suggestInsideArgv([]string{"aih", "mytool"}, []string{"codex"}, nil); got != nil {
		t.Fatalf("外部命令不应被纠正: %+v", got)
	}
	if got := suggestInsideArgv([]string{"aih", "codex"}, []string{"codex"}, nil); got != nil {
		t.Fatalf("已知目标不应被纠正: %+v", got)
	}
	inside := suggestInsideArgv([]string{"aih", "codx", "--fast"}, []string{"codex", "claude", ""}, map[string][]string{
		"codx": {"aih", "codex"},
	})
	if len(inside) == 0 || inside[0].Value != "aih codex --fast" || inside[0].Typo != "codx" {
		t.Fatalf("suggestInsideArgv=%+v", inside)
	}
	insideNoLearned := suggestInsideArgv([]string{"aih", "codx"}, []string{"codex"}, nil)
	if len(insideNoLearned) != 1 || insideNoLearned[0].Reason == "learned" {
		t.Fatalf("无学习记录时=%+v", insideNoLearned)
	}
	filtered := suggestInsideArgv([]string{"aih", "codx", "x"}, []string{"codex", "claude"}, map[string][]string{
		"codx": {"aih", "unknown"},
	})
	if len(filtered) != 1 || filtered[0].Value != "aih codex x" {
		t.Fatalf("学习记录目标不在 universe 时应回落: %+v", filtered)
	}
}

func TestWireProtocolHelpers(t *testing.T) {
	if got := indexOf([]string{"a", "b"}, "b"); got != 1 {
		t.Fatalf("indexOf=%d", got)
	}
	if indexOf(nil, "x") != -1 || sliceCapacity(1, 2) != 0 || sliceCapacity(3, 2) != 1 {
		t.Fatal("indexOf/sliceCapacity 不正确")
	}
	if rest, ok := takeFlag([]string{"a", "--plain", "b"}, "--plain"); !ok || len(rest) != 2 {
		t.Fatalf("takeFlag=%v ok=%v", rest, ok)
	}
	if _, ok := takeFlag([]string{"a"}, "--plain"); ok {
		t.Fatal("缺失旗标应返回 false")
	}
	if rest, value := splitOnSeparator([]string{"--x", "--history-file", "/h", "z"}, "--history-file"); len(rest) != 2 || value != "/h" {
		t.Fatalf("splitOnSeparator=%v %q", rest, value)
	}
	if rest, value := splitOnSeparator([]string{"--history-file"}, "--history-file"); len(rest) != 0 || value != "" {
		t.Fatalf("缺失取值 splitOnSeparator=%v %q", rest, value)
	}
	if rest, value := takeShellOption([]string{"--shell", "Fish", "x"}); len(rest) != 1 || rest[0] != "x" || value != "fish" {
		t.Fatalf("takeShellOption 空格形式=%v %q", rest, value)
	}
	if rest, value := takeShellOption([]string{"--shell=Bash"}); len(rest) != 0 || value != "bash" {
		t.Fatalf("takeShellOption 内联形式=%v %q", rest, value)
	}
	if rest, value := takeShellOption([]string{"x"}); len(rest) != 1 || value != "" {
		t.Fatalf("无 --shell=%v %q", rest, value)
	}
	if rest, value, ok := takeCurrentOption([]string{"--current=foo", "x"}); !ok || len(rest) != 1 || value != "foo" {
		t.Fatalf("takeCurrentOption=%v %q %v", rest, value, ok)
	}
	if rest, value, ok := takeCurrentOption([]string{"x"}); ok || len(rest) != 1 || value != "" {
		t.Fatalf("无 --current=%v %q %v", rest, value, ok)
	}
	if !containsControlBytes("a\nb") || containsControlBytes("abc") {
		t.Fatal("containsControlBytes 判定不正确")
	}
	if got := sanitizeWireField("abc"); got != "abc" {
		t.Fatalf("无控制字符应原样返回: %q", got)
	}
	if got := sanitizeWireField("a\nb\x7f"); got != "a b " {
		t.Fatalf("sanitizeWireField=%q", got)
	}

	options := parseCompleteProtocol([]string{"--plain", "--shell=fish", "--current=cur", "--history-file", "/h", "--history-stdin", "--hints", "--debug", "--", "codex", ""})
	if !options.plain || options.shell != "fish" || !options.currentSet || options.current != "cur" ||
		options.historyFile != "/h" || !options.stdinHistory || !options.hints || !options.debug {
		t.Fatalf("parseCompleteProtocol=%+v", options)
	}
	if len(options.words) != 3 || options.words[0] != "codex" || options.words[2] != "cur" {
		t.Fatalf("words=%v", options.words)
	}
	noSep := parseCompleteProtocol([]string{"--plain", "codex", ""})
	if noSep.words[0] != "codex" || !noSep.plain {
		t.Fatalf("无 -- 分隔符=%+v", noSep)
	}
	suggest := parseSuggestProtocol([]string{"--inside", "--history-file", "/h", "--history-stdin", "--debug", "--", "aih", "codx"})
	if !suggest.inside || suggest.historyFile != "/h" || !suggest.stdinHistory || !suggest.debug || len(suggest.tokens) != 2 {
		t.Fatalf("parseSuggestProtocol=%+v", suggest)
	}
	suggestNoSep := parseSuggestProtocol([]string{"--inside", "aih", "codx"})
	if len(suggestNoSep.tokens) != 2 {
		t.Fatalf("无分隔符 tokens=%v", suggestNoSep.tokens)
	}
}

func TestWireRunnersAndCorrections(t *testing.T) {
	home := t.TempDir()
	binDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(binDir, "git"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	makeEnv := func() (Environment, *bytes.Buffer, *bytes.Buffer) {
		stdout, stderr := &bytes.Buffer{}, &bytes.Buffer{}
		return Environment{
			Getenv: func(name string) string {
				switch name {
				case "AIH_HOME_DIR":
					return home
				case "HOME":
					return home
				case "PATH":
					return binDir + string(os.PathListSeparator) + os.Getenv("PATH")
				}
				return ""
			},
			UserHomeDir: func() (string, error) { return home, nil },
			Now:         func() time.Time { return time.Unix(1700000000, 0) },
			Stdout:      stdout,
			Stderr:      stderr,
		}, stdout, stderr
	}

	env, stdout, _ := makeEnv()
	RunComplete([]string{"--plain", "--", ""}, env)
	if !strings.Contains(stdout.String(), "ls\n") {
		t.Fatalf("RunComplete plain 输出=%q", stdout.String())
	}
	env, stdout, _ = makeEnv()
	RunComplete([]string{"--shell=fish", "--", "codex", "po"}, env)
	if !strings.Contains(stdout.String(), "pool\t") {
		t.Fatalf("RunComplete fish 输出=%q", stdout.String())
	}
	env, stdout, _ = makeEnv()
	RunComplete([]string{"--", ""}, env)
	if !strings.Contains(stdout.String(), fieldSeparator) || !strings.Contains(stdout.String(), "ls") {
		t.Fatalf("RunComplete 默认协议输出=%q", stdout.String())
	}
	env, stdout, _ = makeEnv()
	RunComplete([]string{"--hints", "--plain", "--", "account"}, env)
	if stdout.Len() != 0 && !strings.Contains(stdout.String(), "下一层") {
		t.Fatalf("hints 输出应以提示为主: %q", stdout.String())
	}
	env, stdout, _ = makeEnv()
	RunComplete([]string{"--plain"}, env)
	RunComplete([]string{nativeFlagRefreshVerb}, env)
	RunComplete([]string{nativeFlagRefreshVerb, "unknown-provider"}, env)
	if stdout.Len() != 0 {
		t.Fatalf("刷新/空词不应输出候选: %q", stdout.String())
	}

	env, _, _ = makeEnv()
	RunLearn([]string{"gti", "--", "git", "status"}, env)
	learned := loadLearnedCorrections(home)
	if got := learned["gti"]; len(got) != 2 || got[0] != "git" || got[1] != "status" {
		t.Fatalf("RunLearn 未写入: %+v", learned)
	}
	RunLearn([]string{"", "--", "x"}, env)
	RunLearn([]string{"x"}, env)
	RunLearn([]string{"x", "--", ""}, env)

	env, stdout, _ = makeEnv()
	RunSuggest([]string{"--", "gti", "status"}, env)
	if !strings.Contains(stdout.String(), "aih:kind\x1faih") || !strings.Contains(stdout.String(), "git status") {
		t.Fatalf("RunSuggest command 输出=%q", stdout.String())
	}
	env, stdout, _ = makeEnv()
	RunSuggest([]string{"--inside", "--", "aih", "codx"}, env)
	if !strings.Contains(stdout.String(), "aih:kind\x1faih\x1fcodx") || !strings.Contains(stdout.String(), "aih codex") {
		t.Fatalf("RunSuggest inside 输出=%q", stdout.String())
	}
	env, stdout, _ = makeEnv()
	RunSuggest([]string{"--"}, env)
	if !strings.Contains(stdout.String(), "aih:kind\x1fnone") {
		t.Fatalf("空 tokens 应输出 none: %q", stdout.String())
	}
	env, stdout, _ = makeEnv()
	RunSuggest([]string{"--", "bad\x01token"}, env)
	if !strings.Contains(stdout.String(), "aih:kind\x1fnone") {
		t.Fatalf("控制字符 token 应输出 none: %q", stdout.String())
	}
	env, stdout, _ = makeEnv()
	RunSuggest([]string{"--", "zzzzzz"}, env)
	if !strings.Contains(stdout.String(), "aih:kind\x1fnone") {
		t.Fatalf("无建议应输出 none: %q", stdout.String())
	}
	// 学习记录里带控制字符的候选应被过滤。
	env, stdout, _ = makeEnv()
	RunSuggest([]string{"--inside", "--", "aih", "codx"}, env)
	if strings.Contains(stdout.String(), "\x01") {
		t.Fatalf("输出不应包含控制字符: %q", stdout.String())
	}
}

func TestSessionsHelpersAndCaches(t *testing.T) {
	if got := jsonScalarString(json.RawMessage(`"abc"`)); got != "abc" {
		t.Fatalf("jsonScalarString string=%q", got)
	}
	if got := jsonScalarString(json.RawMessage(`123`)); got != "123" {
		t.Fatalf("jsonScalarString number=%q", got)
	}
	if got := jsonScalarString(json.RawMessage(`null`)); got != "" {
		t.Fatalf("jsonScalarString null=%q", got)
	}
	if got := jsonScalarString(json.RawMessage(`"bad`)); got != "" {
		t.Fatalf("无效 JSON 字符串应返回空: %q", got)
	}
	if got := jsonScalarString(json.RawMessage(`true`)); got != "true" {
		t.Fatalf("jsonScalarString 原始值=%q", got)
	}
	if got := jsonScalarInt64(json.RawMessage(`"123"`)); got != 123 {
		t.Fatalf("jsonScalarInt64 string=%d", got)
	}
	if got := jsonScalarInt64(json.RawMessage(`123.9`)); got != 123 {
		t.Fatalf("jsonScalarInt64 float=%d", got)
	}
	if got := jsonScalarInt64(json.RawMessage(`null`)); got != 0 {
		t.Fatalf("jsonScalarInt64 null=%d", got)
	}
	if got := jsonScalarInt64(json.RawMessage(`bad`)); got != 0 {
		t.Fatalf("jsonScalarInt64 invalid=%d", got)
	}

	sessions := []sessionRecord{
		{ID: "s1", Title: "Alpha", UpdatedAt: json.RawMessage(`"100"`), Live: true},
		{ID: "s2", Title: "Beta", UpdatedAt: json.RawMessage(`"200"`)},
		{ID: "", Title: "skip"},
	}
	selected := selectSessionCandidates(sessions, "", 1)
	if len(selected) != 1 || selected[0].ID != "s1" {
		t.Fatalf("selectSessionCandidates limit=%+v", selected)
	}
	filtered := selectSessionCandidates(sessions, "alp", 0)
	if len(filtered) != 1 || filtered[0].ID != "s1" || filtered[0].UpdatedAt != "100" {
		t.Fatalf("selectSessionCandidates filter=%+v", filtered)
	}
	if maximum(1, 2) != 2 || maximum(3, 2) != 3 {
		t.Fatal("maximum 不正确")
	}
	if !hasKey(map[string]struct{}{"x": {}}, "x") || hasKey(map[string]struct{}{"x": {}}, "y") {
		t.Fatal("hasKey 不正确")
	}

	home := t.TempDir()
	now := time.Unix(1700000000, 0)
	if sessionCacheFile("", "k") != "" {
		t.Fatal("空 home 应返回空缓存路径")
	}
	if got := readSessionCache("", "k", now); got != nil {
		t.Fatalf("空 home 读取应返回 nil: %+v", got)
	}
	writeSessionCache("", "k", sessions, now)
	writeSessionCache(home, "codex__acct_c016fd7eee0f64163068", sessions, now)
	if got := readSessionCache(home, "codex__acct_c016fd7eee0f64163068", now.Add(10*time.Second)); len(got) != 3 {
		t.Fatalf("cache roundtrip=%+v", got)
	}
	if got := readSessionCache(home, "codex__acct_c016fd7eee0f64163068", now.Add(time.Minute)); got != nil {
		t.Fatalf("过期缓存应返回 nil: %+v", got)
	}
	bad := sessionCacheFile(home, "bad")
	if err := writeTestFile(filepath.Dir(bad), filepath.Base(bad), `{"at":0}`); err != nil {
		t.Fatal(err)
	}
	if got := readSessionCache(home, "bad", now); got != nil {
		t.Fatalf("at=0 应返回 nil: %+v", got)
	}

	env := Environment{Now: func() time.Time { return now }}
	fromCache := listProviderSessions(env, home, t.TempDir(), "codex", "acct_c016fd7eee0f64163068", "alp", 10)
	if len(fromCache) != 1 || fromCache[0].ID != "s1" {
		t.Fatalf("listProviderSessions 缓存=%+v", fromCache)
	}
	if got := listProviderSessions(env, home, t.TempDir(), "", "", "", 10); got != nil {
		t.Fatalf("空 provider 应返回 nil: %+v", got)
	}

	resumeRecords := []sessionRecord{
		{ID: "r1", Title: "One", UpdatedAt: json.RawMessage(`"10"`), Provider: "codex", ProjectPath: "/p1"},
		{ID: "r2", Title: "Two", UpdatedAt: json.RawMessage(`"20"`), Provider: "claude", ProjectPath: "/p2"},
	}
	writeSessionCache(home, "resume__all", resumeRecords, now)
	if got := listResumeSessions(env, home, t.TempDir(), ""); len(got) != 2 || got[0].ID != "r1" {
		t.Fatalf("listResumeSessions 缓存=%+v", got)
	}
	if got := selectResumeCandidates(resumeRecords, "two"); len(got) != 1 || got[0].ID != "r2" || got[0].UpdatedAt != 20 {
		t.Fatalf("selectResumeCandidates=%+v", got)
	}
	providers := sessionHistoryProviders()
	joined := strings.Join(providers, ",")
	if !strings.Contains(joined, "codex") || !strings.Contains(joined, "kimi") || !strings.Contains(joined, "chat") {
		t.Fatalf("sessionHistoryProviders=%v", providers)
	}
}

func TestRemoteTargetAndServerConfigHelpers(t *testing.T) {
	if textValue(123) != "" || textValue(" x ") != "x" || textValue(nil) != "" {
		t.Fatal("textValue 不正确")
	}
	store := map[string]any{
		"activeProfileId": "p1",
		"profiles": []any{
			map[string]any{"id": "p1", "name": "Prod", "endpoint": "https://example.com/"},
			map[string]any{"id": "p2", "name": "", "endpoint": "https://two.example.com/"},
			map[string]any{"id": "", "name": "skip"},
			"not-a-map",
		},
	}
	if got := completionProfiles(map[string]any{"profiles": []map[string]any{{"id": "x"}}}); len(got) != 1 {
		t.Fatalf("completionProfiles []map=%+v", got)
	}
	if got := completionProfiles(map[string]any{"profiles": "bad"}); got != nil {
		t.Fatalf("completionProfiles invalid=%+v", got)
	}
	if got := completionProfileChoices(store, ""); len(got) != 2 || got[0].Value != "p1" {
		t.Fatalf("completionProfileChoices=%+v", got)
	}
	if got := completionProfileChoices(store, "two"); len(got) != 1 || got[0].Value != "p2" {
		t.Fatalf("按 endpoint 过滤=%+v", got)
	}
	if got := completionProfileChoices(store, "Prod"); len(got) != 1 || got[0].Value != "p1" {
		t.Fatalf("按 name 过滤=%+v", got)
	}
	if got := completionProfileChoices(store, "zzz"); len(got) != 0 {
		t.Fatalf("无匹配应返回空: %+v", got)
	}
	for requested, wanted := range map[string]string{"": "p1", "p1": "p1", "Prod": "p1", "https://example.com": "p1", "https://two.example.com": "p2", "missing": ""} {
		profile := selectCompletionProfile(store, requested)
		got := ""
		if profile != nil {
			got = textValue(profile["id"])
		}
		if got != wanted {
			t.Fatalf("selectCompletionProfile(%q)=%q want %q", requested, got, wanted)
		}
	}

	inventory := remoteexecutionapi.InventorySummary{
		Workspaces: []remoteexecution.WorkspaceFact{
			{ID: "ws1", Label: "My WS", ConnectionID: "conn1", ConnectionLabel: "SSH One"},
			{ID: "ws2", Label: "Other", ConnectionID: "conn2", ConnectionLabel: "SSH Two"},
		},
		Runners: []remoteexecution.RunnerFact{
			{ID: "r1", Provider: "codex"},
			{ID: "r2", Provider: "claude"},
		},
		Accounts: []remoteexecution.AccountFact{
			{AccountRef: "acct_aaaaaaaaaaaaaaaaaaaa", Provider: "codex"},
			{AccountRef: "acct_bbbbbbbbbbbbbbbbbbbb", Provider: "claude"},
		},
		Models: []remoteexecution.ModelFact{
			{AccountRef: "acct_aaaaaaaaaaaaaaaaaaaa", Provider: "codex", CatalogModelID: "gpt-6", CLIModelName: "gpt-6-cli", Effective: true},
			{AccountRef: "acct_bbbbbbbbbbbbbbbbbbbb", Provider: "claude", CatalogModelID: "claude-sonnet", CLIModelName: "claude-sonnet-cli", Effective: true},
			{AccountRef: "acct_aaaaaaaaaaaaaaaaaaaa", Provider: "codex", CatalogModelID: "disabled", Effective: false},
		},
	}
	workspaces := remoteInventoryChoices(inventory, remoteTargetRequest{Field: "workspace"})
	if len(workspaces) != 2 || workspaces[0].Value != "ws1" {
		t.Fatalf("workspace 候选=%+v", workspaces)
	}
	if got := remoteInventoryChoices(inventory, remoteTargetRequest{Field: "workspace", Connection: "conn2"}); len(got) != 1 || got[0].Value != "ws2" {
		t.Fatalf("workspace Connection 过滤=%+v", got)
	}
	if got := remoteInventoryChoices(inventory, remoteTargetRequest{Field: "connection"}); len(got) != 2 || got[0].Value != "conn1" {
		t.Fatalf("connection 候选=%+v", got)
	}
	if got := remoteInventoryChoices(inventory, remoteTargetRequest{Field: "harness", Provider: "claude"}); len(got) != 1 || got[0].Value != "r2" {
		t.Fatalf("harness provider 过滤=%+v", got)
	}
	if got := remoteInventoryChoices(inventory, remoteTargetRequest{Field: "harness", Harness: "r2"}); len(got) != 1 || got[0].Value != "r2" {
		t.Fatalf("harness 自身筛选=%+v", got)
	}
	if got := remoteInventoryChoices(inventory, remoteTargetRequest{Field: "provider"}); len(got) != 2 {
		t.Fatalf("provider 候选=%+v", got)
	}
	if got := remoteInventoryChoices(inventory, remoteTargetRequest{Field: "provider", Provider: "codex"}); len(got) != 1 || got[0].Value != "codex" {
		t.Fatalf("provider 过滤=%+v", got)
	}
	if got := remoteInventoryChoices(inventory, remoteTargetRequest{Field: "account"}); len(got) != 2 {
		t.Fatalf("account 候选=%+v", got)
	}
	if got := remoteInventoryChoices(inventory, remoteTargetRequest{Field: "account", Model: "gpt-6-cli"}); len(got) != 1 || got[0].Value != "acct_aaaaaaaaaaaaaaaaaaaa" {
		t.Fatalf("account 模型过滤=%+v", got)
	}
	if got := remoteInventoryChoices(inventory, remoteTargetRequest{Field: "account", Provider: "claude"}); len(got) != 1 || got[0].Value != "acct_bbbbbbbbbbbbbbbbbbbb" {
		t.Fatalf("account provider 过滤=%+v", got)
	}
	models := remoteInventoryChoices(inventory, remoteTargetRequest{Field: "model"})
	if len(models) != 4 {
		t.Fatalf("model 候选=%+v", models)
	}
	models = remoteInventoryChoices(inventory, remoteTargetRequest{Field: "model", Account: "acct_bbbbbbbbbbbbbbbbbbbb"})
	if len(models) != 2 || models[0].Value != "claude-sonnet" {
		t.Fatalf("model 账号过滤=%+v", models)
	}
	models = remoteInventoryChoices(inventory, remoteTargetRequest{Field: "model", Provider: "codex", Current: "gpt-6-cli"})
	if len(models) != 1 || models[0].Value != "gpt-6-cli" {
		t.Fatalf("model 查询过滤=%+v", models)
	}
	if got := remoteInventoryChoices(inventory, remoteTargetRequest{Field: "unknown"}); len(got) != 0 {
		t.Fatalf("未知字段应返回空: %+v", got)
	}

	if got := nonEmpty(" a ", "", "b"); len(got) != 2 || got[0] != "a" {
		t.Fatalf("nonEmpty=%v", got)
	}
	emptyHome := t.TempDir()
	if got := listRemoteTargetCandidates(emptyHome, remoteTargetRequest{Action: "profiles"}); len(got) != 0 {
		t.Fatalf("无 profile 应返回空: %+v", got)
	}
	if got := listRemoteTargetCandidates(emptyHome, remoteTargetRequest{}); len(got) != 0 {
		t.Fatalf("无指定 profile 应返回空: %+v", got)
	}
	if got := listWorkspaceCandidates(emptyHome, workspaceRequest{Action: "profiles"}); len(got) != 0 {
		t.Fatalf("workspace 无 profile 应返回空: %+v", got)
	}
	if got := listWorkspaceCandidates(emptyHome, workspaceRequest{}); len(got) != 0 {
		t.Fatalf("workspace 无请求 profile 应返回空: %+v", got)
	}

	if _, ok := findServerConfigField("--not-exist"); ok {
		t.Fatal("未知 server config 旗标不应存在")
	}
	flags := listServerConfigFlags()
	if len(flags) == 0 {
		t.Fatal("server config 旗标不应为空")
	}
	enumFlag := ""
	boolFlag := ""
	for _, field := range serverConfigFields {
		if field.Boolean && boolFlag == "" {
			boolFlag = field.Flag
		}
		if !field.Boolean && len(field.Values) > 0 && enumFlag == "" {
			enumFlag = field.Flag
		}
	}
	if enumFlag == "" || boolFlag == "" {
		t.Fatalf("schema 缺少枚举/开关旗标: enum=%q bool=%q", enumFlag, boolFlag)
	}
	if values, present := serverConfigValues(enumFlag); !present || len(values) == 0 || values[0].Group != groupFlag {
		t.Fatalf("枚举取值=%+v present=%v", values, present)
	}
	if _, present := serverConfigValues(boolFlag); present {
		t.Fatal("开关旗标应返回 present=false")
	}
	if _, present := serverConfigValues("--not-exist"); present {
		t.Fatal("未知旗标应返回 present=false")
	}
	freeFlag := ""
	for _, field := range serverConfigFields {
		if !field.Boolean && len(field.Values) == 0 {
			freeFlag = field.Flag
			break
		}
	}
	if freeFlag != "" {
		values, present := serverConfigValues(freeFlag)
		if !present || len(values) != 0 {
			t.Fatalf("自由取值旗标应 present=true 且空列表: %+v %v", values, present)
		}
	}
	if specs := serverConfigOptionSpecs(); len(specs) != len(serverConfigFields) {
		t.Fatalf("option specs 数量=%d", len(specs))
	}
}

func TestTreeValueHelpersAndAccountTargets(t *testing.T) {
	if got, value, inline := splitOptionToken("--x=1"); got != "--x" || value != "1" || !inline {
		t.Fatalf("splitOptionToken 内联=%q %q %v", got, value, inline)
	}
	if got, value, inline := splitOptionToken("--x"); got != "--x" || value != "" || inline {
		t.Fatalf("splitOptionToken 普通=%q %q %v", got, value, inline)
	}
	if got, value, inline := splitOptionToken("plain"); got != "plain" || value != "" || inline {
		t.Fatalf("splitOptionToken 非旗标=%q %q %v", got, value, inline)
	}

	state := treeState{}
	consumeTreeValue(&state, &optionSpec{Kind: kindProvider}, "codex")
	if state.provider != "codex" {
		t.Fatalf("provider state=%+v", state)
	}
	consumeTreeValue(&state, &optionSpec{Kind: kindProvider}, "unknown-provider")
	if state.provider != "codex" {
		t.Fatalf("未知 provider 不应改写: %+v", state)
	}
	consumeTreeValue(&state, &optionSpec{Kind: kindAccountTarget}, "claude:41")
	if state.account != "claude:41" || state.provider != "claude" {
		t.Fatalf("account target state=%+v", state)
	}
	consumeTreeValue(&state, &optionSpec{Kind: kindAccountTarget}, "acct_only")
	if state.account != "acct_only" || state.provider != "claude" {
		t.Fatalf("无冒号 account target 不应改 provider: %+v", state)
	}
	consumeTreeValue(&state, &optionSpec{Kind: kindRemoteServer}, " jp ")
	if state.server != "jp" {
		t.Fatalf("server state=%+v", state)
	}
	consumeTreeValue(&state, &optionSpec{Kind: kindFree}, "ignored")
	if state.account != "acct_only" {
		t.Fatalf("自由值不应改 state: %+v", state)
	}

	context := resolverForTest()
	target := newCollector("")
	addAccountTargets(target, context, "codex", "")
	assertCandidate(t, target.items, "codex:41")
	assertCandidate(t, target.items, "acct_c016fd7eee0f64163068")
	allTarget := newCollector("")
	addAccountTargets(allTarget, &resolverContext{allAccountLister: func() []accountRow {
		return []accountRow{
			{Provider: "codex", CLIAccountID: "41", AccountRef: "acct_c016fd7eee0f64163068"},
			{Provider: "", CLIAccountID: "1", AccountRef: "acct_skip"},
			{Provider: "codex", CLIAccountID: "", AccountRef: "acct_skip2"},
		}
	}}, "", "")
	assertCandidate(t, allTarget.items, "codex:41")
	filtered := newCollector("")
	addAccountTargets(filtered, context, "codex", "code")
	assertCandidate(t, filtered.items, "codex:41")
	empty := newCollector("")
	addAccountTargets(empty, &resolverContext{}, "", "")
	if len(empty.items) != 0 {
		t.Fatalf("无 lister 应无候选: %+v", empty.items)
	}
	context.allAccountLister = func() []accountRow {
		return []accountRow{{Provider: "codex", CLIAccountID: "41", AccountRef: "acct_c016fd7eee0f64163068"}}
	}
	addTarget := newCollector("")
	addAccountValues(addTarget, context, "", false)
	assertCandidate(t, addTarget.items, "codex:41")
	providerValues := newCollector("")
	addAccountValues(providerValues, context, "codex", false)
	assertCandidate(t, providerValues.items, "41")
}

func TestNewResolverContextClosures(t *testing.T) {
	home := t.TempDir()
	binDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(binDir, "myapp"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	env := Environment{
		Getenv: func(name string) string {
			switch name {
			case "AIH_HOME_DIR", "HOME":
				return home
			case "PATH":
				return binDir
			}
			return ""
		},
		UserHomeDir: func() (string, error) { return home, nil },
		Now:         func() time.Time { return time.Unix(1700000000, 0) },
	}
	context := newResolverContext(env, filepath.Join(home, "history"), false)
	if context == nil || context.historyEntries != nil {
		t.Fatalf("context=%+v", context)
	}
	if context.accountLister == nil || context.allAccountLister == nil || context.proxyLister == nil ||
		context.sessionLister == nil || context.resumeLister == nil || context.persistentLister == nil ||
		context.modelLister == nil || context.mcpLister == nil || context.remoteTargetLister == nil ||
		context.workspaceLister == nil || context.clipboardLister == nil || context.appLister == nil ||
		context.clientKeyLister == nil || context.backupTargetLister == nil || context.failureSignalLister == nil ||
		context.failureKindLister == nil || context.typoLister == nil || context.nativePluginLister == nil ||
		context.pluginLister == nil || context.pluginInstanceLister == nil || context.pluginContributionLister == nil ||
		context.skillLister == nil || context.nativeFlagLister == nil || context.nativeFlagValueLister == nil {
		t.Fatalf("存在未装配的 lister: %+v", context)
	}
	if got := context.accountLister("codex"); len(got) != 0 {
		t.Fatalf("空库账号=%+v", got)
	}
	if got := context.allAccountLister(); len(got) != 0 {
		t.Fatalf("空库全部账号=%+v", got)
	}
	if got := context.proxyLister(); len(got) != 0 {
		t.Fatalf("无配置代理=%+v", got)
	}
	if got := context.sessionLister("codex", "", ""); len(got) != 0 {
		t.Fatalf("空会话=%+v", got)
	}
	if got := context.resumeLister(""); len(got) != 0 {
		t.Fatalf("空恢复会话=%+v", got)
	}
	if got := context.persistentLister(""); len(got) != 0 {
		t.Fatalf("空持久会话=%+v", got)
	}
	if got := context.modelLister(modelRequest{Provider: "codex"}); len(got) != 0 {
		t.Fatalf("空模型=%+v", got)
	}
	if got := context.mcpLister("codex", ""); got == nil {
		t.Fatal("mcpLister 应返回非 nil 切片")
	}
	if got := context.remoteTargetLister(remoteTargetRequest{Action: "profiles"}); len(got) != 0 {
		t.Fatalf("远程 profile=%+v", got)
	}
	if got := context.workspaceLister(workspaceRequest{Action: "profiles"}); len(got) != 0 {
		t.Fatalf("workspace profile=%+v", got)
	}
	if got := context.clipboardLister(""); len(got) != 0 {
		t.Fatalf("剪贴板=%+v", got)
	}
	_ = context.appLister()
	if got := context.clientKeyLister(); len(got) != 0 {
		t.Fatalf("client key=%+v", got)
	}
	if got := context.backupTargetLister(); len(got) != 0 {
		t.Fatalf("backup target=%+v", got)
	}
	if got := context.failureSignalLister(); len(got) == 0 {
		t.Fatal("失败语义规则不应为空")
	}
	if got := context.failureKindLister(); len(got) == 0 {
		t.Fatal("失败分类不应为空")
	}
	if got := context.typoLister(); len(got) != 0 {
		t.Fatalf("纠正记录=%+v", got)
	}
	if got := context.nativePluginLister(); len(got) != 0 {
		t.Fatalf("native plugin=%+v", got)
	}
	if got := context.pluginLister(); len(got) != 0 {
		t.Fatalf("plugin=%+v", got)
	}
	if got := context.pluginInstanceLister(); len(got) != 0 {
		t.Fatalf("plugin instance=%+v", got)
	}
	if got := context.pluginContributionLister(); len(got) != 0 {
		t.Fatalf("plugin contribution=%+v", got)
	}
	if got := context.skillLister(); len(got) != 0 {
		t.Fatalf("skill=%+v", got)
	}
	if got := context.nativeFlagLister("codex", "--"); len(got) != 0 {
		t.Fatalf("native flags=%+v", got)
	}
	if got := context.nativeFlagValueLister("codex", "--model"); len(got) != 0 {
		t.Fatalf("native flag values=%+v", got)
	}
}
