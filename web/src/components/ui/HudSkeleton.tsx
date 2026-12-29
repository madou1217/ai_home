import type { CSSProperties } from 'react';
import './HudSkeleton.css';

export type HudSkeletonVariant =
  | 'route'
  | 'dashboard'
  | 'account-cards'
  | 'models'
  | 'usage'
  | 'session-cards'
  | 'table'
  | 'cards'
  | 'split'
  | 'list'
  | 'code'
  | 'chat';

export interface HudSkeletonProps {
  variant: HudSkeletonVariant;
  count?: number;
  columns?: number;
  compact?: boolean;
  className?: string;
  label?: string;
}

const CHART_HEIGHTS = [38, 62, 48, 76, 54, 88, 66, 72, 44, 60];
const DEFAULT_LABELS: Record<HudSkeletonVariant, string> = {
  route: '正在加载页面',
  dashboard: '正在读取仪表盘状态',
  'account-cards': '正在读取账号列表',
  models: '正在读取模型目录',
  usage: '正在汇总模型用量',
  'session-cards': '正在读取会话列表',
  table: '正在读取列表数据',
  cards: '正在读取卡片数据',
  split: '正在读取工作区配置',
  list: '正在读取列表',
  code: '正在读取代码内容',
  chat: '正在连接会话内容',
};

function Bar({
  width = '100%',
  size = 'md',
  className = '',
  style,
}: {
  width?: string;
  size?: 'sm' | 'md' | 'lg' | 'xl' | 'pill' | 'btn' | 'circle' | 'avatar';
  className?: string;
  style?: CSSProperties;
}) {
  return (
    <span
      aria-hidden="true"
      className={`hud-skel-bar hud-skel-bar--${size}${className ? ` ${className}` : ''}`}
      style={size === 'circle' || size === 'avatar' ? style : { width, ...style }}
    />
  );
}

function KpiStripSkeleton({ cells = 4 }: { cells?: number }) {
  return (
    <div className="hud-skel-panel hud-skel-kpi-strip" style={{ gridTemplateColumns: `repeat(${cells}, minmax(0, 1fr))` }}>
      {Array.from({ length: cells }).map((_, idx) => (
        <div className="hud-skel-kpi-cell" key={idx}>
          <Bar size="sm" width="46%" />
          <Bar size="xl" width={idx % 2 === 0 ? '58%' : '42%'} />
          <Bar size="sm" width="68%" />
        </div>
      ))}
    </div>
  );
}

function TableSkeleton({ rows = 5, columns = 6 }: { rows?: number; columns?: number }) {
  const safeCols = Math.max(1, columns);
  const style = { '--hud-skel-table-cols': safeCols } as CSSProperties;
  return (
    <div className="hud-skel-panel hud-skel-table" style={style}>
      <div className="hud-skel-table-head">
        {Array.from({ length: safeCols }).map((_, idx) => (
          <Bar size="sm" width={idx === 0 ? '72%' : '56%'} key={idx} />
        ))}
      </div>
      {Array.from({ length: rows }).map((_, rowIdx) => (
        <div className="hud-skel-table-row" key={rowIdx}>
          {Array.from({ length: safeCols }).map((__, colIdx) => (
            <Bar
              size="md"
              width={colIdx === 0 ? '84%' : colIdx === safeCols - 1 ? '64%' : `${58 + ((rowIdx + colIdx) % 3) * 14}%`}
              key={colIdx}
            />
          ))}
        </div>
      ))}
    </div>
  );
}

function AccountCardsSkeleton({ count = 6 }: { count?: number }) {
  return (
    <div className="hud-skel-grid hud-skel-grid--account-cards">
      {Array.from({ length: count }).map((_, idx) => (
        <div className="hud-skel-panel hud-skel-account-card" key={idx}>
          <div className="hud-skel-row">
            <Bar size="avatar" />
            <div className="hud-skel-stack">
              <Bar size="md" width={idx % 2 === 0 ? '70%' : '58%'} />
              <Bar size="sm" width="38%" />
            </div>
            <Bar size="pill" width="24px" />
          </div>
          <div className="hud-skel-chips">
            <Bar size="pill" width="52px" />
            <Bar size="pill" width="58px" />
            <Bar size="pill" width="66px" />
            <Bar size="pill" width="44px" />
          </div>
          <div className="hud-skel-account-well">
            <Bar size="sm" width="24%" />
            <div className="hud-skel-row hud-skel-row--between">
              <Bar size="sm" width="36%" />
              <Bar size="sm" width="18%" />
            </div>
            <Bar size="sm" width="100%" />
            <Bar size="sm" width={idx % 3 === 0 ? '78%' : '62%'} />
          </div>
          <div className="hud-skel-account-token-bar">
            <div className="hud-skel-stack" style={{ flex: 'none', width: '56px' }}>
              <Bar size="sm" width="44px" />
              <Bar size="sm" width="48px" />
            </div>
            <div className="hud-skel-row" style={{ gap: '8px' }}>
              <Bar size="md" width="28px" />
              <Bar size="md" width="28px" />
              <Bar size="md" width="28px" />
            </div>
          </div>
          <div className="hud-skel-row hud-skel-row--between" style={{ marginTop: 'auto', paddingTop: '8px', borderTop: '1px solid color-mix(in srgb, var(--color-border) 65%, transparent)' }}>
            <Bar size="sm" width="38%" />
            <div className="hud-skel-row" style={{ gap: '6px' }}>
              <Bar size="btn" width="58px" />
              <Bar size="btn" width="64px" />
            </div>
          </div>
        </div>
      ))}
    </div>
  );
}

function SessionCardsSkeleton({ count = 6 }: { count?: number }) {
  return (
    <div className="hud-skel-grid hud-skel-grid--3">
      {Array.from({ length: count }).map((_, idx) => (
        <div className="hud-skel-panel hud-skel-session-card" key={idx}>
          <div className="hud-skel-row hud-skel-row--between">
            <Bar size="pill" width="84px" />
            <Bar size="sm" width="56px" />
          </div>
          <div className="hud-skel-stack">
            <Bar size="md" width={idx % 2 === 0 ? '78%' : '66%'} />
            <Bar size="sm" width="52%" />
          </div>
          <div className="hud-skel-preview-frame" aria-hidden="true">
            <Bar size="sm" width="86%" />
            <Bar size="sm" width="72%" />
            <Bar size="sm" width="90%" />
            <Bar size="sm" width="54%" />
          </div>
          <div className="hud-skel-row hud-skel-row--between">
            <Bar size="sm" width="36%" />
            <div className="hud-skel-row">
              <Bar size="btn" width="68px" />
              <Bar size="btn" width="68px" />
            </div>
          </div>
        </div>
      ))}
    </div>
  );
}

function ModelsSkeleton({ count = 6 }: { count?: number }) {
  return (
    <div className="hud-skel-models">
      {Array.from({ length: count }).map((_, idx) => (
        <div className="hud-skel-panel hud-skel-model-row" key={idx}>
          <Bar size="avatar" />
          <div className="hud-skel-stack">
            <Bar size="md" width={idx % 2 === 0 ? '42%' : '54%'} />
            <Bar size="sm" width={idx % 3 === 0 ? '68%' : '58%'} />
          </div>
          <div className="hud-skel-chips">
            <Bar size="pill" width="48px" />
            <Bar size="pill" width="48px" />
          </div>
          <Bar size="pill" width="48px" />
        </div>
      ))}
    </div>
  );
}

function GenericCardsSkeleton({ count = 4, columns = 2 }: { count?: number; columns?: number }) {
  const safeCols = Math.max(1, Math.min(4, columns));
  const style = { '--hud-skel-cols': safeCols } as CSSProperties;
  return (
    <div className="hud-skel-grid" style={style}>
      {Array.from({ length: count }).map((_, idx) => (
        <div className="hud-skel-panel hud-skel-card" key={idx}>
          <div className="hud-skel-row hud-skel-row--between">
            <div className="hud-skel-row" style={{ flex: 1 }}>
              <Bar size="pill" width="64px" />
              <Bar size="md" width={idx % 2 === 0 ? '48%' : '58%'} />
            </div>
            <Bar size="pill" width="52px" />
          </div>
          <Bar size="sm" width="76%" />
          <div className="hud-skel-chips">
            <Bar size="pill" width="68px" />
            <Bar size="pill" width="84px" />
            <Bar size="pill" width="56px" />
          </div>
          <div className="hud-skel-row hud-skel-row--between" style={{ marginTop: 'auto' }}>
            <Bar size="sm" width="38%" />
            <Bar size="btn" width="74px" />
          </div>
        </div>
      ))}
    </div>
  );
}

function SplitSkeleton({ rows = 5 }: { rows?: number }) {
  return (
    <div className="hud-skel-split">
      <div className="hud-skel-panel hud-skel-split-side">
        <Bar size="btn" width="100%" />
        {Array.from({ length: rows }).map((_, idx) => (
          <div className="hud-skel-split-item" key={idx}>
            <Bar size="avatar" />
            <div className="hud-skel-stack">
              <Bar size="md" width={idx % 2 === 0 ? '72%' : '58%'} />
              <Bar size="sm" width="46%" />
            </div>
          </div>
        ))}
      </div>
      <div className="hud-skel-panel hud-skel-split-main">
        <div className="hud-skel-row hud-skel-row--between">
          <div className="hud-skel-stack">
            <Bar size="lg" width="38%" />
            <Bar size="sm" width="62%" />
          </div>
          <Bar size="btn" width="96px" />
        </div>
        <div className="hud-skel-tabs">
          <Bar size="pill" width="64px" />
          <Bar size="pill" width="72px" />
          <Bar size="pill" width="64px" />
        </div>
        <div className="hud-skel-panel" style={{ minHeight: 112 }}>
          <div className="hud-skel-stack" style={{ gap: 12 }}>
            <Bar size="md" width="32%" />
            <Bar size="sm" width="88%" />
            <Bar size="sm" width="74%" />
          </div>
        </div>
        <div className="hud-skel-panel" style={{ minHeight: 132 }}>
          <div className="hud-skel-stack" style={{ gap: 12 }}>
            <Bar size="md" width="28%" />
            <Bar size="sm" width="92%" />
            <Bar size="sm" width="66%" />
            <Bar size="sm" width="80%" />
          </div>
        </div>
      </div>
    </div>
  );
}

function UsageChartsSkeleton() {
  return (
    <div className="hud-skel-charts">
      <div className="hud-skel-panel hud-skel-chart-panel">
        <div className="hud-skel-row hud-skel-row--between">
          <Bar size="md" width="34%" />
          <Bar size="pill" width="96px" />
        </div>
        <div className="hud-skel-chart-bars" aria-hidden="true">
          {CHART_HEIGHTS.map((height, idx) => (
            <Bar key={idx} size="sm" width="100%" style={{ height: `${height}%`, borderRadius: '8px 8px 4px 4px' }} />
          ))}
        </div>
      </div>
      <div className="hud-skel-panel hud-skel-chart-panel">
        <div className="hud-skel-row hud-skel-row--between">
          <Bar size="md" width="42%" />
          <Bar size="pill" width="64px" />
        </div>
        <div className="hud-skel-stack" style={{ gap: 14, justifyContent: 'center', flex: 1 }}>
          {[84, 68, 52, 38, 28].map((pct, idx) => (
            <div className="hud-skel-row" key={idx}>
              <Bar size="sm" width="28%" />
              <Bar size="md" width={`${pct}%`} />
            </div>
          ))}
        </div>
      </div>
    </div>
  );
}

const CODE_WIDTHS = ['58%', '76%', '44%', '84%', '66%', '38%', '72%', '54%', '80%', '48%', '62%', '70%'];
const LIST_WIDTHS = ['62%', '78%', '48%', '72%', '56%', '84%', '66%', '52%', '74%', '60%'];

function ListSkeleton({ count = 7, compact = false }: { count?: number; compact?: boolean }) {
  return (
    <div className="hud-skel-list">
      {Array.from({ length: count }).map((_, idx) => (
        <div
          className={`hud-skel-list-row${compact ? ' hud-skel-list-row--compact' : ''}`}
          key={idx}
        >
          <Bar size="avatar" style={{ width: compact ? 18 : 24, height: compact ? 18 : 24 }} />
          <div className="hud-skel-stack" style={{ gap: compact ? 4 : 6 }}>
            <Bar size={compact ? 'sm' : 'md'} width={LIST_WIDTHS[idx % LIST_WIDTHS.length]} />
            {!compact || idx % 2 === 0 ? <Bar size="sm" width={`${32 + (idx % 3) * 14}%`} /> : null}
          </div>
          <Bar size="pill" width={compact ? '28px' : '48px'} />
        </div>
      ))}
    </div>
  );
}

function CodeSkeleton({ count = 10, compact = false }: { count?: number; compact?: boolean }) {
  return (
    <div className={`${compact ? '' : 'hud-skel-panel '}hud-skel-code`}>
      {Array.from({ length: count }).map((_, idx) => {
        const indent = (idx % 4 === 1 || idx % 4 === 2) ? 16 : idx % 4 === 3 ? 28 : 0;
        return (
          <div className="hud-skel-code-line" key={idx}>
            <Bar size="sm" width="24px" />
            <Bar
              size="sm"
              width={CODE_WIDTHS[idx % CODE_WIDTHS.length]}
              style={indent ? { marginLeft: indent, maxWidth: `calc(100% - ${indent}px)` } : undefined}
            />
          </div>
        );
      })}
    </div>
  );
}

function ChatSkeleton({ count = 3 }: { count?: number }) {
  return (
    <div className="hud-skel-chat">
      {Array.from({ length: count }).map((_, idx) => (
        <div key={idx} className="hud-skel" style={{ gap: 14 }}>
          <div className="hud-skel-chat-msg hud-skel-chat-msg--user">
            <div className="hud-skel-panel hud-skel-chat-bubble hud-skel-chat-bubble--user">
              <Bar size="md" width={idx % 2 === 0 ? '86%' : '68%'} />
              <Bar size="sm" width={idx % 2 === 0 ? '54%' : '42%'} />
            </div>
          </div>
          <div className="hud-skel-chat-msg">
            <Bar size="avatar" />
            <div className="hud-skel-panel hud-skel-chat-bubble">
              <Bar size="md" width="92%" />
              <Bar size="md" width={idx % 2 === 0 ? '78%' : '84%'} />
              <Bar size="sm" width="46%" />
            </div>
          </div>
        </div>
      ))}
    </div>
  );
}

export function HudSkeleton({
  variant,
  count,
  columns,
  compact = false,
  className = '',
  label,
}: HudSkeletonProps) {
  const ariaLabel = label || DEFAULT_LABELS[variant];

  return (
    <div
      className={`hud-skel${className ? ` ${className}` : ''}`}
      data-skeleton-variant={variant}
      role="status"
      aria-busy="true"
      aria-label={ariaLabel}
    >
      {variant === 'route' ? (
        <>
          <div className="hud-skel-panel hud-skel-banner">
            <div className="hud-skel-banner-copy">
              <Bar size="sm" width="110px" />
              <Bar size="xl" width="220px" />
              <Bar size="sm" width="48%" />
            </div>
            <div className="hud-skel-banner-actions">
              <Bar size="btn" width="84px" />
              <Bar size="btn" width="96px" />
            </div>
          </div>
          <KpiStripSkeleton cells={4} />
          <GenericCardsSkeleton count={count ?? 6} columns={columns ?? 3} />
        </>
      ) : null}

      {variant === 'dashboard' ? (
        <>
          <div className="hud-skel-panel hud-skel-core">
            <Bar size="circle" />
            <div className="hud-skel-core-body">
              <Bar size="sm" width="130px" />
              <Bar size="lg" width="240px" />
              <div className="hud-skel-core-meta">
                <Bar size="pill" width="92px" />
                <Bar size="pill" width="110px" />
                <Bar size="pill" width="84px" />
              </div>
            </div>
            <div className="hud-skel-core-side">
              <Bar size="sm" width="60%" />
              <Bar size="btn" width="128px" />
            </div>
          </div>
          <KpiStripSkeleton cells={4} />
          <div className="hud-skel-grid hud-skel-grid--4">
            {Array.from({ length: count ?? 8 }).map((_, idx) => (
              <div className="hud-skel-panel hud-skel-mini-card" key={idx}>
                <div className="hud-skel-row hud-skel-row--between">
                  <Bar size="md" width="52%" />
                  <Bar size="pill" width="44px" />
                </div>
                <Bar size="lg" width="38%" />
                <Bar size="sm" width="76%" />
              </div>
            ))}
          </div>
        </>
      ) : null}

      {variant === 'account-cards' ? <AccountCardsSkeleton count={count ?? 8} /> : null}
      {variant === 'models' ? <ModelsSkeleton count={count ?? 6} /> : null}
      {variant === 'session-cards' ? <SessionCardsSkeleton count={count ?? 6} /> : null}
      {variant === 'table' ? <TableSkeleton rows={count ?? 5} columns={columns ?? 6} /> : null}
      {variant === 'cards' ? <GenericCardsSkeleton count={count ?? 4} columns={columns ?? 2} /> : null}
      {variant === 'split' ? <SplitSkeleton rows={count ?? 5} /> : null}
      {variant === 'list' ? <ListSkeleton count={count ?? 7} compact={compact} /> : null}
      {variant === 'code' ? <CodeSkeleton count={count ?? 10} compact={compact} /> : null}
      {variant === 'chat' ? <ChatSkeleton count={count ?? 3} /> : null}

      {variant === 'usage' ? (
        <>
          {!compact ? <KpiStripSkeleton cells={4} /> : null}
          <UsageChartsSkeleton />
          <TableSkeleton rows={count ?? (compact ? 4 : 5)} columns={columns ?? 6} />
        </>
      ) : null}
    </div>
  );
}

export default HudSkeleton;
