import { useEffect, useState } from 'react';
import { useSessionSelector, type SessionProjection, type SessionProjectionStore } from '@/chat-runtime';
import ProviderIcon from '@/components/chat/ProviderIcon';
import { formatDurationLabel, formatTtftLabel } from '@/components/chat/message-metrics-format';
import type { Provider } from '@/types';
import { turnProgressText } from './turn-feedback-policy';
import styles from './TurnProgress.module.css';

interface TurnProgressProps {
  readonly store: SessionProjectionStore;
  readonly variant?: 'inline' | 'banner';
  readonly provider?: Provider;
}

type ProgressPhase = 'thinking' | 'stopping' | 'recovering' | 'completing' | 'streaming' | 'waiting';

function resolvePhase(projection: SessionProjection): ProgressPhase {
  if (projection.state === 'interrupting') return 'stopping';
  if (projection.state === 'recovering') return 'recovering';
  if (projection.state === 'completing') return 'completing';
  const latest = projection.items.at(-1);
  if (latest?.kind === 'reasoning' && projection.state === 'running') return 'thinking';
  const turn = projection.activeTurn;
  const hasOutput = projection.items.some((item) => item.turnId === turn?.turnId && (
    item.kind === 'message' ? item.detail.role === 'assistant' && Boolean(item.content?.trim())
      : ['reasoning', 'tool', 'shell', 'plan'].includes(item.kind)
  ));
  return hasOutput ? 'streaming' : 'waiting';
}

export default function TurnProgress({ store, variant = 'inline', provider }: TurnProgressProps) {
  const projection = useSessionSelector(store, selectProgress);
  const [now, setNow] = useState(Date.now);
  const active = Boolean(projection.activeTurn);
  useEffect(() => {
    if (!active) return;
    setNow(Date.now());
    const timer = window.setInterval(() => setNow(Date.now()), 1000);
    return () => window.clearInterval(timer);
  }, [active, projection.activeTurn?.turnId]);
  const progress = turnProgressText(projection, now);
  if (!progress) return null;
  const turn = projection.activeTurn;
  const phase = resolvePhase(projection);
  const headline = phase === 'thinking' ? '思考中' : progress.split(' · ')[0];
  const duration = turn?.startedAt === undefined ? '' : formatDurationLabel(Math.max(0, now - turn.startedAt));
  const ttft = turn?.startedAt !== undefined && turn.firstTokenAt !== undefined
    ? formatTtftLabel(Math.max(0, turn.firstTokenAt - turn.startedAt)) : '';

  if (variant === 'banner') {
    return (
      <div
        className={styles.banner}
        data-phase={phase}
        role="status"
        aria-live="off"
        data-turn-progress={turn?.turnId}
      >
        {provider ? (
          <span className={styles.bannerAvatar} aria-hidden="true">
            <ProviderIcon provider={provider} size={16} />
          </span>
        ) : null}
        <div className={styles.bannerMain}>
          <div className={styles.bannerHead}>
            <span className={styles.eq} aria-hidden="true">
              <i />
              <i />
              <i />
            </span>
            <span className={styles.bannerLabel}>{headline}</span>
            {duration ? <span className={styles.bannerTime}>{duration}</span> : null}
            {ttft ? <span className={styles.inlineMeta}>{`· 首字 ${ttft}`}</span> : null}
          </div>
          <span className={styles.bannerCaption}>
            {phase === 'thinking'
              ? '正在组织推理链 · 实时流已连接'
              : phase === 'stopping'
                ? '正在发送中断信号…'
                : phase === 'recovering'
                  ? '正在恢复实时流连接…'
                  : '实时流已连接 · 可随时点击停止中断'}
          </span>
        </div>
      </div>
    );
  }

  return (
    <span
      className={styles.inline}
      data-phase={phase}
      role="status"
      aria-live="off"
      data-turn-progress={turn?.turnId}
    >
      <span className={styles.eq} aria-hidden="true">
        <i />
        <i />
        <i />
      </span>
      <span className={styles.inlineLabel}>{headline}</span>
      {duration ? <span className={styles.inlineMeta}>{`· ${duration}`}</span> : null}
      {ttft ? <span className={styles.inlineMeta}>{`· 首字 ${ttft}`}</span> : null}
    </span>
  );
}

function selectProgress(projection: SessionProjection): SessionProjection { return projection; }
