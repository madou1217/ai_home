import { writeClipboardText } from '@/utils/clipboard';
import { Drawer, Space, Tabs, Tooltip, Typography, message } from 'antd';
import type { ProColumns } from '@ant-design/pro-components';
import { CopyOutlined, QuestionCircleOutlined } from '@ant-design/icons';

import ProviderIcon, { providerNames } from '@/components/chat/ProviderIcon';
import HudStateView from '@/components/hud/HudStateView';
import ListTable from '@/components/ui/ListTable';
import Button from '@/components/ui/AppButton';
import type {
  Account,
  ModelUsageAccountRow,
  ModelUsageBreakdownResponse,
  ModelUsageModelRow,
  ModelUsageSessionRow,
  Provider
} from '@/types';
import {
  formatAccountScope,
  formatCacheRate,
  formatCost,
  formatModelShortName,
  formatTokens,
  getCacheTokens
} from './model-usage-presentation';

const { Text } = Typography;

export type UsageBreakdownTarget =
  | { kind: 'model'; row: ModelUsageModelRow }
  | { kind: 'session'; row: ModelUsageSessionRow };

interface UsageBreakdownDrawerProps {
  target: UsageBreakdownTarget | null;
  data: ModelUsageBreakdownResponse | null;
  loading: boolean;
  error: string;
  onRetry: () => void;
  onLedger?: (accountRef?: string) => void;
  accountsByRef: Map<string, Account>;
  onClose: () => void;
}

function shortAccountRef(accountRef: string) {
  return accountRef.length > 13 ? `${accountRef.slice(0, 9)}…${accountRef.slice(-4)}` : accountRef;
}

function renderProvider(provider: Provider | '') {
  if (!provider) return null;
  return <ProviderIcon provider={provider} size={16} />;
}

function renderModelName(value: string) {
  const fullName = String(value || '').trim();
  if (!fullName) return '-';
  return <Tooltip title={fullName}>{formatModelShortName(fullName)}</Tooltip>;
}

function renderModelNames(models: string[]) {
  const names = models.map((model) => String(model || '').trim()).filter(Boolean);
  if (!names.length) return '-';
  return (
    <Tooltip title={names.join(' · ')}>
      <span>{names.map((model) => formatModelShortName(model)).join(' · ')}</span>
    </Tooltip>
  );
}

export default function UsageBreakdownDrawer({
  target,
  data,
  loading,
  error,
  onRetry,
  onLedger,
  accountsByRef,
  onClose
}: UsageBreakdownDrawerProps) {
  const summary = data?.summary;
  const title = target?.kind === 'model'
    ? (
      <span>
        模型分量 · {providerNames[target.row.provider] || target.row.provider} ·{' '}
        {renderModelName(target.row.model)}
      </span>
    )
    : target?.kind === 'session'
      ? `会话分量 · ${target.row.project || target.row.sessionId}`
      : '用量分量';

  const copySessionId = async () => {
    if (!target || target.kind !== 'session') return;
    try {
      await writeClipboardText(target.row.sessionId);
      message.success('会话 ID 已复制');
    } catch {
      message.error('复制失败');
    }
  };

  const accountColumns: ProColumns<ModelUsageAccountRow>[] = [
    {
      title: '账号',
      key: 'account',
      width: 250,
      render: (_, row) => {
        if (!row.accountRef) {
          return (
            <Space size={7}>
              <QuestionCircleOutlined />
              <span>未归属</span>
              <Tooltip title="历史或非 AIH 管理会话缺少可审计账号证据，因此不做猜测。">
                <Text type="secondary">为什么？</Text>
              </Tooltip>
            </Space>
          );
        }
        const account = accountsByRef.get(row.accountRef);
        const provider = account?.provider || row.accountProvider;
        const label = account?.displayName || account?.email || `账号 ${shortAccountRef(row.accountRef)}`;
        return (
          <div className="usage-account-identity">
            <span className="usage-account-provider">{renderProvider(provider)}</span>
            <span>
              <strong>{label}</strong>
              <small>{shortAccountRef(row.accountRef)}</small>
            </span>
          </div>
        );
      }
    },
    {
      title: '模型',
      key: 'models',
      width: 180,
      ellipsis: true,
      render: (_, row) => renderModelNames(row.models.map((model) => model.model))
    },
    {
      title: '调用', dataIndex: 'calls', width: 86, align: 'right',
      render: (_, row) => onLedger && row.accountRef ? (
        <Button type="link" size="small" aria-label={`核对该账号 ${row.calls} 条入账`} onClick={() => onLedger(row.accountRef)}>
          {row.calls}
        </Button>
      ) : row.calls
    },
    {
      title: '普通输入',
      dataIndex: 'inputTokens',
      width: 96,
      align: 'right',
      render: (_, row) => formatTokens(row.inputTokens)
    },
    {
      title: '普通输出',
      dataIndex: 'outputTokens',
      width: 96,
      align: 'right',
      render: (_, row) => formatTokens(row.outputTokens)
    },
    {
      title: '推理', dataIndex: 'reasoningOutputTokens', width: 90, align: 'right',
      render: (_, row) => formatTokens(row.reasoningOutputTokens)
    },
    {
      title: '缓存',
      key: 'cache',
      width: 96,
      align: 'right',
      render: (_, row) => (
        <Tooltip title={`读取 ${formatTokens(row.cacheReadInputTokens)} · 写入 ${formatTokens(row.cacheCreationInputTokens)}`}>
          <span>{formatTokens(getCacheTokens(row))}</span>
        </Tooltip>
      )
    },
    {
      title: '缓存率',
      dataIndex: 'cacheHitRate',
      width: 92,
      align: 'right',
      render: (_, row) => formatCacheRate(row.cacheHitRate)
    },
    {
      title: 'Tokens',
      dataIndex: 'totalTokens',
      width: 100,
      align: 'right',
      render: (_, row) => row.totalTokens.toLocaleString()
    },
    {
      title: '成本',
      dataIndex: 'costUsd',
      width: 100,
      align: 'right',
      render: (_, row) => row.costUsd > 0 ? formatCost(row.costUsd) : '—'
    }
  ];

  const modelColumns: ProColumns<ModelUsageModelRow>[] = [
    {
      title: 'Provider',
      dataIndex: 'provider',
      width: 130,
      render: (_, row) => {
        const provider = row.provider;
        return (
          <Space size={6}>
            <ProviderIcon provider={provider} size={14} />
            <span>{providerNames[provider] || provider}</span>
          </Space>
        );
      }
    },
    {
      title: '模型',
      dataIndex: 'model',
      ellipsis: true,
      // The first render argument is ProTable's React cell node, not the raw
      // model id. Use the row value to avoid coercing that node to
      // "[object Object]".
      render: (_, row) => renderModelName(row.model)
    },
    { title: '调用', dataIndex: 'calls', width: 78, align: 'right' },
    {
      title: '普通输入',
      dataIndex: 'inputTokens',
      width: 96,
      align: 'right',
      render: (_, row) => formatTokens(row.inputTokens)
    },
    {
      title: '普通输出',
      dataIndex: 'outputTokens',
      width: 96,
      align: 'right',
      render: (_, row) => formatTokens(row.outputTokens)
    },
    {
      title: '推理', dataIndex: 'reasoningOutputTokens', width: 90, align: 'right',
      render: (_, row) => formatTokens(row.reasoningOutputTokens)
    },
    {
      title: '缓存',
      key: 'cache',
      width: 96,
      align: 'right',
      render: (_, row) => formatTokens(getCacheTokens(row))
    },
    {
      title: '缓存率',
      dataIndex: 'cacheHitRate',
      width: 92,
      align: 'right',
      render: (_, row) => formatCacheRate(row.cacheHitRate)
    },
    {
      title: 'Tokens',
      dataIndex: 'totalTokens',
      width: 100,
      align: 'right',
      render: (_, row) => row.totalTokens.toLocaleString()
    },
    {
      title: '成本',
      dataIndex: 'costUsd',
      width: 100,
      align: 'right',
      render: (_, row) => row.costUsd > 0 ? formatCost(row.costUsd) : '—'
    }
  ];

  return (
    <Drawer
      title={title}
      extra={onLedger && target && <Button onClick={() => onLedger()}>核对 {target.row.calls.toLocaleString()} 条入账</Button>}
      open={Boolean(target)}
      onClose={onClose}
      width={1040}
      destroyOnClose
    >
      {target?.kind === 'session' ? (
        <div className="usage-breakdown-context">
          <Text code>{target.row.sessionId}</Text>
          <Button type="text" size="small" icon={<CopyOutlined />} onClick={copySessionId}>
            复制
          </Button>
          {target.row.cwd ? <Text type="secondary" className="usage-breakdown-cwd">{target.row.cwd}</Text> : null}
        </div>
      ) : null}

      {loading ? (
        <div className="usage-breakdown-loading">
          <HudStateView variant="loading" compact code="SYS // BREAKDOWN" title="正在聚合用量分量…" />
        </div>
      ) : error ? (
        <div role="status">{error} <Button onClick={onRetry}>重试</Button></div>
      ) : data && summary ? (
        <>
          <div className="usage-breakdown-summary">
            <div><span>账号范围</span><strong>{formatAccountScope(summary.accountCount, summary.unattributedCalls)}</strong></div>
            <div><span>总 Tokens</span><strong title={summary.totalTokens.toLocaleString()}>{formatTokens(summary.totalTokens)}</strong></div>
            <div><span>普通输入</span><strong>{formatTokens(summary.inputTokens)}</strong></div>
            <div><span>普通输出</span><strong>{formatTokens(summary.outputTokens)}</strong></div>
            <div><span>推理</span><strong>{formatTokens(summary.reasoningOutputTokens)}</strong></div>
            <div><span>缓存</span><strong>{formatTokens(getCacheTokens(summary))}</strong></div>
            <div><span>缓存率</span><strong>{formatCacheRate(summary.cacheHitRate)}</strong></div>
            <div className="usage-breakdown-summary-cost"><span>估算成本</span><strong>{summary.costUsd > 0 ? formatCost(summary.costUsd) : '—'}</strong></div>
          </div>
          <Tabs
            animated={{ inkBar: true, tabPane: true }}
            items={[
              {
                key: 'accounts',
                label: `账号分量 (${data.accounts.length})`,
                children: data.accounts.length > 0 ? (
                  <ListTable<ModelUsageAccountRow>
                    rowKey={(row) => row.accountRef || '__unattributed__'}
                    columns={accountColumns}
                    dataSource={data.accounts}
                    scroll={{ x: 1180 }}
                  />
                ) : <HudStateView compact code="NO_ACCOUNTS" title="暂无账号分量" />
              },
              {
                key: 'models',
                label: `模型分量 (${data.models.length})`,
                children: data.models.length > 0 ? (
                  <ListTable<ModelUsageModelRow>
                    rowKey={(row) => `${row.provider}:${row.model}`}
                    columns={modelColumns}
                    dataSource={data.models}
                    scroll={{ x: 1050 }}
                  />
                ) : <HudStateView compact code="NO_MODELS" title="暂无模型分量" />
              }
            ]}
          />
        </>
      ) : (
        <HudStateView compact code="NO_BREAKDOWN" title="暂无分量数据" />
      )}
    </Drawer>
  );
}
