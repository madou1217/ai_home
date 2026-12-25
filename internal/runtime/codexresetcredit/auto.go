package codexresetcredit

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"sync"
	"time"
)

const (
	// DefaultAutoLeadMinutes 是账号未显式配置时的保护窗口：到期前 10 分钟使用。
	DefaultAutoLeadMinutes = 10
	MinAutoLeadMinutes     = 1
	// MaxAutoLeadMinutes 上限 24 小时，避免把「提前量」配成永不触发/过度提前。
	MaxAutoLeadMinutes  = 24 * 60
	DefaultAutoInterval = 30 * time.Second
	autoRunTimeout      = 2 * time.Minute
)

// AutoResetSummary 是一次自动重置扫描的结果计数。
type AutoResetSummary struct {
	Checked  int `json:"checked"`
	Consumed int `json:"consumed"`
	Waiting  int `json:"waiting"`
	Skipped  int `json:"skipped"`
	Failed   int `json:"failed"`
}

// NormalizeAutoLeadMinutes 校验并归一化提前分钟数；0 表示使用默认值。
func NormalizeAutoLeadMinutes(value int) (int, error) {
	if value == 0 {
		return DefaultAutoLeadMinutes, nil
	}
	if value < MinAutoLeadMinutes || value > MaxAutoLeadMinutes {
		return 0, newCodedError("codex_reset_auto_invalid_lead", "提前时间必须在 1-1440 分钟之间", http.StatusBadRequest)
	}
	return value, nil
}

// GetAutoSettings 读取账号的自动重置设置；没有记录时返回默认（关闭、10 分钟）。
func (s *Service) GetAutoSettings(ctx context.Context, accountRef string) (*AutoSettings, error) {
	if s == nil {
		return nil, newCodedError("codex_reset_service_unavailable", "Codex 重置服务不可用", http.StatusServiceUnavailable)
	}
	return loadAutoSettings(ctx, s.aiHomeDir, accountRef)
}

// SetAutoSettings 保存账号的自动重置开关与提前分钟数。
func (s *Service) SetAutoSettings(
	ctx context.Context,
	accountRef string,
	enabled bool,
	leadMinutes int,
) (*AutoSettings, error) {
	if s == nil {
		return nil, newCodedError("codex_reset_service_unavailable", "Codex 重置服务不可用", http.StatusServiceUnavailable)
	}
	lead, err := NormalizeAutoLeadMinutes(leadMinutes)
	if err != nil {
		return nil, err
	}
	return saveAutoSettings(ctx, s.aiHomeDir, accountRef, enabled, lead, s.now().UnixMilli())
}

// RunAutoResetOnce 对所有已启用自动重置的账号执行一次扫描。
func (s *Service) RunAutoResetOnce(ctx context.Context) (AutoResetSummary, error) {
	var summary AutoResetSummary
	if s == nil {
		return summary, newCodedError("codex_reset_service_unavailable", "Codex 重置服务不可用", http.StatusServiceUnavailable)
	}
	enabled, err := listEnabledAutoSettings(ctx, s.aiHomeDir)
	if err != nil {
		return summary, err
	}
	for _, settings := range enabled {
		if err := ctx.Err(); err != nil {
			return summary, err
		}
		summary.Checked++
		s.runAutoForAccount(ctx, settings, &summary)
	}
	return summary, nil
}

// RunAutoResetForAccount 对单个账号执行一次自动重置判定（用于手动触发与验证）。
func (s *Service) RunAutoResetForAccount(ctx context.Context, accountRef string) (AutoResetSummary, error) {
	summary := AutoResetSummary{Checked: 1}
	if s == nil {
		return summary, newCodedError("codex_reset_service_unavailable", "Codex 重置服务不可用", http.StatusServiceUnavailable)
	}
	settings, err := loadAutoSettings(ctx, s.aiHomeDir, accountRef)
	if err != nil {
		return summary, err
	}
	if !settings.Enabled {
		summary.Skipped++
		return summary, nil
	}
	s.runAutoForAccount(ctx, *settings, &summary)
	return summary, nil
}

// runAutoForAccount 是单账号的判定与消费逻辑。
//
// 可靠性要点：
//   - 只消费「可用的、有到期时间、且到期时间落在 (now, now+lead] 窗口内」的最早到期卡；
//   - 有进行中的操作（或 unknown 需要核对）时不重复发起；
//   - 操作 ID 由账号+卡+到期时间确定性派生，重试/崩溃后用同一 ID 重放，服务端幂等，
//     不会重复消费；
//   - 库存版本不符（别人先消费）时本次记失败，下一轮重新拉取。
func (s *Service) runAutoForAccount(ctx context.Context, settings AutoSettings, summary *AutoResetSummary) {
	ref := settings.AccountRef
	nowMS := s.now().UnixMilli()
	leadMinutes := settings.LeadMinutes
	if leadMinutes <= 0 {
		leadMinutes = DefaultAutoLeadMinutes
	}
	leadMS := int64(leadMinutes) * 60_000

	list, err := s.List(ctx, ref)
	if err != nil {
		_ = recordAutoRun(ctx, s.aiHomeDir, ref, "error", err.Error(), "", nowMS)
		summary.Failed++
		return
	}
	// unknown 操作先用原幂等键向官方核对，避免它长期占住 active 位。
	if list.ActiveOperation != nil && list.ActiveOperation.Status == "unknown" {
		if _, reconErr := s.Reconcile(ctx, ref, list.ActiveOperation.OperationID); reconErr == nil {
			if refreshed, refreshErr := s.List(ctx, ref); refreshErr == nil {
				list = refreshed
			}
		}
	}
	if list.ActiveOperation != nil {
		_ = recordAutoRun(ctx, s.aiHomeDir, ref, "in_progress", "", "", nowMS)
		summary.Skipped++
		return
	}
	credit := earliestExpiringAvailable(list.Credits)
	if credit == nil {
		_ = recordAutoRun(ctx, s.aiHomeDir, ref, "idle", "", "", nowMS)
		summary.Waiting++
		return
	}
	remaining := *credit.ExpiresAt - nowMS
	switch {
	case remaining <= 0:
		_ = recordAutoRun(ctx, s.aiHomeDir, ref, "expired", "", credit.CreditID, nowMS)
		summary.Skipped++
		return
	case remaining > leadMS:
		_ = recordAutoRun(ctx, s.aiHomeDir, ref, "waiting", "", credit.CreditID, nowMS)
		summary.Waiting++
		return
	}
	operationID := autoOperationID(ref, credit.CreditID, *credit.ExpiresAt)
	envelope, consumeErr := s.Consume(ctx, ref, operationID, list.InventoryVersion)
	if consumeErr != nil {
		_ = recordAutoRun(ctx, s.aiHomeDir, ref, "error", consumeErr.Error(), credit.CreditID, nowMS)
		summary.Failed++
		return
	}
	if isConfirmedReset(envelope) {
		_ = recordAutoRun(ctx, s.aiHomeDir, ref, "consumed", "", credit.CreditID, nowMS)
		summary.Consumed++
		return
	}
	status := ""
	if envelope != nil && envelope.Operation != nil {
		status = envelope.Operation.Status
	}
	_ = recordAutoRun(ctx, s.aiHomeDir, ref, "pending:"+status, "", credit.CreditID, nowMS)
	summary.Skipped++
}

// earliestExpiringAvailable 返回最早到期的可用卡；没有带到期时间的可用卡时返回 nil。
func earliestExpiringAvailable(credits []CreditRecord) *CreditRecord {
	var picked *CreditRecord
	for index := range credits {
		credit := &credits[index]
		if credit.Status != "available" || credit.ExpiresAt == nil {
			continue
		}
		if picked == nil || *credit.ExpiresAt < *picked.ExpiresAt {
			picked = credit
		}
	}
	return picked
}

// autoOperationID 由账号+卡+到期时间确定性派生 UUID 形状的操作 ID。
func autoOperationID(accountRef string, creditID string, expiresAt int64) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("aih-auto-reset:%s:%s:%d", accountRef, creditID, expiresAt)))
	hexed := hex.EncodeToString(sum[:16])
	variant := "89ab"[hexed[16]&3]
	return hexed[0:8] + "-" + hexed[8:12] + "-4" + hexed[13:16] + "-" +
		string(variant) + hexed[17:20] + "-" + hexed[20:32]
}

// AutoScheduler 周期性地对已启用自动重置的账号执行一次扫描。
type AutoScheduler struct {
	service  *Service
	interval time.Duration
	logger   func(string)
	stop     chan struct{}
	done     chan struct{}
	startNow sync.Once
	stopNow  sync.Once
}

// NewAutoScheduler 创建自动重置调度器；interval<=0 使用默认 30 秒。
func NewAutoScheduler(service *Service, interval time.Duration, logger func(string)) *AutoScheduler {
	if interval <= 0 {
		interval = DefaultAutoInterval
	}
	return &AutoScheduler{
		service:  service,
		interval: interval,
		logger:   logger,
		stop:     make(chan struct{}),
		done:     make(chan struct{}),
	}
}

// Start 启动后台循环（幂等）。
func (scheduler *AutoScheduler) Start() {
	if scheduler == nil || scheduler.service == nil {
		return
	}
	scheduler.startNow.Do(func() { go scheduler.loop() })
}

// Stop 停止后台循环并等待退出（幂等）。
func (scheduler *AutoScheduler) Stop() {
	if scheduler == nil {
		return
	}
	scheduler.stopNow.Do(func() {
		close(scheduler.stop)
		<-scheduler.done
	})
}

func (scheduler *AutoScheduler) loop() {
	defer close(scheduler.done)
	scheduler.runOnce()
	ticker := time.NewTicker(scheduler.interval)
	defer ticker.Stop()
	for {
		select {
		case <-scheduler.stop:
			return
		case <-ticker.C:
			scheduler.runOnce()
		}
	}
}

func (scheduler *AutoScheduler) runOnce() {
	ctx, cancel := context.WithTimeout(context.Background(), autoRunTimeout)
	defer cancel()
	summary, err := scheduler.service.RunAutoResetOnce(ctx)
	if err != nil {
		if scheduler.logger != nil {
			scheduler.logger("codex auto reset failed: " + err.Error())
		}
		return
	}
	if scheduler.logger != nil && (summary.Consumed > 0 || summary.Failed > 0) {
		scheduler.logger(fmt.Sprintf(
			"codex auto reset: checked=%d consumed=%d waiting=%d skipped=%d failed=%d",
			summary.Checked, summary.Consumed, summary.Waiting, summary.Skipped, summary.Failed,
		))
	}
}
