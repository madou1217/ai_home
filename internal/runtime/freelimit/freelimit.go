// Package freelimit 记录 Provider 账号的免费额度用尽事实（until + 原因）。
//
// 免费层（如 OpenCode zen 的 -free 模型）按账号配额；上游 429 FreeUsageLimitError
// 不进本机网关，所以由 CLI 会话侧在输出里识别后落一条宿主级记录：裸启动选号据此
// 跳过已受限账号，`aih opencode --dry-run` 也能看到恢复时间。
package freelimit

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	dirName = "free-limits"
	// DefaultCooldown 是识别到 429 时的保守恢复时间：实测上游 Retry-After 约 62–74 分钟。
	DefaultCooldown = 70 * time.Minute
)

// Entry 是一个账号的免费额度受限记录。
type Entry struct {
	Until  int64  `json:"until"`
	Reason string `json:"reason,omitempty"`
	At     int64  `json:"at"`
}

// 检测标记：上游 429 的两条稳定文案（CLI 与 API 响应）。
var markers = []string{
	"free usage limit reached",
	"freeusagelimiterror",
	// TUI 的展示文案与 API 不同（例如 "You've used today's free messages."）。
	"used today's free messages",
}

// Detects 报告一段输出是否包含免费额度用尽信号。
func Detects(text string) bool {
	lower := strings.ToLower(text)
	for _, marker := range markers {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func path(home, provider, accountRef string) string {
	return filepath.Join(home, "run", dirName, provider+"-"+accountRef+".json")
}

// Record 写入受限记录（同一账号只保留最新一代）。
func Record(home, provider, accountRef string, until time.Time, reason string) error {
	if strings.TrimSpace(home) == "" || strings.TrimSpace(accountRef) == "" {
		return nil
	}
	entry := Entry{Until: until.UnixMilli(), Reason: strings.TrimSpace(reason), At: time.Now().UnixMilli()}
	encoded, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	target := path(home, provider, accountRef)
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	temporary, err := os.CreateTemp(filepath.Dir(target), ".free-limit-")
	if err != nil {
		return err
	}
	name := temporary.Name()
	defer os.Remove(name)
	if err := temporary.Chmod(0o600); err == nil {
		_, err = temporary.Write(append(encoded, '\n'))
	}
	err = firstErr(err, temporary.Close())
	if err != nil {
		return err
	}
	return os.Rename(name, target)
}

// Clear 删除该账号的受限记录（会话成功启动说明额度已恢复）。
func Clear(home, provider, accountRef string) error {
	if strings.TrimSpace(home) == "" || strings.TrimSpace(accountRef) == "" {
		return nil
	}
	err := os.Remove(path(home, provider, accountRef))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// Lookup 返回该账号尚未到期的受限记录。
func Lookup(home, provider, accountRef string, now time.Time) (time.Time, string, bool) {
	if strings.TrimSpace(home) == "" || strings.TrimSpace(accountRef) == "" {
		return time.Time{}, "", false
	}
	raw, err := os.ReadFile(path(home, provider, accountRef))
	if err != nil || len(raw) == 0 || len(raw) > 64*1024 {
		return time.Time{}, "", false
	}
	var entry Entry
	if json.Unmarshal(raw, &entry) != nil {
		return time.Time{}, "", false
	}
	until := time.UnixMilli(entry.Until)
	if !until.After(now) {
		return time.Time{}, "", false
	}
	return until, entry.Reason, true
}

func firstErr(left, right error) error {
	if left != nil {
		return left
	}
	return right
}
