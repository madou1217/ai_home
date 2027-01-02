package egress

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// DefaultRestartHandoffTTL 是服务重启交接标记的最长有效期。必须覆盖
// 优雅关闭排空（最长约 42s）与新进程启动装配窗口。
const DefaultRestartHandoffTTL = 3 * time.Minute

const restartHandoffFile = "restart-handoff.json"

type restartHandoff struct {
	ExpiresAt int64 `json:"expiresAt"`
}

// WriteRestartHandoff 在 `aih server restart` 触发重启前写入交接标记。
// 旧服务关闭时看到未过期标记会保留出口池内核与车道监听，新服务启动后
// 直接接管它，避免重启窗口内运行中的 CLI 会话拿到 ECONNREFUSED。
func WriteRestartHandoff(aiHomeDir string, ttl time.Duration) error {
	home := strings.TrimSpace(aiHomeDir)
	if home == "" {
		return errors.New("egress_pool_handoff_home_required")
	}
	if ttl <= 0 {
		ttl = DefaultRestartHandoffTTL
	}
	raw, err := json.Marshal(restartHandoff{ExpiresAt: time.Now().Add(ttl).UnixMilli()})
	if err != nil {
		return err
	}
	return writePoolFileAtomic(home, restartHandoffFile, append(raw, '\n'))
}

// ClearRestartHandoff 删除交接标记；stop/start 与接管完成后都应清理，
// 避免陈旧标记让之后真正的停止跳过释放内核。
func ClearRestartHandoff(aiHomeDir string) error {
	home := strings.TrimSpace(aiHomeDir)
	if home == "" {
		return nil
	}
	err := os.Remove(filepath.Join(home, "run", "egress-pool", restartHandoffFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func restartHandoffRequested(aiHomeDir string, now time.Time) bool {
	home := strings.TrimSpace(aiHomeDir)
	if home == "" {
		return false
	}
	raw, err := os.ReadFile(filepath.Join(home, "run", "egress-pool", restartHandoffFile))
	if err != nil || len(raw) == 0 || len(raw) > 4096 {
		return false
	}
	var marker restartHandoff
	if json.Unmarshal(raw, &marker) != nil {
		return false
	}
	return marker.ExpiresAt > now.UnixMilli()
}
