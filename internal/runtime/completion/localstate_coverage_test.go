package completion

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/madou1217/ai_home/application/clipboard"
	"github.com/madou1217/ai_home/internal/adapters/clipboardstore"
	"github.com/madou1217/ai_home/internal/runtime/persistent"
)

func TestClipboardCandidatesFromStore(t *testing.T) {
	if got := listClipboardCandidates("", ""); got != nil {
		t.Fatalf("空 home 应返回 nil: %+v", got)
	}
	if resolveClipboardDBHome("", "") != "" {
		t.Fatal("空路径应解析为空")
	}
	home := t.TempDir()
	if got := resolveClipboardDBHome(home, ""); got != "" {
		t.Fatalf("没有数据库时不应返回 home: %q", got)
	}
	ctx := context.Background()
	store, err := clipboardstore.Open(ctx, home)
	if err != nil {
		t.Fatalf("open clipboard store: %v", err)
	}
	now := time.Now().UnixMilli()
	items := []clipboard.Item{
		{
			ID:           "abcdef1234567890",
			SHA256:       strings.Repeat("a", 64),
			Kind:         clipboard.KindText,
			Text:         "hello world",
			Preview:      "hello\n  world",
			CreatedAtMs:  now - 1000,
			LastSeenAtMs: now - 1000,
		},
		{
			ID:           "12345678",
			SHA256:       strings.Repeat("b", 64),
			Kind:         clipboard.KindImage,
			Preview:      "",
			ByteSize:     10,
			CreatedAtMs:  now,
			LastSeenAtMs: now,
		},
	}
	for _, item := range items {
		if _, _, err := store.UpsertItem(ctx, item); err != nil {
			_ = store.Close()
			t.Fatalf("upsert item: %v", err)
		}
	}
	_ = store.Close()
	if got := resolveClipboardDBHome("", home); got != home {
		t.Fatalf("应回落到 hostAIHome: %q", got)
	}
	choices := listClipboardCandidates(home, "")
	if len(choices) != 2 {
		t.Fatalf("候选数=%d %+v", len(choices), choices)
	}
	if choices[0].Value != "12345678" || !strings.Contains(choices[0].Description, "image") {
		t.Fatalf("空预览应回落 kind: %+v", choices[0])
	}
	if choices[1].Value != "abcdef12" || !strings.Contains(choices[1].Description, "hello world") {
		t.Fatalf("文本候选=%+v", choices[1])
	}
}

func TestPersistentSessionNameHelpers(t *testing.T) {
	if got := basenameOf("  /a/b/c/  "); got != "c" {
		t.Fatalf("basenameOf=%q", got)
	}
	if got := basenameOf("///"); got != "" {
		t.Fatalf("全斜杠应返回空: %q", got)
	}
	if got := basenameOf("  "); got != "" {
		t.Fatalf("空白应返回空: %q", got)
	}
	if got := trimTrailingSlashes("/a/b///"); got != "/a/b" {
		t.Fatalf("trimTrailingSlashes=%q", got)
	}
}

func TestListPersistentSessionNames(t *testing.T) {
	home := t.TempDir()
	if got := listPersistentSessionNames(Environment{}, "", "", ""); got != nil {
		t.Fatalf("空 aiHome 应返回 nil: %+v", got)
	}
	registryDir := home + "/run/persistent-sessions"
	entries := map[string]string{
		"a.json": `{"provider":"codex","runtimeScope":"gateway","gateway":true,"socket":"tmux-1","session":"sess-a","cwd":"/work/proj/","nativeSessionId":"native-a","updatedAt":2000,"createdAt":1000}`,
		"b.json": `{"provider":"claude","accountRef":"acct_0123456789abcdef0123","runtimeScope":"acct_0123456789abcdef0123","socket":"tmux-2","session":"sess-b","cwd":"/work/other","updatedAt":1500,"createdAt":500}`,
		"c.json": `{"provider":"codex","unrecoverable":"dead","session":"bad"}`,
		"d.json": `{"provider":"codex","runtimeScope":"wrong","gateway":true,"socket":"s","session":"skip-a"}`,
		"e.json": `{"provider":"codex","accountRef":"bad-ref","runtimeScope":"bad-ref","socket":"s","session":"skip-b"}`,
		"f.json": `{"provider":"","runtimeScope":"gateway","gateway":true,"socket":"s","session":"skip-c"}`,
		"g.json": `{"provider":"codex","runtimeScope":"gateway","gateway":true,"socket":"s","session":"bad/session"}`,
		"h.json": `{"provider":"codex","runtimeScope":"gateway","gateway":true,"socket":"bad socket","session":"ok"}`,
	}
	for name, content := range entries {
		if err := writeTestFile(registryDir, name, content); err != nil {
			t.Fatal(err)
		}
	}
	cachePath := persistent.SessionCachePath(home)
	cacheDir := cachePath[:strings.LastIndex(cachePath, "/")]
	cacheJSON := `{"at":1700000000000,"rows":[` +
		`{"name":"sess-b","title":"缓存标题","provider":"claude","projectPath":"/work/other","live":true,"createdAt":400,"updatedAt":3000},` +
		`{"name":"sess-c","title":"","provider":"codex","projectPath":"/work/orphan/proj/","live":false,"createdAt":0,"updatedAt":0}` +
		`]}`
	if err := writeTestFile(cacheDir, cachePath[strings.LastIndex(cachePath, "/")+1:], cacheJSON); err != nil {
		t.Fatal(err)
	}
	now := time.UnixMilli(1700000000000).Add(5 * time.Minute)
	env := Environment{
		Getenv:      func(string) string { return "" },
		UserHomeDir: func() (string, error) { return t.TempDir(), nil },
		Now:         func() time.Time { return now },
	}
	rows := listPersistentSessionNames(env, home, t.TempDir(), "/work/other/")
	if len(rows) == 0 {
		t.Fatal("应生成会话候选")
	}
	byName := make(map[string]persistentChoice, len(rows))
	for _, row := range rows {
		byName[row.Name] = row
	}
	for _, skipped := range []string{"bad", "skip-a", "skip-b", "skip-c", "ok"} {
		if _, exists := byName[skipped]; exists {
			t.Fatalf("非法注册项 %q 不应出现", skipped)
		}
	}
	rowA, ok := byName["sess-a"]
	if !ok || rowA.Title != "proj" || rowA.Provider != "codex" {
		t.Fatalf("sess-a=%+v ok=%v", rowA, ok)
	}
	rowB, ok := byName["sess-b"]
	if !ok || rowB.Title != "缓存标题" || !rowB.Here || !rowB.Live || rowB.UpdatedAt != 3000 || rowB.CreatedAt != 500 {
		t.Fatalf("sess-b=%+v ok=%v", rowB, ok)
	}
	rowC, ok := byName["sess-c"]
	if !ok || rowC.Title != "proj" || rowC.Provider != "codex" {
		t.Fatalf("sess-c=%+v ok=%v", rowC, ok)
	}
	project, ok := byName["/work/other"]
	if !ok || project.Title != "项目 · 2 个会话" {
		t.Fatalf("项目汇总行=%+v ok=%v", project, ok)
	}
	for index, row := range rows {
		if index > 0 && row.Here && !rows[index-1].Here {
			t.Fatalf("当前目录会话应排在非当前目录之前: %+v", rows)
		}
	}
	if !rowB.Here || rowA.Here {
		t.Fatalf("Here 标记不正确: sess-b=%+v sess-a=%+v", rowB, rowA)
	}
}
