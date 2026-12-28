import { useEffect, useMemo, useState } from 'react';
import { Timeline, Tag, Spin, Empty, Typography, Button, Segmented } from 'antd';
import { ReloadOutlined, ThunderboltOutlined, CheckCircleOutlined, ClockCircleOutlined, EyeOutlined } from '@ant-design/icons';
import type { Account } from '@/types';
import { accountsAPI } from '@/services/api';
import {
  normalizeQuotaResetEvents,
  type AgyResetGroupKey,
  type AgyWindowFilterKey,
  type QuotaResetEvent
} from './quota-reset-history-model';
import './account-overlays.css';

export type { QuotaResetEvent };

const { Text } = Typography;

interface AccountQuotaResetHistoryPanelProps {
  account: Account | null;
  /** 面板可见性由外层控制（重置弹窗的 Tab 激活状态）。 */
  active: boolean;
}

function formatTime(timestampMs: number): string {
  if (!timestampMs) return '';
  const date = new Date(timestampMs);
  const Y = date.getFullYear();
  const M = String(date.getMonth() + 1).padStart(2, '0');
  const D = String(date.getDate()).padStart(2, '0');
  const h = String(date.getHours()).padStart(2, '0');
  const m = String(date.getMinutes()).padStart(2, '0');
  return `${Y}-${M}-${D} ${h}:${m}`;
}

function formatPct(val: number | null | undefined): string {
  if (val === null || val === undefined || !Number.isFinite(Number(val))) return '未知';
  const rounded = Math.round(Number(val) * 100) / 100;
  return `${rounded}%`;
}

function formatDuration(ms: number): string {
  if (!ms || ms <= 0) return '';
  const totalMinutes = Math.round(ms / 60000);
  const days = Math.floor(totalMinutes / (24 * 60));
  const hours = Math.floor((totalMinutes % (24 * 60)) / 60);
  const minutes = totalMinutes % 60;
  const parts = [];
  if (days > 0) parts.push(`${days}天`);
  if (hours > 0) parts.push(`${hours}小时`);
  if (minutes > 0 && days === 0) parts.push(`${minutes}分钟`);
  return parts.join('') || '1分钟内';
}

export function AccountQuotaResetHistoryPanel({
  account,
  active
}: AccountQuotaResetHistoryPanelProps) {
  const [loading, setLoading] = useState(false);
  const [events, setEvents] = useState<QuotaResetEvent[]>([]);
  const [groupFilter, setGroupFilter] = useState<AgyResetGroupKey>('all');
  const [windowFilter, setWindowFilter] = useState<AgyWindowFilterKey>('all');

  const isAgy = (account?.provider || '').trim().toLowerCase() === 'agy';

  const fetchEvents = async () => {
    if (!account) return;
    setLoading(true);
    try {
      const res = await accountsAPI.getQuotaResetEvents(account.provider, account.accountRef, 100);
      if (res && res.ok && Array.isArray(res.events)) {
        setEvents(res.events);
      } else {
        setEvents([]);
      }
    } catch (_error) {
      setEvents([]);
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    setGroupFilter('all');
    setWindowFilter('all');
    if (active && account) {
      void fetchEvents();
    } else {
      setEvents([]);
    }
  }, [active, account?.provider, account?.accountRef]);

  const normalizedEvents = useMemo(
    () => normalizeQuotaResetEvents(account?.provider || '', events),
    [account?.provider, events]
  );

  const groupCounts = useMemo(() => {
    const counts = { gemini: 0, claude_gpt: 0 };
    if (!isAgy) return counts;
    for (const event of normalizedEvents) {
      if (event.groupKey === 'claude_gpt') counts.claude_gpt += 1;
      else if (event.groupKey === 'gemini') counts.gemini += 1;
    }
    return counts;
  }, [isAgy, normalizedEvents]);

  const poolFilteredEvents = useMemo(() => {
    if (!isAgy || groupFilter === 'all') return normalizedEvents;
    return normalizedEvents.filter((event) => event.groupKey === groupFilter);
  }, [isAgy, groupFilter, normalizedEvents]);

  const windowCounts = useMemo(() => {
    const counts = { h5: 0, week: 0 };
    if (!isAgy) return counts;
    for (const event of poolFilteredEvents) {
      if (event.windowKey === 'week') counts.week += 1;
      else counts.h5 += 1;
    }
    return counts;
  }, [isAgy, poolFilteredEvents]);

  const filteredEvents = useMemo(() => {
    if (!isAgy || windowFilter === 'all') return poolFilteredEvents;
    return poolFilteredEvents.filter((event) => event.windowKey === windowFilter);
  }, [isAgy, windowFilter, poolFilteredEvents]);

  const emptyDescription = (() => {
    if (!isAgy || (groupFilter === 'all' && windowFilter === 'all')) return '暂无配额重置记录';
    const parts: string[] = [];
    if (groupFilter !== 'all') parts.push(groupFilter === 'claude_gpt' ? 'Claude & GPT 模型池' : 'Gemini 模型池');
    if (windowFilter !== 'all') parts.push(windowFilter === 'week' ? 'Weekly' : '5h');
    return `暂无 ${parts.join(' · ')} 重置记录`;
  })();

  return (
    <div className="quota-reset-history">
      <div className="quota-reset-history__toolbar">
        <Text type="secondary">
          {isAgy
            ? '按模型池（Gemini / Claude & GPT）与重置窗口聚合记录；按发生时间倒序。'
            : '只记录检测到的重置事件；按发生时间倒序。'}
        </Text>
        <Button size="small" icon={<ReloadOutlined />} loading={loading} onClick={() => void fetchEvents()}>
          刷新
        </Button>
      </div>
      {isAgy ? (
        <div className="quota-reset-history__filters">
          <Segmented
            size="small"
            value={groupFilter}
            onChange={(value) => setGroupFilter(value as AgyResetGroupKey)}
            options={[
              { label: `全部 (${normalizedEvents.length})`, value: 'all' },
              { label: `Gemini (${groupCounts.gemini})`, value: 'gemini' },
              { label: `Claude & GPT (${groupCounts.claude_gpt})`, value: 'claude_gpt' }
            ]}
          />
          <Segmented
            size="small"
            value={windowFilter}
            onChange={(value) => setWindowFilter(value as AgyWindowFilterKey)}
            options={[
              { label: '全部窗口', value: 'all' },
              { label: `5h (${windowCounts.h5})`, value: '5h' },
              { label: `Weekly (${windowCounts.week})`, value: 'week' }
            ]}
          />
        </div>
      ) : null}
      <Spin spinning={loading}>
        <div className="quota-reset-history-scroll">
          {filteredEvents.length === 0 ? (
            <Empty description={emptyDescription} image={Empty.PRESENTED_IMAGE_SIMPLE} />
          ) : (
            <Timeline
              items={filteredEvents.map((event) => {
                const isUpgrade = event.classification === 'plan_upgrade' || (event.cause && event.cause.startsWith('upgrade:'));
                const isEarly = !isUpgrade && (event.classification === 'early_inferred' || event.eventKind === 'replenishment');

                const tagColor = isUpgrade ? 'purple' : (isEarly ? 'blue' : 'green');
                const tagLabel = isUpgrade ? '套餐升级重置' : (isEarly ? '提前回血重置' : '自然周期重置');
                const icon = isUpgrade
                  ? <ThunderboltOutlined className="quota-reset-dot--upgrade" />
                  : (isEarly ? <ThunderboltOutlined className="quota-reset-dot--early" /> : <CheckCircleOutlined className="quota-reset-dot--natural" />);
                const resetTimeMs = event.occurredAtMs || event.detectedAtMs;

                return {
                  color: isUpgrade ? 'purple' : (isEarly ? 'blue' : 'green'),
                  dot: icon,
                  children: (
                    <div className="quota-reset-event">
                      <div className="quota-reset-event-head">
                        <Tag color={tagColor}>{tagLabel}</Tag>
                        {isAgy && event.groupLabel ? (
                          <Tag color={event.groupKey === 'claude_gpt' ? 'gold' : 'geekblue'}>
                            {event.groupLabel}
                          </Tag>
                        ) : null}
                        {event.windowBadge ? <Tag>{event.windowBadge}</Tag> : null}
                        <span className="quota-reset-event-time">{formatTime(resetTimeMs)}</span>
                      </div>
                      <div className="quota-reset-event-delta">
                        <span className="hud-label">用量变化</span>
                        <span className="hud-display quota-reset-event-from">
                          {formatPct(event.previousRemainingPct)}
                        </span>
                        <span className="quota-reset-event-arrow" aria-hidden="true">➔</span>
                        <span className="hud-display quota-reset-event-to">
                          {formatPct(event.currentRemainingPct)}
                        </span>
                      </div>
                      {isUpgrade ? (
                        <div className="quota-reset-event-meta">
                          <Text type="secondary">
                            ✨ 账号套餐升级生效：{event.previousPlanType ? event.previousPlanType.toUpperCase() : 'FREE'} ➔ {event.currentPlanType ? event.currentPlanType.toUpperCase() : 'PRO'} (额度窗口重置回满)
                          </Text>
                        </div>
                      ) : null}
                      {event.exhaustedAtMs ? (
                        <div className="quota-reset-event-meta">
                          <Text type="secondary">
                            <ClockCircleOutlined />
                            耗尽时间点：<Text strong>{formatTime(event.exhaustedAtMs)}</Text>
                            {resetTimeMs > event.exhaustedAtMs ? (
                              <span> (耗尽后经历了 {formatDuration(resetTimeMs - event.exhaustedAtMs)} 恢复)</span>
                            ) : null}
                          </Text>
                        </div>
                      ) : null}
                      {!isEarly && event.detectedAtMs > resetTimeMs + 60000 ? (
                        <div className="quota-reset-event-meta">
                          <Text type="secondary">
                            <EyeOutlined />
                            系统观测同步于：{formatTime(event.detectedAtMs)}
                          </Text>
                        </div>
                      ) : null}
                      {isEarly && event.earlyDurationMs && event.earlyDurationMs > 0 && event.earlyDurationMs < 7 * 24 * 3600 * 1000 ? (
                        <div className="quota-reset-event-meta">
                          <Text type="secondary">
                            ⚡ 推断提前了约 <Text strong>{formatDuration(event.earlyDurationMs)}</Text> 回满
                          </Text>
                        </div>
                      ) : null}
                    </div>
                  )
                };
              })}
            />
          )}
        </div>
      </Spin>
    </div>
  );
}
