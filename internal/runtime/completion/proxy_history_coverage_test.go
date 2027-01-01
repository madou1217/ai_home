package completion

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func proxyChoiceValues(choices []proxyChoice) []string {
	values := make([]string, 0, len(choices))
	for _, choice := range choices {
		values = append(values, choice.Value)
	}
	return values
}

func TestProxyPureHelpers(t *testing.T) {
	if got := sanitizeControlBytes("a\nb\x7fc", 4); got != "a b " {
		t.Fatalf("sanitizeControlBytes=%q", got)
	}
	if got := sanitizeControlBytes("abcdef", 3); got != "abc" {
		t.Fatalf("limit 截断=%q", got)
	}
	for value, want := range map[string]bool{
		"": false, "-x": false, "a=b": false, "a b": false, "a\x01b": false,
		"hk-1_主": true,
	} {
		if got := isSafeProxyValue(value); got != want {
			t.Fatalf("isSafeProxyValue(%q)=%v want %v", value, got, want)
		}
	}
	for value, want := range map[string]bool{
		"": false, "香港-1": true, "hk.node_1@x/y:z": true, "bad label": false, "bad!": false,
	} {
		if got := isSafeProxyLabel(value); got != want {
			t.Fatalf("isSafeProxyLabel(%q)=%v want %v", value, got, want)
		}
	}
	if itoa(0) != "0" || itoa(12345) != "12345" {
		t.Fatalf("itoa=%q %q", itoa(0), itoa(12345))
	}
}

func TestProxyManagementConfig(t *testing.T) {
	key := strings.Repeat("k", 64)
	envWith := func(values map[string]string) Environment {
		return Environment{Getenv: func(name string) string { return values[name] }}
	}
	config, ok := readProxyManagementConfig(envWith(map[string]string{
		"AIH_SERVER_BASE_URL":       "http://127.0.0.1:9999/",
		"AIH_SERVER_MANAGEMENT_KEY": key,
	}), t.TempDir())
	if !ok || config.baseURL != "http://127.0.0.1:9999" || config.managementKey != key {
		t.Fatalf("显式环境变量读取失败: %+v ok=%v", config, ok)
	}
	if _, ok := readProxyManagementConfig(envWith(nil), t.TempDir()); ok {
		t.Fatal("缺少管理 key 应返回 false")
	}
	if _, ok := readProxyManagementConfig(envWith(map[string]string{
		"AIH_SERVER_BASE_URL":       "http://127.0.0.1:9999?x=1",
		"AIH_SERVER_MANAGEMENT_KEY": key,
	}), t.TempDir()); ok {
		t.Fatal("带 query 的 baseURL 应拒绝")
	}
	if _, ok := readProxyManagementConfig(envWith(map[string]string{
		"AIH_SERVER_BASE_URL":       "ftp://127.0.0.1",
		"AIH_SERVER_MANAGEMENT_KEY": key,
	}), t.TempDir()); ok {
		t.Fatal("非 http(s) baseURL 应拒绝")
	}
	if _, ok := readProxyManagementConfig(envWith(map[string]string{
		"AIH_SERVER_MANAGEMENT_KEY": key[:30] + " " + key[31:],
	}), t.TempDir()); ok {
		t.Fatal("含空白的 key 应拒绝")
	}

	home := openCompletionTestDB(t,
		`CREATE TABLE app_kv (key TEXT PRIMARY KEY, value TEXT)`,
		`INSERT INTO app_kv (key, value) VALUES ('config:server', '{"port":9527,"managementKey":"`+key+`"}')`,
	)
	config, ok = readProxyManagementConfig(envWith(nil), home)
	if !ok || config.baseURL != "http://127.0.0.1:9527" || config.managementKey != key {
		t.Fatalf("DB 配置读取失败: %+v ok=%v", config, ok)
	}
	badPortHome := openCompletionTestDB(t,
		`CREATE TABLE app_kv (key TEXT PRIMARY KEY, value TEXT)`,
		`INSERT INTO app_kv (key, value) VALUES ('config:server', '{"port":70000,"managementKey":"`+key+`"}')`,
	)
	config, ok = readProxyManagementConfig(envWith(nil), badPortHome)
	if !ok || !strings.HasSuffix(config.baseURL, "9527") {
		t.Fatalf("越界端口应回落默认端口: %+v ok=%v", config, ok)
	}
	badJSONHome := openCompletionTestDB(t,
		`CREATE TABLE app_kv (key TEXT PRIMARY KEY, value TEXT)`,
		`INSERT INTO app_kv (key, value) VALUES ('config:server', 'not-json')`,
	)
	if _, ok := readProxyManagementConfig(envWith(nil), badJSONHome); ok {
		t.Fatal("非法 config:server 应忽略")
	}
}

func TestPublicProxyCandidatesAndFormatting(t *testing.T) {
	if got := publicProxyCandidates(proxySnapshot{}); got != nil {
		t.Fatalf("OK=false 应返回 nil: %+v", got)
	}
	selectable := false
	rows := publicProxyCandidates(proxySnapshot{
		OK: true,
		Candidates: []proxySnapshotCandidate{
			{ID: "hk1", Name: "香港 1\n节点", Source: "sub\x01", Available: true, Country: "hk", City: "Hong\tKong", CityCode: "hkg", Region: "en", GeoSource: "ip"},
			{ID: "jp1", Name: "dup", Available: true},
			{ID: "jp2", Name: "dup", Available: true, LabelSelectable: &selectable},
			{ID: "-bad", Name: "x", Available: true},
			{ID: "off", Name: "y", Available: false},
			{ID: strings.Repeat("a", 257), Name: "z", Available: true},
		},
	})
	if len(rows) != 3 {
		t.Fatalf("过滤后候选=%d %+v", len(rows), rows)
	}
	if rows[0].ID != "hk1" || rows[0].LabelSelectable == nil || !*rows[0].LabelSelectable {
		t.Fatalf("首项应可标签选择: %+v", rows[0])
	}
	if strings.ContainsAny(rows[0].Name, "\n") || strings.ContainsAny(rows[0].Source, "\x01") {
		t.Fatalf("控制字符未清理: %+v", rows[0])
	}
	if rows[1].LabelSelectable == nil || *rows[1].LabelSelectable {
		t.Fatalf("重名节点不可按标签选择: %+v", rows[1])
	}
	if rows[2].LabelSelectable == nil || *rows[2].LabelSelectable {
		t.Fatalf("显式 LabelSelectable=false 应保留: %+v", rows[2])
	}

	formatted := formatProxyCandidates(rows)
	values := proxyChoiceValues(formatted)
	joined := strings.Join(values, ",")
	if values[0] != "auto" {
		t.Fatalf("首项应为 auto: %v", values)
	}
	expectedSelector := "id:" + base64.RawURLEncoding.EncodeToString([]byte("hk1"))
	if !strings.Contains(joined, expectedSelector) {
		t.Fatalf("缺少 ID 选择器 %q: %v", expectedSelector, values)
	}
	if !strings.Contains(joined, "hk") || !strings.Contains(joined, "exclude:") {
		t.Fatalf("缺少地区候选: %v", values)
	}
	if got := formatProxyCandidates(nil); len(got) != 0 {
		t.Fatalf("空 rows 应返回空: %+v", got)
	}
	if got := formatProxyRegions(nil); len(got) != 0 {
		t.Fatalf("空地区应返回空: %+v", got)
	}
	if proxyChoiceAllowed(proxyChoice{Value: "exclude:cn"}, "") {
		t.Fatal("未输入 exclude: 时不应出现排除候选")
	}
	if !proxyChoiceAllowed(proxyChoice{Value: "exclude:cn"}, "exclude:") {
		t.Fatal("输入 exclude: 后应出现排除候选")
	}
	if !proxyChoiceAllowed(proxyChoice{Value: "exclude:"}, "") || !proxyChoiceAllowed(proxyChoice{Value: "id:x"}, "") {
		t.Fatal("exclude: 引导项与普通项应始终允许")
	}
}

func TestProxyCachePathAndSnapshots(t *testing.T) {
	if got := proxyCachePath("", proxyManagementConfig{}); got != "" {
		t.Fatalf("空 home 路径应为空: %q", got)
	}
	config := proxyManagementConfig{baseURL: "http://127.0.0.1:9527", managementKey: "key"}
	path := proxyCachePath(t.TempDir(), config)
	if !strings.Contains(path, filepath.Join("run", "completion", "proxy-")) || !strings.HasSuffix(path, ".json") {
		t.Fatalf("cache path=%q", path)
	}
	now := time.UnixMilli(1700000000000)
	dir := filepath.Dir(path)
	raw := `{"ok":true,"at":` + "1699999999500" + `,"candidates":[{"id":"hk1","name":"HK","available":true}]}`
	if err := writeTestFile(dir, filepath.Base(path), raw); err != nil {
		t.Fatal(err)
	}
	rows, ok := readProxySnapshotCache(path, now)
	if !ok || len(rows) != 1 || rows[0].ID != "hk1" {
		t.Fatalf("缓存读取失败: ok=%v rows=%+v", ok, rows)
	}
	if _, ok := readProxySnapshotCache(path, now.Add(2*time.Second)); ok {
		t.Fatal("过期缓存应失效")
	}
	if _, ok := readProxySnapshotCache(filepath.Join(t.TempDir(), "missing.json"), now); ok {
		t.Fatal("缺失缓存应返回 false")
	}
	if _, ok := readProxySnapshotCache(t.TempDir(), now); ok {
		t.Fatal("目录不应被当作缓存文件")
	}
	badFile := filepath.Join(t.TempDir(), "bad.json")
	if err := os.WriteFile(badFile, []byte(`{"ok":false,"at":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := readProxySnapshotCache(badFile, now); ok {
		t.Fatal("OK=false 缓存应返回 false")
	}
}

func TestHistoryParsingAndTail(t *testing.T) {
	cases := map[string]string{
		"":                      "",
		"   ":                   "",
		"#1234567890":           "",
		": 123:0;aih codex ls":  "aih codex ls",
		"  12  aih claude ls":   "aih claude ls",
		"- cmd: aih codex\\nls": "aih codex ls",
		"- when: 123":           "",
		"plain command\r":       "plain command",
	}
	for input, want := range cases {
		if got := normalizeHistoryLine(input); got != want {
			t.Fatalf("normalizeHistoryLine(%q)=%q want %q", input, got, want)
		}
	}
	commands := parseHistoryText("aih codex \\\nls\n\necho hi\n")
	if len(commands) != 2 || commands[0] != "aih codex ls" || commands[1] != "echo hi" {
		t.Fatalf("parseHistoryText=%v", commands)
	}
	if got := parseHistoryText("aih codex \\"); len(got) != 1 || got[0] != "aih codex " {
		t.Fatalf("末尾续行=%v", got)
	}

	suffix, ok := extractAihSuffix("/usr/local/bin/aih codex ls")
	if !ok || suffix != "codex ls" {
		t.Fatalf("extractAihSuffix=%q ok=%v", suffix, ok)
	}
	for _, command := range []string{"", "   ", "aih", "echo aih x", "aihx ls"} {
		if _, ok := extractAihSuffix(command); ok {
			t.Fatalf("%q 不应识别为 aih", command)
		}
	}
	entries := collectAihHistory([]string{"aih codex ls", "echo x", "aih claude ls", "aih codex ls"})
	if len(entries) != 2 {
		t.Fatalf("历史条目=%+v", entries)
	}
	if entries[0].Count != 2 || entries[0].LastIndex != 3 {
		t.Fatalf("重复命令计数=%+v", entries[0])
	}
	ranked := rankHistoryCandidates(entries, "", 2)
	if len(ranked) != 2 || ranked[0].Suffix != "codex ls" {
		t.Fatalf("rankHistoryCandidates=%+v", ranked)
	}
	if got := rankHistoryCandidates(entries, "codex", 0); len(got) != 1 || got[0].Suffix != "codex ls" {
		t.Fatalf("前缀过滤=%+v", got)
	}

	remainders := listHistoryRemainders(entries, "codex", "", 10)
	if len(remainders) != 1 || remainders[0].Suffix != "ls" {
		t.Fatalf("剩余段候选=%+v", remainders)
	}
	remainders = listHistoryRemainders(entries, "codex ls", "", 10)
	if len(remainders) != 0 {
		t.Fatalf("已完整输入不应有剩余段: %+v", remainders)
	}
	remainders = listHistoryRemainders(entries, "code", "", 10)
	if len(remainders) != 0 {
		t.Fatalf("非空白边界不应出剩余段: %+v", remainders)
	}
	remainders = listHistoryRemainders(entries, "", "", 10)
	if len(remainders) != 2 {
		t.Fatalf("无 prior 时返回全部唯一后缀: %+v", remainders)
	}
	if startsWithWhitespace("") || !startsWithWhitespace(" x") || startsWithWhitespace("x") {
		t.Fatal("startsWithWhitespace 判定不正确")
	}

	env := Environment{
		Getenv: func(name string) string {
			switch name {
			case "XDG_DATA_HOME":
				return "/xdg"
			case "APPDATA":
				return "/appdata"
			case "HISTFILE":
				return "/hist/zsh"
			}
			return ""
		},
		UserHomeDir: func() (string, error) { return "/home/demo", nil },
	}
	candidates := listHistoryFileCandidates(env, "/explicit")
	joined := strings.Join(candidates, "|")
	for _, wanted := range []string{"/explicit", "/hist/zsh", "/home/demo/.zsh_history", "/xdg/fish/fish_history", "/appdata/Microsoft/Windows/PowerShell/PSReadLine/ConsoleHost_history.txt", "/xdg/powershell/PSReadLine/ConsoleHost_history.txt"} {
		if !strings.Contains(joined, wanted) {
			t.Fatalf("历史文件候选缺少 %q: %s", wanted, joined)
		}
	}

	historyFile := filepath.Join(t.TempDir(), "history")
	if err := os.WriteFile(historyFile, []byte("aih codex ls\naih codex ls\necho hi\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	text, ok := readHistoryTail(historyFile)
	if !ok || !strings.Contains(text, "aih codex ls") {
		t.Fatalf("readHistoryTail=%q ok=%v", text, ok)
	}
	if _, ok := readHistoryTail(filepath.Join(t.TempDir(), "missing")); ok {
		t.Fatal("缺失历史文件应返回 false")
	}
	if _, ok := readHistoryTail(t.TempDir()); ok {
		t.Fatal("目录应返回 false")
	}
	emptyFile := filepath.Join(t.TempDir(), "empty")
	if err := os.WriteFile(emptyFile, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := readHistoryTail(emptyFile); ok {
		t.Fatal("空文件应返回 false")
	}

	if got := readHistoryStdinText(Environment{StdinIsTTY: true, Stdin: strings.NewReader("aih ls")}); got != "" {
		t.Fatalf("TTY 时不应读取 stdin: %q", got)
	}
	if got := readHistoryStdinText(Environment{}); got != "" {
		t.Fatalf("nil stdin 应返回空: %q", got)
	}
	if got := readHistoryStdinText(Environment{Stdin: strings.NewReader("aih ls\n")}); got != "aih ls\n" {
		t.Fatalf("非 TTY stdin=%q", got)
	}

	loaded := loadHistoryEntries(Environment{
		Getenv: func(name string) string {
			if name == "AIH_HOME_DIR" {
				return t.TempDir()
			}
			return ""
		},
		UserHomeDir: func() (string, error) { return t.TempDir(), nil },
		Stdin:       strings.NewReader("aih stdin cmd\n"),
	}, historyFile, true)
	if len(loaded) == 0 {
		t.Fatal("loadHistoryEntries 应解析文件与 stdin")
	}
	emptyLoaded := loadHistoryEntries(Environment{}, filepath.Join(t.TempDir(), "none"), false)
	if len(emptyLoaded) != 0 {
		t.Fatalf("无来源应返回空: %+v", emptyLoaded)
	}
}
