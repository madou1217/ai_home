import { Button } from 'antd';
import { ApiOutlined } from '@ant-design/icons';
import { describeEgressError } from './zcode-egress-presentation';
import type { AccountEgressPoolScope, AccountEgressRuntimeView } from '@/types';

interface Props {
  runtime: AccountEgressRuntimeView | null;
  loading?: boolean;
  /** 已生效的运行态描述（与未保存的草稿选择分开表述，避免上下矛盾）。 */
  statusText?: string;
  statusState?: 'ready' | 'idle' | 'error';
  /** 实际生效的出口代理地址。 */
  endpoint?: string;
  desktopRunning?: boolean;
  desktopPid?: number | null;
  onOpenPool?: () => void;
}

const STRATEGY_TEXT: Record<string, string> = {
  shared: '共享轮换',
  sticky: '账号独占',
  session: '会话独占'
};

const VERDICT_TEXT: Record<string, string> = {
  allowed: '允许',
  denied: '拒绝',
  pending: '待定位',
  unknown: '未知'
};

function text(input: unknown): string {
  return String(input ?? '').trim();
}

function describeScope(scope?: AccountEgressPoolScope | null): string {
  if (!scope) return '';
  const groups = Array.isArray(scope.groups) ? scope.groups.length : 0;
  const nodes = Array.isArray(scope.nodes) ? scope.nodes.length : 0;
  if (scope.kind === 'all') return '全部节点';
  if (scope.kind === 'groups') return '自建分组 ' + groups + ' 个';
  if (scope.kind === 'nodes') return '自选节点 ' + nodes + ' 个';
  return '';
}

/**
 * 当前生效出口的紧凑摘要卡：一行主状态 + 一行按需出现的元信息。
 * 不再用 9 项 Descriptions 把空字段渲染成满屏「暂无」，也不再与下方状态条重复展示同一个代理地址。
 */
export default function AccountEgressRuntimePanel({
  runtime,
  loading = false,
  statusText = '',
  statusState = 'idle',
  endpoint = '',
  desktopRunning,
  desktopPid,
  onOpenPool
}: Props) {
  const assignment = runtime?.assignment || null;
  const proxyUrl = text(runtime?.proxyUrl);
  const exitIp = text(runtime?.exitIp);
  const nodeObj = runtime?.node as { label?: unknown } | null | undefined;
  const nodeLabel = text(nodeObj?.label) || text(runtime?.runtimeName);
  const nodeId = text(runtime?.nodeId);
  const poolGroupId = text(assignment?.poolGroupId);
  const poolId = text(assignment?.poolId);
  const strategy = assignment?.strategy ? STRATEGY_TEXT[assignment.strategy] || text(assignment.strategy) : '';
  const selectionMode = assignment?.selectionMode === 'pinned' ? '固定节点' : assignment?.selectionMode === 'auto' ? '自动选路' : '';
  const scopeText = assignment ? describeScope(assignment.scope) : '';
  const verdictStatus = text(runtime?.verdict?.status);
  const verdictLabel = VERDICT_TEXT[verdictStatus] || '';
  const laneBlocked = runtime?.lane && typeof (runtime.lane as { blocked?: unknown }).blocked === 'string'
    ? text((runtime.lane as { blocked?: unknown }).blocked)
    : '';

  const meta: Array<{ label: string; value: string; title?: string; mono?: boolean }> = [];
  if (nodeLabel) meta.push({ label: '运行节点', value: nodeLabel, title: nodeId || undefined });
  if (exitIp) meta.push({ label: '出口 IP', value: exitIp, mono: true });
  if (proxyUrl && proxyUrl !== endpoint) meta.push({ label: '代理地址', value: proxyUrl, mono: true });
  if (strategy) meta.push({ label: '策略', value: strategy });
  if (selectionMode) meta.push({ label: '选路', value: selectionMode });
  if (scopeText) meta.push({ label: '范围', value: scopeText });
  if (poolGroupId || poolId) meta.push({ label: '池', value: [poolGroupId, poolId].filter(Boolean).join(' / ') });

  return (
    <section className="egress-runtime-card" data-testid="account-egress-runtime-panel" aria-label="当前生效出口">
      <div className="egress-runtime-card-head">
        <div className="egress-runtime-card-main">
          <span className={'egress-runtime-dot egress-runtime-dot--' + statusState} aria-hidden="true" />
          <strong className="egress-runtime-card-title">当前生效出口</strong>
          {statusText ? <span className="egress-runtime-card-status">{statusText}</span> : null}
          {endpoint ? <code className="egress-runtime-endpoint-chip" title={endpoint}>{endpoint}</code> : null}
          {desktopRunning ? (
            <span className="egress-runtime-desktop-note">桌面端运行中{desktopPid ? ' · PID ' + desktopPid : ''}</span>
          ) : null}
        </div>
        {onOpenPool ? (
          <Button type="link" size="small" icon={<ApiOutlined />} onClick={onOpenPool} className="egress-runtime-pool-link">
            出口池节点
          </Button>
        ) : null}
      </div>
      {loading && !runtime && !endpoint ? (
        <div className="egress-runtime-meta"><span className="egress-runtime-muted">正在读取运行态…</span></div>
      ) : meta.length > 0 || verdictLabel ? (
        <div className="egress-runtime-meta">
          {meta.map((item) => (
            <span key={item.label} className="egress-runtime-meta-item" title={item.title}>
              <span className="egress-runtime-meta-label">{item.label}</span>
              <span className={'egress-runtime-meta-value' + (item.mono ? ' is-mono' : '')}>{item.value}</span>
            </span>
          ))}
          {verdictLabel ? (
            <span className={'egress-runtime-verdict egress-runtime-verdict--' + (verdictStatus || 'unknown')}>
              上游判定：{verdictLabel}
            </span>
          ) : null}
        </div>
      ) : null}
      {laneBlocked ? (
        <div className="egress-runtime-lane-warn">车道受限：{describeEgressError(laneBlocked)}</div>
      ) : null}
    </section>
  );
}
