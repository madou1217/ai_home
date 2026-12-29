package managementops

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeCBUsageLine(t *testing.T, p string, entry map[string]any) {
	t.Helper()
	raw, err := json.Marshal(entry)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	_, _ = f.Write(append(raw, '\n'))
	_ = f.Close()
}

func TestCodebuddyFunctionCallAndModelUsageLinesRecordedAndDedupedByMessageID(t *testing.T) {
	ctx := context.Background()
	hostHome := t.TempDir()
	aiHome := t.TempDir()
	dir := filepath.Join(hostHome, ".codebuddy", "projects", "proj")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	sid := "cb-ptc-session-1"
	p := filepath.Join(dir, sid+".jsonl")
	baseTS := time.Now().Add(-time.Hour).UnixMilli()

	// 模拟真实 PTC/工具模式：15 次独立模型调用（function_call 携带 rawUsage、messageId 全不同、prompt_tokens 递增），
	// 外加 1 条回合最终文本 message/assistant（独立 messageId），以及 2 条与 function_call 共享 messageId 的 model-usage 重复行。
	wantTotal := int64(0)
	for i := 0; i < 15; i++ {
		msgID := fmt.Sprintf("msg-fc-%d", i)
		prompt := 10000 + i*2500
		comp := 200 + i*5
		cacheHit := 8000 + i*2000
		wantTotal += int64(prompt + comp)
		writeCBUsageLine(t, p, map[string]any{
			"type": "function_call", "id": fmt.Sprintf("row-fc-%d", i), "sessionId": sid,
			"timestamp": baseTS + int64(i)*1000, "name": "Bash", "cwd": "/repo",
			"providerData": map[string]any{
				"messageId": msgID, "model": "deepseek-v4.1-flash",
				"rawUsage": map[string]any{
					"prompt_tokens": prompt, "completion_tokens": comp, "prompt_cache_hit_tokens": cacheHit,
				},
			},
		})
	}
	// 两条重复形态（与 fc 0 和 fc 5 共享 messageId，数值也相同）
	for _, k := range []int{0, 5} {
		msgID := fmt.Sprintf("msg-fc-%d", k)
		prompt := 10000 + k*2500
		comp := 200 + k*5
		cacheHit := 8000 + k*2000
		writeCBUsageLine(t, p, map[string]any{
			"type": "model-usage", "id": fmt.Sprintf("row-mu-dup-%d", k), "sessionId": sid,
			"timestamp": baseTS + int64(k)*1000 + 50, "cwd": "/repo",
			"providerData": map[string]any{
				"messageId": msgID, "model": "deepseek-v4.1-flash",
				"rawUsage": map[string]any{
					"prompt_tokens": prompt, "completion_tokens": comp, "prompt_cache_hit_tokens": cacheHit,
				},
			},
		})
	}
	// 回合最终文本 message/assistant（独立 messageId）
	msgLast := "msg-final-text"
	lastPrompt, lastComp := 160000, 900
	wantTotal += int64(lastPrompt + lastComp)
	writeCBUsageLine(t, p, map[string]any{
		"type": "message", "role": "assistant", "id": "row-final", "sessionId": sid,
		"timestamp": baseTS + 60000, "cwd": "/repo",
		"providerData": map[string]any{
			"messageId": msgLast, "model": "deepseek-v4.1-flash",
			"rawUsage": map[string]any{
				"prompt_tokens": lastPrompt, "completion_tokens": lastComp, "prompt_cache_hit_tokens": 158000,
			},
		},
	})

	store, err := NewUsageStore(ctx, filepath.Join(aiHome, "aih.db"), []string{"codebuddy"}, time.Now)
	if err != nil {
		t.Fatalf("NewUsageStore: %v", err)
	}
	defer func() { _ = store.Close() }()

	if _, err := ScanModelUsageSources(ctx, ScanUsageOptions{
		AIHomeDir: aiHome, HostHomeDir: hostHome, Store: store, Providers: []string{"codebuddy"},
	}); err != nil {
		t.Fatalf("scan1: %v", err)
	}
	var rows int
	var sumTotal int64
	_ = store.DB().QueryRowContext(ctx, "SELECT COUNT(*), COALESCE(SUM(total_tokens),0) FROM model_usage_records WHERE provider='codebuddy' AND session_id=? AND source_kind='session_jsonl'", sid).Scan(&rows, &sumTotal)
	// 期望 15(fc) + 1(message) = 16 行（2 条重复 model-usage 被去重，旧代码只会有 1 行 message/assistant！）。
	if rows != 16 || sumTotal != wantTotal {
		t.Fatalf("after scan1 rows=%d sumTotal=%d, want 16 rows and sum=%d (漏掉 function_call 或重复计 model-usage)", rows, sumTotal, wantTotal)
	}

	// 追加 3 条新 function_call（增量扫描）+ 重叠历史，验证跨批次不重复。
	for i := 15; i < 18; i++ {
		prompt := 10000 + i*2500
		comp := 200 + i*5
		wantTotal += int64(prompt + comp)
		writeCBUsageLine(t, p, map[string]any{
			"type": "function_call", "id": fmt.Sprintf("row-fc-%d", i), "sessionId": sid,
			"timestamp": baseTS + 70000 + int64(i)*100, "cwd": "/repo",
			"providerData": map[string]any{
				"messageId": fmt.Sprintf("msg-fc-%d", i), "model": "deepseek-v4.1-flash",
				"rawUsage": map[string]any{"prompt_tokens": prompt, "completion_tokens": comp, "prompt_cache_hit_tokens": 9000},
			},
		})
	}
	if _, err := ScanModelUsageSources(ctx, ScanUsageOptions{
		AIHomeDir: aiHome, HostHomeDir: hostHome, Store: store, Providers: []string{"codebuddy"},
	}); err != nil {
		t.Fatalf("scan2: %v", err)
	}
	_ = store.DB().QueryRowContext(ctx, "SELECT COUNT(*), COALESCE(SUM(total_tokens),0) FROM model_usage_records WHERE provider='codebuddy' AND session_id=? AND source_kind='session_jsonl'", sid).Scan(&rows, &sumTotal)
	if rows != 19 {
		t.Fatalf("after incremental scan rows=%d, want 19 (跨批次重复或漏记)", rows)
	}
}
