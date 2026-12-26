import { useDeviceOperationScope } from '@/hooks/use-device-operation-scope';
import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { InputNumber, Select, Space, Switch, Tabs, Tag, Tooltip, message } from 'antd';
import type { ProColumns } from '@ant-design/pro-components';
import {
  CheckCircleOutlined,
  CloseCircleOutlined,
  CopyOutlined,
  ExclamationCircleOutlined,
  PauseCircleOutlined,
  ReloadOutlined,
  StopOutlined
} from '@ant-design/icons';
import type { ColumnsType } from 'antd/es/table';
import ListTable from '@/components/ui/ListTable';
import type {
  Account,
  FailureProvenanceEntry,
  FailureSemanticPolicy,
  FailureSemanticSignal
} from '@/types';
import { accountsAPI, configAPI, failureSemanticsAPI } from '@/services/api';
import type { FailureSemanticsOverrides } from '@/services/api';
import ProviderIcon from '@/components/chat/ProviderIcon';
import { buildAccountCliCommand } from '@/features/accounts/AccountCliId';
import { FAILURE_KIND_LABELS } from '@/features/account-status/types';
import { getAccountIdentityLabel } from '@/utils/account-labels';
import { writeClipboardText } from '@/utils/clipboard';
import Button from '@/components/ui/AppButton';
import InlineNote from '@/components/ui/InlineNote';
import SaveActionBar from '@/components/ui/SaveActionBar';
import { SettingSection } from '@/components/ui/SettingSection';
import SettingStatusTag from '@/components/ui/SettingStatusTag';
import HudStateView from '@/components/hud/HudStateView';
import styles from './FailureSemantics.module.css';

/**
 * 失败语义页：把「状态码/错误码 → 语义 → 动作/阈值/窗口/冷却」与「最近命中」
 * 放在同一处。配置写回 config:server 的 upstreamFailurePolicy，保存后服务端热生效。
 */

type OverridePolicy = {
  threshold?: number;
  failure_window_ms?: number;
  default_cooldown_ms?: number;
};

type OverrideShape = FailureSemanticsOverrides;

type InlineFeedback = {
  tone: 'success' | 'error';
  text: string;
};

const ACTION_META: Record<string, { label: string; icon: React.ReactNode }> = {
  model_cooldown: { label: '模型冷却', icon: <PauseCircleOutlined /> },
  no_state_change: { label: '不改状态', icon: <CheckCircleOutlined /> },
  credential_block: { label: '凭据阻塞', icon: <CloseCircleOutlined /> },
  quota_block: { label: '额度阻塞', icon: <ExclamationCircleOutlined /> },
  policy_block: { label: '策略阻塞', icon: <StopOutlined /> }
};

const SEMANTIC_DESCRIPTIONS: Record<string, { label: string; desc: string }> = {
  rate_limited: { label: '限流', desc: '上游返回速率限制，按冷却策略暂避' },
  rate_limit: { label: '触发限流', desc: '上游返回速率限制，按冷却策略暂避' },
  model_overloaded: { label: '模型过载', desc: '上游模型繁忙或负载过高，短暂冷却后重试' },
  upstream_unavailable: { label: '上游不可用', desc: '上游服务临时不可用或 5xx 故障' },
  request_timeout: { label: '请求超时', desc: '上游响应超时，按阈值触发模型冷却' },
  connection_closed: { label: '响应前连接断开', desc: '收到响应前连接中断，不修改账号健康状态' },
  connection_reset: { label: '连接重置', desc: 'TCP 连接被对端重置，按阈值暂避' },
  stream_disconnected: { label: '流中途断开', desc: '流式响应传输中断，按阈值触发冷却' },
  static_credential_rejected: { label: '密钥被拒', desc: '静态 API Key 被上游拒绝，触发模型冷却' },
  credential_rejected: { label: '凭据被拒', desc: '账号凭据失效或鉴权被拒，阻塞账号调度' },
  reauthentication_required: { label: '需重新登录', desc: 'OAuth/会话需重新授权后恢复调度' },
  quota_exhausted: { label: '额度用完', desc: '账号余额或配额不足，触发额度阻塞' },
  billing_blocked: { label: '账单受限', desc: '账单逾期或账户受限，阻塞账号调度' },
  workspace_deactivated: { label: '工作区停用', desc: '所属工作区已被停用，阻塞账号调度' },
  model_unsupported: { label: '不支持该模型', desc: '当前账号未开通或不支持该模型' },
  region_unsupported: { label: '地区不支持', desc: '上游限制当前出口或账号所在地区' },
  permission_denied: { label: '无权限', desc: '账号无权访问目标模型或接口' },
  pool_exhausted: { label: '账号池耗尽', desc: '当前无可用账号，不修改单账号健康状态' },
  invalid_request: { label: '请求无效', desc: '参数错误或上下文超限，不修改账号状态' },
  not_found: { label: '资源不存在', desc: '目标接口或模型路径不存在，不修改账号状态' },
  safety_rejected: { label: '安全策略拦截', desc: '请求内容触发安全审核，不修改账号状态' },
  malformed_response: { label: '响应格式异常', desc: '上游返回无法解析的数据，不修改账号状态' },
  upstream_edge_rejected: { label: '请求被边缘拒绝', desc: '请求被上游网关或 WAF 拦截' },
  auth_invalid: { label: '认证失效', desc: '凭据过期、吊销或鉴权失败' },
  policy_violation: { label: '策略拦截', desc: '请求或账号触发风控与合规限制' },
  model_unavailable: { label: '模型不可用', desc: '上游模型下线、未开通或暂时不可达' },
  server_error: { label: '服务端异常', desc: '上游 5xx 或网关临时故障' },
  transient_error: { label: '瞬时故障', desc: '短暂网络抖动或上游过载' },
  bad_request: { label: '请求无效', desc: '调用参数错误，不修改账号健康状态' }
};

const SCOPE_LABELS: Record<string, string> = {
  account: '账号',
  account_model: '账号+模型'
};

const SOURCE_LABELS: Record<string, string> = {
  builtin_contract: '内置契约',
  global_override: '全局覆盖',
  account_rule: '账号规则'
};

function matcherText(signal: FailureSemanticSignal): string {
  const parts: string[] = [];
  if (signal.statuses && signal.statuses.length > 0) parts.push(`HTTP ${signal.statuses.join(',')}`);
  if (signal.status_min !== undefined || signal.status_max !== undefined) {
    parts.push(`HTTP ${signal.status_min ?? '-'}..${signal.status_max ?? '-'}`);
  }
  if (signal.error_type) parts.push(`type=${signal.error_type}`);
  if (signal.error_code) parts.push(`code=${signal.error_code}`);
  if (signal.error_type_or_code && signal.error_type_or_code.length > 0) {
    parts.push(signal.error_type_or_code.join('|'));
  }
  if (signal.retry_after_over_ms !== undefined) {
    parts.push(`Retry-After>${Math.round(signal.retry_after_over_ms / 1000)}s`);
  }
  if (signal.require_conditions && signal.require_conditions.length > 0) {
    parts.push(`条件 ${signal.require_conditions.join(',')}`);
  }
  return parts.join(' · ') || '—';
}

function signalEnabled(signal: FailureSemanticSignal, overrides: OverrideShape): boolean {
  if (signal.enabled === false) return false;
  if (signal.source === 'global_override') return true;
  const disable = overrides.disable || [];
  return !disable.includes(signal.id);
}

function formatTime(value?: number): string {
  if (!value || value <= 0) return '—';
  const date = new Date(value);
  return `${String(date.getMonth() + 1).padStart(2, '0')}-${String(date.getDate()).padStart(2, '0')} ${String(date.getHours()).padStart(2, '0')}:${String(date.getMinutes()).padStart(2, '0')}:${String(date.getSeconds()).padStart(2, '0')}`;
}

function formatClockTime(value: number): string {
  const date = new Date(value);
  return `${String(date.getHours()).padStart(2, '0')}:${String(date.getMinutes()).padStart(2, '0')}:${String(date.getSeconds()).padStart(2, '0')}`;
}

function formatCooldownLabel(untilMs?: number, atMs?: number): string {
  if (!untilMs || untilMs <= 0) return '';
  const until = new Date(untilMs);
  if (atMs && atMs > 0) {
    const base = new Date(atMs);
    const sameDay =
      until.getFullYear() === base.getFullYear() &&
      until.getMonth() === base.getMonth() &&
      until.getDate() === base.getDate();
    if (sameDay) return `冷却至 ${formatClockTime(untilMs)}`;
  }
  return `冷却至 ${formatTime(untilMs)}`;
}

function resolveSemanticLabel(semantic: string): string {
  return FAILURE_KIND_LABELS[semantic as keyof typeof FAILURE_KIND_LABELS]
    || SEMANTIC_DESCRIPTIONS[semantic]?.label
    || '';
}

function copyText(text: string, successLabel: string) {
  void writeClipboardText(text)
    .then(() => message.success(successLabel))
    .catch(() => message.error('复制失败'));
}

function resolveAccountHint(account?: Account): string {
  if (!account) return '';
  const vendorLabel = String(account.vendor?.vendorLabel || '').trim();
  const identity = String(getAccountIdentityLabel(account) || '').trim();
  const usableIdentity = identity && identity !== '账号待识别' && identity !== 'API Key' ? identity : '';
  if (vendorLabel && usableIdentity && usableIdentity !== vendorLabel) {
    return `${vendorLabel} · ${usableIdentity}`;
  }
  return vendorLabel || usableIdentity;
}

const HitAccountCell: React.FC<{ row: FailureProvenanceEntry; account?: Account }> = ({ row, account }) => {
  const resolvedProvider = String(
    account?.provider || (row.provider && row.provider !== 'all' ? row.provider : '')
  ).trim();
  const cliId = String(account?.displayId || '').trim();
  const cliCommand = account
    ? buildAccountCliCommand(account)
    : (resolvedProvider && cliId ? `aih ${resolvedProvider} ${cliId}` : '');
  const accountHint = resolveAccountHint(account);
  const hasCliIdentity = Boolean(resolvedProvider && cliId);
  const refText = row.accountRef || '—';

  if (hasCliIdentity) {
    const primaryTooltip = accountHint
      ? `点击复制 ${cliCommand}（${accountHint}）`
      : `点击复制 ${cliCommand}`;
    return (
      <div className={styles.accountCell}>
        <div className={styles.accountPrimaryRow}>
          <Tooltip title={primaryTooltip} mouseEnterDelay={0.35}>
            <button
              type="button"
              className={styles.accountPrimaryBtn}
              aria-label={`复制 ${cliCommand}`}
              onClick={() => copyText(cliCommand, `已复制：${cliCommand}`)}
            >
              <ProviderIcon provider={resolvedProvider} size={14} />
              <span className={styles.accountPrimaryLabel}>
                <span className={styles.accountProviderName}>{resolvedProvider}</span>
                <span className={styles.accountCliNum}>#{cliId}</span>
              </span>
              <span className={styles.accountCliBadge}>CLI</span>
            </button>
          </Tooltip>
        </div>
        {row.accountRef ? (
          <Tooltip title={`点击复制账号 ID：${row.accountRef}`} mouseEnterDelay={0.35}>
            <button
              type="button"
              className={styles.accountSecondaryBtn}
              aria-label={`复制账号 ID ${row.accountRef}`}
              onClick={() => copyText(row.accountRef, `已复制：${row.accountRef}`)}
            >
              <span className={styles.accountRefText}>{row.accountRef}</span>
              <CopyOutlined className={styles.copyHintIcon} />
            </button>
          </Tooltip>
        ) : null}
      </div>
    );
  }

  if (resolvedProvider) {
    return (
      <div className={styles.accountCell}>
        <div className={styles.accountPrimaryRow}>
          <span className={styles.accountPrimaryStatic} title={accountHint || resolvedProvider}>
            <ProviderIcon provider={resolvedProvider} size={14} />
            <span className={styles.accountProviderName}>{resolvedProvider}</span>
          </span>
        </div>
        {row.accountRef ? (
          <Tooltip title={`点击复制账号 ID：${row.accountRef}`} mouseEnterDelay={0.35}>
            <button
              type="button"
              className={styles.accountSecondaryBtn}
              aria-label={`复制账号 ID ${row.accountRef}`}
              onClick={() => copyText(row.accountRef, `已复制：${row.accountRef}`)}
            >
              <span className={styles.accountRefText}>{row.accountRef}</span>
              <CopyOutlined className={styles.copyHintIcon} />
            </button>
          </Tooltip>
        ) : null}
      </div>
    );
  }

  return (
    <div className={styles.accountCell}>
      {row.accountRef ? (
        <Tooltip title={`点击复制账号 ID：${row.accountRef}`} mouseEnterDelay={0.35}>
          <button
            type="button"
            className={styles.accountPrimaryBtn}
            aria-label={`复制账号 ID ${row.accountRef}`}
            onClick={() => copyText(row.accountRef, `已复制：${row.accountRef}`)}
          >
            <span className={styles.accountRefText}>{row.accountRef}</span>
            <CopyOutlined className={styles.copyHintIcon} />
          </button>
        </Tooltip>
      ) : (
        <span className={styles.accountPrimaryStatic}>{refText}</span>
      )}
    </div>
  );
};

function toServerFailurePolicy(overrides: OverrideShape) {
  return {
    version: 1,
    policies: overrides.policies,
    signals: overrides.signals as unknown as Array<Record<string, unknown>> | undefined,
    disable: overrides.disable
  };
}

function renderActionTag(action: string) {
  const meta = ACTION_META[action];
  if (!meta) return <Tag>{action}</Tag>;
  return <Tag icon={meta.icon}>{meta.label}</Tag>;
}

const HttpStatusTag: React.FC<{ status: number }> = ({ status }) => {
  const label = status >= 500
    ? `5xx · ${status}`
    : status === 429
      ? `限流 · ${status}`
      : String(status);
  return (
    <Tag color={status >= 500 ? 'red' : status === 429 ? 'orange' : 'default'}>
      {label}
    </Tag>
  );
};

interface PolicyTableSectionProps {
  policyRows: FailureSemanticPolicy[];
  overrides: OverrideShape;
  draft: Record<string, FailureSemanticPolicy>;
  dirtyCount: number;
  loading: boolean;
  saving: boolean;
  loadError: string;
  feedback: InlineFeedback | null;
  onUpdateDraft: (kind: string, patch: Partial<FailureSemanticPolicy>) => void;
  onSave: () => void;
  onReset: () => void;
  onReload: () => void;
}

const PolicyTableSection: React.FC<PolicyTableSectionProps> = ({
  policyRows,
  overrides,
  draft,
  dirtyCount,
  loading,
  saving,
  loadError,
  feedback,
  onUpdateDraft,
  onSave,
  onReset,
  onReload
}) => {
  const columns = useMemo<ColumnsType<FailureSemanticPolicy>>(() => [
    {
      title: '语义',
      dataIndex: 'kind',
      render: (_: unknown, row: FailureSemanticPolicy) => {
        const value = row.kind;
        const meta = SEMANTIC_DESCRIPTIONS[value];
        const label = meta?.label || resolveSemanticLabel(value);
        return (
          <div className={styles.stackCell}>
            <span className={styles.primaryLabel}>{label || value}</span>
            {label && label !== value ? <span className={styles.secondaryCode}>{value}</span> : null}
            {meta?.desc ? <span className={styles.secondaryDesc}>{meta.desc}</span> : null}
          </div>
        );
      }
    },
    {
      title: '动作',
      dataIndex: 'action',
      width: 116,
      render: (_: unknown, row: FailureSemanticPolicy) => renderActionTag(row.action)
    },
    {
      title: '阈值',
      dataIndex: 'threshold',
      width: 96,
      render: (_: unknown, row: FailureSemanticPolicy) => {
        if (row.action !== 'model_cooldown') return <span className="aih-muted">—</span>;
        return (
          <InputNumber
            disabled={saving || loading || !!loadError}
            aria-label={`${row.kind} 阈值`}
            min={1}
            max={10}
            size="small"
            style={{ width: '100%', maxWidth: 84 }}
            value={draft[row.kind]?.threshold ?? row.threshold}
            onChange={(next) => onUpdateDraft(row.kind, { threshold: next ?? undefined })}
          />
        );
      }
    },
    {
      title: '窗口 (ms)',
      dataIndex: 'failure_window_ms',
      width: 120,
      render: (_: unknown, row: FailureSemanticPolicy) => {
        if (row.action !== 'model_cooldown') return <span className="aih-muted">—</span>;
        return (
          <InputNumber
            disabled={saving || loading || !!loadError}
            aria-label={`${row.kind} 统计窗口`}
            min={0}
            step={1000}
            size="small"
            style={{ width: '100%', maxWidth: 108 }}
            value={draft[row.kind]?.failure_window_ms ?? row.failure_window_ms}
            onChange={(next) => onUpdateDraft(row.kind, { failure_window_ms: next ?? undefined })}
          />
        );
      }
    },
    {
      title: '冷却 (ms)',
      dataIndex: 'default_cooldown_ms',
      width: 120,
      render: (_: unknown, row: FailureSemanticPolicy) => {
        if (row.action !== 'model_cooldown') return <span className="aih-muted">—</span>;
        return (
          <InputNumber
            disabled={saving || loading || !!loadError}
            aria-label={`${row.kind} 默认冷却`}
            min={1000}
            step={1000}
            size="small"
            style={{ width: '100%', maxWidth: 108 }}
            value={draft[row.kind]?.default_cooldown_ms ?? row.default_cooldown_ms}
            onChange={(next) => onUpdateDraft(row.kind, { default_cooldown_ms: next ?? undefined })}
          />
        );
      }
    },
    {
      title: '阻塞范围',
      dataIndex: 'block_scopes',
      width: 126,
      render: (_: unknown, row: FailureSemanticPolicy) =>
        Array.isArray(row.block_scopes) && row.block_scopes.length > 0
          ? (
            <Space size={4} wrap>
              {row.block_scopes.map((scope) => <Tag key={scope} style={{ marginInlineEnd: 0 }}>{SCOPE_LABELS[scope] || scope}</Tag>)}
            </Space>
          )
          : <span className="aih-muted">—</span>
    },
    {
      title: '来源',
      key: 'source',
      width: 96,
      render: (_: unknown, row: FailureSemanticPolicy) => (
        overrides.policies && overrides.policies[row.kind]
          ? <SettingStatusTag status="applied" label="全局覆盖" compact />
          : <SettingStatusTag status="unset" label="内置契约" compact />
      )
    }
  ], [draft, onUpdateDraft, overrides.policies, saving, loading, loadError]);

  const sectionStatus = saving
    ? <SettingStatusTag status="saving" compact />
    : feedback?.tone === 'error'
      ? <SettingStatusTag status="error" compact />
      : dirtyCount > 0
        ? <SettingStatusTag status="dirty" label={`未保存 ${dirtyCount} 项`} compact />
        : <SettingStatusTag status="saved" label="已同步" compact />;

  return (
    <SettingSection
      title="语义与策略参数"
      description="仅「模型冷却」类语义支持覆盖阈值、统计窗口与默认冷却；账号级规则优先级高于全局覆盖。"
      status={sectionStatus}
      footer={(
        <SaveActionBar
          dirty={dirtyCount > 0}
          disabled={loading || !!loadError}
          saving={saving}
          onSave={onSave}
          onReset={onReset}
          saveLabel="保存语义参数"
          cleanSaveLabel="已同步"
          effectSummary="保存后热生效，无需重启服务"
          feedback={feedback?.text}
          feedbackTone={feedback?.tone === 'error' ? 'error' : feedback?.tone === 'success' ? 'success' : 'muted'}
        />
      )}
    >
      {loadError ? (
        <div className={styles.sectionFeedbackWrap}>
          <InlineNote
            tone="error"
            action={<Button size="small" type="link" onClick={onReload}>重试</Button>}
          >
            {loadError}
          </InlineNote>
        </div>
      ) : null}
      <div className={styles.sectionTableWrap}>
        <ListTable<FailureSemanticPolicy>
          size="small"
          tableLayout="fixed"
          rowKey="kind"
          loading={loading}
          scroll={{ x: 940 }}
          dataSource={policyRows}
          columns={columns as unknown as ProColumns<FailureSemanticPolicy>[]}
          pagination={{ pageSize: 50, showTotal: (total) => `共 ${total} 条策略` }}
          locale={{
            emptyText: <HudStateView compact code="NO_POLICIES" title="当前筛选下无语义策略" />
          }}
        />
      </div>
    </SettingSection>
  );
};

interface SignalTableSectionProps {
  signals: FailureSemanticSignal[];
  overrides: OverrideShape;
  loading: boolean;
  saving: boolean;
  feedback: InlineFeedback | null;
  onToggle: (signal: FailureSemanticSignal, enabled: boolean) => void;
}

const SignalTableSection: React.FC<SignalTableSectionProps> = ({
  signals,
  overrides,
  loading,
  saving,
  feedback,
  onToggle
}) => {
  const columns = useMemo<ColumnsType<FailureSemanticSignal>>(() => [
    {
      title: 'Provider',
      dataIndex: 'provider',
      width: 108,
      render: (_: unknown, row: FailureSemanticSignal) => {
        const value = row.provider;
        return value === 'all' ? (
          <Tag style={{ marginInlineEnd: 0 }}>全局</Tag>
        ) : (
          <span className={styles.providerCell}>
            <ProviderIcon provider={value} size={14} />
            <span>{value}</span>
          </span>
        );
      }
    },
    {
      title: '匹配条件',
      key: 'matcher',
      render: (_: unknown, row: FailureSemanticSignal) => (
        <span className={styles.matcherCell}>{matcherText(row)}</span>
      )
    },
    {
      title: '映射语义',
      dataIndex: 'semantic',
      width: 190,
      render: (_: unknown, row: FailureSemanticSignal) => {
        const value = row.semantic;
        const label = resolveSemanticLabel(value);
        if (!label || label === value) {
          return <span className={`${styles.primaryLabel} aih-mono`}>{value || '—'}</span>;
        }
        return (
          <div className={styles.stackCell}>
            <span className={styles.primaryLabel}>{label}</span>
            <Tooltip title={value} mouseEnterDelay={0.35}>
              <span className={styles.secondaryCode}>{value}</span>
            </Tooltip>
          </div>
        );
      }
    },
    {
      title: '范围',
      dataIndex: 'block_scope',
      width: 90,
      render: (_: unknown, row: FailureSemanticSignal) =>
        row.block_scope ? <Tag style={{ marginInlineEnd: 0 }}>{SCOPE_LABELS[row.block_scope] || row.block_scope}</Tag> : <span className="aih-muted">—</span>
    },
    {
      title: '来源',
      dataIndex: 'source',
      width: 92,
      render: (_: unknown, row: FailureSemanticSignal) => (
        <span className={styles.secondaryLabel}>{SOURCE_LABELS[row.source || 'builtin_contract'] || row.source}</span>
      )
    },
    {
      title: '状态',
      key: 'enabled',
      width: 82,
      render: (_: unknown, row: FailureSemanticSignal) => {
        const checked = signalEnabled(row, overrides);
        return (
          <Switch
            size="small"
            loading={saving}
            checked={checked}
            checkedChildren="开"
            unCheckedChildren="关"
            onChange={(next) => onToggle(row, next)}
          />
        );
      }
    }
  ], [onToggle, overrides, saving]);

  return (
    <SettingSection
      title="信号匹配表"
      description="按状态码、错误类型与错误码归类失败信号；启停开关会立即写回并热生效。"
      status={
        saving
          ? <SettingStatusTag status="saving" compact />
          : feedback?.tone === 'error'
            ? <SettingStatusTag status="error" compact />
            : <SettingStatusTag status="applied" label={`共 ${signals.length} 条`} compact />
      }
    >
      {feedback ? (
        <div className={styles.sectionFeedbackWrap}>
          <InlineNote tone={feedback.tone}>{feedback.text}</InlineNote>
        </div>
      ) : null}
      <div className={styles.sectionTableWrap}>
        <ListTable<FailureSemanticSignal>
          size="small"
          tableLayout="fixed"
          rowKey="id"
          loading={loading}
          scroll={{ x: 920 }}
          dataSource={signals}
          columns={columns as unknown as ProColumns<FailureSemanticSignal>[]}
          pagination={{ pageSize: 50, showTotal: (total) => `共 ${total} 条信号` }}
          locale={{
            emptyText: <HudStateView compact code="NO_SIGNALS" title="当前筛选下无信号规则" />
          }}
        />
      </div>
    </SettingSection>
  );
};

interface HitsTableSectionProps {
  hits: FailureProvenanceEntry[];
  accountByRef: Map<string, Account>;
  dropped: number;
  loading: boolean;
  error: string;
  onReload: () => void;
}

const HitsTableSection: React.FC<HitsTableSectionProps> = ({
  hits,
  accountByRef,
  dropped,
  loading,
  error,
  onReload
}) => {
  const columns = useMemo<ColumnsType<FailureProvenanceEntry>>(() => [
    {
      title: '时间',
      dataIndex: 'atMs',
      width: 108,
      render: (_: unknown, row: FailureProvenanceEntry) => <span className={styles.timeCell}>{formatTime(row.atMs)}</span>
    },
    {
      title: '账号',
      dataIndex: 'accountRef',
      width: 214,
      render: (_: unknown, row: FailureProvenanceEntry) => (
        <HitAccountCell row={row} account={accountByRef.get(row.accountRef)} />
      )
    },
    {
      title: '模型',
      dataIndex: 'model',
      width: 208,
      render: (_: unknown, row: FailureProvenanceEntry) => (
        row.model ? (
          <Tooltip title={row.model} mouseEnterDelay={0.35}>
            <span className={styles.modelCell}>{row.model}</span>
          </Tooltip>
        ) : <span className="aih-muted">—</span>
      )
    },
    {
      title: 'HTTP',
      dataIndex: 'httpStatus',
      width: 88,
      render: (_: unknown, row: FailureProvenanceEntry) => (row.httpStatus ? <HttpStatusTag status={row.httpStatus} /> : <span className="aih-muted">—</span>)
    },
    {
      title: '语义',
      dataIndex: 'semantic',
      width: 166,
      render: (_: unknown, row: FailureProvenanceEntry) => {
        const value = row.semantic;
        const label = resolveSemanticLabel(value);
        if (!label || label === value) {
          return <span className={`${styles.primaryLabel} aih-mono`}>{value || '—'}</span>;
        }
        return (
          <div className={styles.stackCell}>
            <span className={styles.primaryLabel}>{label}</span>
            <Tooltip title={value} mouseEnterDelay={0.35}>
              <span className={styles.secondaryCode}>{value}</span>
            </Tooltip>
          </div>
        );
      }
    },
    {
      title: '动作 / 冷却',
      dataIndex: 'action',
      width: 116,
      render: (_: unknown, row: FailureProvenanceEntry) => {
        const cooldownText = formatCooldownLabel(row.cooldownUntilMs, row.atMs);
        return (
          <div className={styles.actionCell}>
            {renderActionTag(row.action)}
            {cooldownText ? (
              <Tooltip title={`冷却结束时间：${formatTime(row.cooldownUntilMs)}`} mouseEnterDelay={0.35}>
                <span className={styles.cooldownHint}>{cooldownText}</span>
              </Tooltip>
            ) : null}
          </div>
        );
      }
    },
    {
      title: '来源 / 信号',
      key: 'source',
      ellipsis: { showTitle: false },
      render: (_: unknown, row: FailureProvenanceEntry) => {
        const sourceLabel = SOURCE_LABELS[row.source] || row.source || '—';
        return (
          <div className={styles.stackCell}>
            <span className={styles.secondaryLabel}>{sourceLabel}</span>
            {row.signalId ? (
              <Tooltip title={row.signalId} mouseEnterDelay={0.35}>
                <span className={styles.secondaryCode}>{row.signalId}</span>
              </Tooltip>
            ) : null}
          </div>
        );
      }
    }
  ], [accountByRef]);

  return (
    <SettingSection
      title="最近命中记录"
      description="展示运行池最近 100 条失败语义判定结果，便于核对信号与冷却是否按预期触发。"
      status={
        error
          ? <SettingStatusTag status="error" label="读取失败" compact />
          : <SettingStatusTag status="applied" label={`已记录 ${hits.length} 条`} compact />
      }
      extra={(
        <Space size={8} wrap>
          <span className="aih-muted" style={{ fontSize: 12 }}>缓冲区丢弃 {dropped} 条</span>
          <Button size="small" icon={<ReloadOutlined />} loading={loading} onClick={onReload}>
            刷新命中
          </Button>
        </Space>
      )}
    >
      {error ? (
        <div className={styles.sectionFeedbackWrap}>
          <InlineNote
            tone="error"
            action={<Button size="small" type="link" onClick={onReload}>重试</Button>}
          >
            {error}
          </InlineNote>
        </div>
      ) : null}
      <div className={styles.sectionTableWrap}>
        {hits.length === 0 ? (
          <HudStateView compact code="NO_HITS" title="暂无最近命中记录" />
        ) : (
          <ListTable<FailureProvenanceEntry>
            size="small"
            tableLayout="fixed"
            scroll={{ x: 1060 }}
            rowKey={(row) => (
              row.requestId
                ? `${row.requestId}-${row.atMs}-${row.signalId}`
                : `${row.atMs}-${row.accountRef}-${row.model}-${row.signalId}`
            )}
            loading={loading}
            dataSource={hits}
            columns={columns as unknown as ProColumns<FailureProvenanceEntry>[]}
            pagination={{ pageSize: 20, showTotal: (total) => `共 ${total} 条命中` }}
          />
        )}
      </div>
    </SettingSection>
  );
};

const FailureSemantics: React.FC = () => {
  const { isCurrent, target } = useDeviceOperationScope();
  const hitsGeneration = useRef(0);
  const [provider, setProvider] = useState('');
  const [tab, setTab] = useState('policies');
  const [policies, setPolicies] = useState<FailureSemanticPolicy[]>([]);
  const [signals, setSignals] = useState<FailureSemanticSignal[]>([]);
  const [overrides, setOverrides] = useState<OverrideShape>({});
  const [draft, setDraft] = useState<Record<string, FailureSemanticPolicy>>({});
  const [loading, setLoading] = useState(false);
  const [saving, setSaving] = useState(false);
  const [loadError, setLoadError] = useState('');
  const [policyFeedback, setPolicyFeedback] = useState<InlineFeedback | null>(null);
  const [signalFeedback, setSignalFeedback] = useState<InlineFeedback | null>(null);
  const [hits, setHits] = useState<FailureProvenanceEntry[]>([]);
  const [accountByRef, setAccountByRef] = useState<Map<string, Account>>(() => new Map());
  const [dropped, setDropped] = useState(0);
  const [hitsLoading, setHitsLoading] = useState(false);
  const [hitsError, setHitsError] = useState('');

  const load = useCallback(async () => {
    if (!isCurrent()) return;
    setLoading(true);
    setLoadError('');
    try {
      // Policies and signal overrides belong to the whole gateway. Filter the full snapshot locally.
      const data = await failureSemanticsAPI.get();
      if (!isCurrent()) return;
      setPolicies(data.policies || []);
      setSignals(data.signals || []);
      setOverrides(data.overrides || {});
    } catch (error) {
      const text = error instanceof Error ? `读取失败语义失败：${error.message}` : '读取失败语义失败';
      setLoadError(text);
    } finally {
      setLoading(false);
    }
  }, [isCurrent]);

  const loadHits = useCallback(async () => {
    const id = ++hitsGeneration.current;
    setHits([]);
    setDropped(0);
    setHitsLoading(true);
    setHitsError('');
    try {
      const [hitsResult, accountsResult] = await Promise.allSettled([
        failureSemanticsAPI.hits({ limit: 100, provider: provider || undefined }),
        accountsAPI.list()
      ]);
      if (id !== hitsGeneration.current) return;
      if (accountsResult.status === 'fulfilled') {
        const nextMap = new Map<string, Account>();
        (accountsResult.value.accounts || []).forEach((acc) => {
          if (acc.accountRef) nextMap.set(acc.accountRef, acc);
        });
        setAccountByRef(nextMap);
      }
      if (hitsResult.status === 'fulfilled') {
        setHits(hitsResult.value.entries);
        setDropped(hitsResult.value.dropped);
      } else {
        setHitsError('读取最近命中失败，请确认网关服务已启动。');
      }
    } finally {
      if (id === hitsGeneration.current) setHitsLoading(false);
    }
  }, [provider]);

  useEffect(() => {
    void load();
  }, [load]);

  useEffect(() => {
    if (tab === 'hits') void loadHits();
    return () => { hitsGeneration.current++; };
  }, [tab, loadHits]);

  const providerOptions = useMemo(() => {
    const set = new Set<string>();
    signals.forEach((signal) => {
      if (signal.provider && signal.provider !== 'all') set.add(signal.provider);
    });
    return [{ label: '全部 Provider', value: '' }, ...Array.from(set).sort().map((value) => ({ label: value, value }))];
  }, [signals]);

  const visibleSignals = useMemo(() => {
    if (!provider) return signals;
    return signals.filter((signal) => signal.provider === provider || signal.provider === 'all');
  }, [signals, provider]);

  const policyRows = useMemo(() => {
    if (!provider) return policies;
    const visible = new Set(visibleSignals.map((signal) => signal.semantic));
    return policies.filter((policy) => visible.has(policy.kind));
  }, [policies, provider, visibleSignals]);

  const dirtyCount = useMemo(() => {
    let count = 0;
    Object.entries(draft).forEach(([kind, row]) => {
      const before = policies.find((policy) => policy.kind === kind);
      if (!before) return;
      const changed =
        row.threshold !== before.threshold ||
        row.failure_window_ms !== before.failure_window_ms ||
        row.default_cooldown_ms !== before.default_cooldown_ms;
      if (changed) count += 1;
    });
    return count;
  }, [draft, policies]);

  const updateDraft = useCallback((kind: string, patch: Partial<FailureSemanticPolicy>) => {
    setPolicyFeedback(null);
    setDraft((prev) => {
      const base = prev[kind] || policies.find((policy) => policy.kind === kind);
      if (!base) return prev;
      return { ...prev, [kind]: { ...base, ...patch } };
    });
  }, [policies]);

  const savePolicies = async () => {
    if (!isCurrent() || saving || loading || loadError) return;
    const nextPolicies: Record<string, OverridePolicy> = { ...(overrides.policies || {}) };
    Object.entries(draft).forEach(([kind, row]) => {
      const before = policies.find((policy) => policy.kind === kind);
      const patch: OverridePolicy = { ...(nextPolicies[kind] || {}) };
      if (row.threshold !== undefined && row.threshold !== before?.threshold) patch.threshold = row.threshold;
      if (row.failure_window_ms !== undefined && row.failure_window_ms !== before?.failure_window_ms) {
        patch.failure_window_ms = row.failure_window_ms;
      }
      if (row.default_cooldown_ms !== undefined && row.default_cooldown_ms !== before?.default_cooldown_ms) {
        patch.default_cooldown_ms = row.default_cooldown_ms;
      }
      if (Object.keys(patch).length > 0) nextPolicies[kind] = patch;
    });
    setSaving(true);
    setPolicyFeedback(null);
    try {
      const next: OverrideShape = { ...overrides, policies: nextPolicies };
      await configAPI.updateServer({
        upstreamFailurePolicy: toServerFailurePolicy(next)
      }, { boundTarget: target });
      setDraft({});
      message.success('失败语义参数已保存并热生效');
      setPolicyFeedback({ tone: 'success', text: '已保存并热生效。' });
      await load();
    } catch (error) {
      const text = error instanceof Error ? `保存失败：${error.message}` : '保存失败';
      setPolicyFeedback({ tone: 'error', text });
    } finally {
      setSaving(false);
    }
  };

  const toggleSignal = useCallback(async (signal: FailureSemanticSignal, enabled: boolean) => {
    if (!isCurrent() || saving || loading || loadError) return;
    const next: OverrideShape = {
      ...overrides,
      policies: { ...(overrides.policies || {}) },
      signals: [...(overrides.signals || [])],
      disable: [...(overrides.disable || [])]
    };
    if (signal.source === 'global_override') {
      next.signals = (next.signals || []).map((entry) =>
        entry.id === signal.id ? { ...entry, enabled } : entry
      );
    } else if (enabled) {
      next.disable = (next.disable || []).filter((id) => id !== signal.id);
    } else if (!(next.disable || []).includes(signal.id)) {
      next.disable = [...(next.disable || []), signal.id];
    }
    setSaving(true);
    setSignalFeedback(null);
    try {
      await configAPI.updateServer({ upstreamFailurePolicy: toServerFailurePolicy(next) }, { boundTarget: target });
      setSignalFeedback({ tone: 'success', text: `已${enabled ? '启用' : '停用'}信号 ${signal.id} 并热生效。` });
      await load();
    } catch (error) {
      setSignalFeedback({
        tone: 'error',
        text: error instanceof Error ? `更新信号状态失败：${error.message}` : '更新信号状态失败'
      });
    } finally {
      setSaving(false);
    }
  }, [load, overrides, isCurrent, target, saving, loading, loadError]);

  return (
    <div className={`failure-semantics-panel ${styles.panel}`}>
      <section className={`${styles.scopeBar} hud-panel hud-panel--sm`} aria-label="失败语义范围">
        <div className={styles.scopeHeading}>
          <h2 className={styles.scopeTitle}>失败语义范围</h2>
          <p className={styles.scopeDesc}>筛选仅影响显示。策略与信号修改作用于当前 Server 的整个网关。</p>
        </div>
        <div className={styles.scopeControls}>
          <Select
            id="failure-semantics-provider"
            aria-label="Provider 筛选"
            className={styles.scopeSelect}
            value={provider}
            options={providerOptions}
            onChange={setProvider}
            placeholder="全部 Provider"
          />
          <Button icon={<ReloadOutlined />} loading={loading} disabled={saving || (dirtyCount > 0 && !loadError)} onClick={() => void load()}>
            刷新配置
          </Button>
        </div>
      </section>

      <Tabs
        className={styles.innerTabs}
        activeKey={tab}
        animated={{ inkBar: true, tabPane: true }}
        onChange={setTab}
        items={[
          {
            key: 'policies',
            label: `语义与策略 (${policyRows.length})`,
            children: (
              <PolicyTableSection
                policyRows={policyRows}
                overrides={overrides}
                draft={draft}
                dirtyCount={dirtyCount}
                loading={loading}
                saving={saving}
                loadError={loadError}
                feedback={policyFeedback}
                onUpdateDraft={updateDraft}
                onSave={() => void savePolicies()}
                onReset={() => {
                  setDraft({});
                  setPolicyFeedback(null);
                }}
                onReload={() => { if (!saving) void load(); }}
              />
            )
          },
          {
            key: 'signals',
            label: `信号表 (${visibleSignals.length})`,
            children: (
              <SignalTableSection
                signals={visibleSignals}
                overrides={overrides}
                loading={loading}
                saving={saving}
                feedback={signalFeedback}
                onToggle={(signal, enabled) => void toggleSignal(signal, enabled)}
              />
            )
          },
          {
            key: 'hits',
            label: '最近命中',
            children: (
              <HitsTableSection
                hits={hits}
                accountByRef={accountByRef}
                dropped={dropped}
                loading={hitsLoading}
                error={hitsError}
                onReload={() => void loadHits()}
              />
            )
          }
        ]}
      />
    </div>
  );
};

export default FailureSemantics;
