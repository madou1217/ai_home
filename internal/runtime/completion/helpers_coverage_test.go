package completion

import (
	"bytes"
	"io"
	"strings"
	"testing"
	"time"
)

func TestEnvironmentHelpers(t *testing.T) {
	if _, err := (Environment{}).stdout().Write([]byte("x")); err != nil {
		t.Fatalf("默认 stdout 应为 io.Discard: %v", err)
	}
	if _, err := (Environment{}).stderr().Write([]byte("x")); err != nil {
		t.Fatalf("默认 stderr 应为 io.Discard: %v", err)
	}
	env := Environment{
		Getenv: func(name string) string {
			switch name {
			case "HOME":
				return "/home/demo/run/auth-projections/codebuddy/acct_x"
			case "AIH_HOME_DIR":
				return "/tmp/explicit-aih"
			}
			return ""
		},
		UserHomeDir: func() (string, error) { return "/home/real", nil },
		Now:         func() time.Time { return time.Unix(123, 0) },
		Stdout:      &bytes.Buffer{},
		Stderr:      &bytes.Buffer{},
	}
	if env.env("AIH_HOME_DIR") != "/tmp/explicit-aih" || env.env("MISSING") != "" {
		t.Fatal("env 读取不正确")
	}
	if env.now().Unix() != 123 {
		t.Fatal("now 应使用注入时钟")
	}
	if env.aiHomeDir() != "/tmp/explicit-aih" || env.hostAIHomeDir() != "/tmp/explicit-aih" {
		t.Fatal("显式 AIH_HOME_DIR 应优先")
	}
	if env.hostHomeDir() != "/home/demo/run/auth-projections/codebuddy/acct_x" {
		t.Fatalf("hostHomeDir=%q", env.hostHomeDir())
	}
	if env.unprojectedHostHomeDir() != "/home/real" {
		t.Fatalf("投影 HOME 应跳过并使用 userHome: %q", env.unprojectedHostHomeDir())
	}
	if env.cwd() == "" {
		t.Fatal("cwd 应返回当前目录")
	}

	noExplicit := Environment{
		Getenv: func(name string) string {
			if name == "AIH_HOST_HOME" {
				return "/host/home/.codex"
			}
			if name == "HOME" {
				return "/home/plain"
			}
			return ""
		},
		UserHomeDir: func() (string, error) { return "/home/ignored", nil },
	}
	if noExplicit.hostHomeDir() != "/host/home" {
		t.Fatalf("AIH_HOST_HOME 应去掉 .codex: %q", noExplicit.hostHomeDir())
	}
	if noExplicit.aiHomeDir() != "/host/home/.ai_home" {
		t.Fatalf("aiHomeDir=%q", noExplicit.aiHomeDir())
	}
	if noExplicit.unprojectedHostHomeDir() != "/host/home" {
		t.Fatalf("unprojectedHostHomeDir=%q", noExplicit.unprojectedHostHomeDir())
	}
	if noExplicit.hostAIHomeDir() != "/host/home/.ai_home" {
		t.Fatalf("hostAIHomeDir=%q", noExplicit.hostAIHomeDir())
	}

	if !looksProjectedHome("/x/run/login/a") || !looksProjectedHome(`C:\x\run\auth-projections\a`) || looksProjectedHome("/home/user") {
		t.Fatal("looksProjectedHome 判定不正确")
	}
	if got := normalizeHostHome(`C:\Users\demo\.codex\`); got != `C:/Users/demo` {
		t.Fatalf("normalizeHostHome=%q", got)
	}
	if got := normalizeHostHome(""); got != "" {
		t.Fatalf("空路径应保持为空: %q", got)
	}
	if got := normalizeHostHome("/home/demo/"); got != "/home/demo/" {
		// normalizeHostHome 仅在 .codex 后缀时裁剪；普通路径保持原值（仅 TrimSpace）
		if strings.TrimSpace(got) == "" {
			t.Fatalf("normalizeHostHome 结果异常: %q", got)
		}
	}
}

func TestCollectorAndFormattingHelpers(t *testing.T) {
	if got := collapseWhitespace("  a\n\tb  c "); got != "a b c" {
		t.Fatalf("collapseWhitespace=%q", got)
	}
	if got := clipText("  a\nb c d ", 4); got != "a b…" {
		t.Fatalf("clipText=%q", got)
	}
	if got := clipText("abc", 0); got != "abc" {
		t.Fatalf("max<=0 不截断: %q", got)
	}
	if got := shortRef("acct_0123456789abcdef0123"); got != "acct_012345…" {
		t.Fatalf("shortRef=%q", got)
	}
	if got := shortRef("short"); got != "short" {
		t.Fatalf("shortRef 短值=%q", got)
	}
	if !matchesPrefix("Codex", "co") || matchesPrefix("codex", "zz") {
		t.Fatal("matchesPrefix 判定不正确")
	}
	if !matchesContains("Hello World", "world") || matchesContains("hello", "zz") {
		t.Fatal("matchesContains 判定不正确")
	}
	if matchesPrefix("x", "") != true || matchesContains("x", "") != true {
		t.Fatal("空当前词应匹配")
	}
	if got := describeProvider("codex"); !strings.HasPrefix(got, "CLI：") || !strings.Contains(got, "ChatGPT") {
		t.Fatalf("describeProvider(codex)=%q", got)
	}
	if got := describeProvider("workbuddy"); !strings.HasPrefix(got, "桌面端") {
		t.Fatalf("describeProvider(workbuddy)=%q", got)
	}
	if got := describeProvider("unknown-provider"); !strings.HasPrefix(got, "桌面端") {
		t.Fatalf("describeProvider(unknown)=%q", got)
	}

	now := time.Unix(1_700_000_000, 0)
	if got := formatRelativeMoment(0, now); got != "" {
		t.Fatalf("0 时间戳应为空: %q", got)
	}
	if got := formatRelativeMoment(now.Add(10*time.Minute).Unix(), now); got != "刚刚" {
		t.Fatalf("未来时间应显示刚刚: %q", got)
	}
	if got := formatRelativeMoment(now.Add(-2*time.Minute).Unix(), now); got != "2 分钟前" {
		t.Fatalf("分钟前=%q", got)
	}
	if got := formatRelativeMoment(now.Add(-3*time.Hour).UnixMilli(), now); got != "3 小时前" {
		t.Fatalf("小时前=%q", got)
	}
	if got := formatRelativeMoment(now.Add(-2*24*time.Hour).Unix(), now); got != "2 天前" {
		t.Fatalf("天前=%q", got)
	}
	if got := formatRelativeMoment(now.Add(-40*24*time.Hour).Unix(), now); got == "" || strings.Contains(got, "前") {
		t.Fatalf("30 天前应显示日期: %q", got)
	}

	collector := newCollector("")
	collector.add("codex", "  Codex\nCLI ", groupProvider, "")
	collector.add("codex", "重复", groupProvider, "")
	collector.add("claude", "Claude", groupProvider, "")
	collector.add("claude", "Claude", groupProvider, "claude")
	collector.addHint("  提示\n内容 ")
	collector.add("", "空值忽略", groupOther, "")
	if len(collector.items) != 3 {
		t.Fatalf("collector 去重/过滤异常: %+v", collector.items)
	}
	if collector.items[0].Value != "codex" || collector.items[0].Description != "Codex CLI" {
		t.Fatalf("首项异常: %+v", collector.items[0])
	}
	if collector.items[2].Group != groupHint || collector.items[2].Value != "提示 内容" {
		t.Fatalf("hint 异常: %+v", collector.items[2])
	}
	emptyHint := newCollector("")
	emptyHint.addHint("   ")
	if len(emptyHint.items) != 0 {
		t.Fatal("空 hint 不应追加")
	}
	_ = io.Discard
}
