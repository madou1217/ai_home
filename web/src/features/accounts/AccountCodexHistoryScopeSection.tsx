import { useEffect, useState } from 'react';
import { Button, Select, Space, Spin, Tag, Typography } from 'antd';

import type { Account, CodexHistoryScopeMode, CodexHistoryScopeResponse } from '@/types';
import { accountsAPI } from '@/services/api';

const MODE_LABELS: Record<Exclude<CodexHistoryScopeMode, ''>, string> = {
  shared: '共享（同项目所有账号互相可见）',
  isolated: '隔离（只看本账号创建的会话）',
  inherit: '透传（沿用 Codex 客户端的值）'
};

const SOURCE_LABELS: Record<CodexHistoryScopeResponse['resolution']['source'], string> = {
  launch: '本次启动',
  account: '账号设置',
  global: '全局设置',
  default: '默认'
};

const modeOptions = (unsetLabel: string) => [
  { value: '', label: unsetLabel },
  ...(Object.keys(MODE_LABELS) as Array<Exclude<CodexHistoryScopeMode, ''>>).map((value) => ({
    value,
    label: MODE_LABELS[value]
  }))
];

/**
 * Codex /resume 会话范围：账号级持久设置 + 全局默认。原生 codex 使用 set-default
 * 账号的设置；单次启动可用 `aih codex <id> --history-scope=<mode>` 覆盖。
 */
export function AccountCodexHistoryScopeSection({ account }: { account: Account | null }) {
  const [data, setData] = useState<CodexHistoryScopeResponse | null>(null);
  const [accountMode, setAccountMode] = useState<CodexHistoryScopeMode>('');
  const [globalMode, setGlobalMode] = useState<CodexHistoryScopeMode>('');
  const [loading, setLoading] = useState(false);
  const [saving, setSaving] = useState(false);
  const [message, setMessage] = useState('');
  const [error, setError] = useState('');

  const apply = (response: CodexHistoryScopeResponse) => {
    setData(response);
    setAccountMode(response.resolution.account ?? '');
    setGlobalMode(response.resolution.global ?? '');
  };

  useEffect(() => {
    if (!account) return;
    let alive = true;
    setLoading(true);
    setMessage('');
    setError('');
    accountsAPI
      .getCodexHistoryScope(account.accountRef)
      .then((response) => {
        if (alive) apply(response);
      })
      .catch((cause: unknown) => {
        if (alive) setError(cause instanceof Error ? cause.message : String(cause));
      })
      .finally(() => {
        if (alive) setLoading(false);
      });
    return () => {
      alive = false;
    };
  }, [account?.accountRef]);

  if (!account) return null;

  const save = async () => {
    setSaving(true);
    setMessage('');
    setError('');
    try {
      if ((data?.resolution.global ?? '') !== globalMode) {
        await accountsAPI.saveCodexGlobalHistoryScope(globalMode);
      }
      apply(await accountsAPI.saveCodexHistoryScope(account.accountRef, accountMode));
      setMessage('已保存；新启动的 Codex 终端生效。');
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : String(cause));
    } finally {
      setSaving(false);
    }
  };

  const resolution = data?.resolution;
  return (
    <Spin spinning={loading}>
      <Space direction="vertical" size={16} style={{ width: '100%' }}>
        <Space align="center" size={12} wrap>
          <Typography.Text strong style={{ display: 'inline-block', width: 72 }}>本账号</Typography.Text>
          <Select
            value={accountMode}
            style={{ width: 340 }}
            onChange={(value) => setAccountMode(value)}
            options={modeOptions('跟随全局')}
          />
        </Space>
        <Space align="center" size={12} wrap>
          <Typography.Text strong style={{ display: 'inline-block', width: 72 }}>全局默认</Typography.Text>
          <Select
            value={globalMode}
            style={{ width: 340 }}
            onChange={(value) => setGlobalMode(value)}
            options={modeOptions(`未设置（${MODE_LABELS[resolution?.default ?? 'shared']}）`)}
          />
          <Typography.Text type="secondary">影响所有 Codex 账号</Typography.Text>
        </Space>
        {resolution && (
          <Space align="center" size={8} wrap>
            <Typography.Text type="secondary">当前生效</Typography.Text>
            <Tag color={resolution.effective === 'isolated' ? 'orange' : 'green'}>{MODE_LABELS[resolution.effective]}</Tag>
            <Typography.Text type="secondary">来源：{SOURCE_LABELS[resolution.source]}</Typography.Text>
          </Space>
        )}
        <Typography.Text type="secondary">
          原生 codex 使用默认账号（set-default）的设置；单次启动可用 aih codex &lt;id&gt; --history-scope=isolated 覆盖。
        </Typography.Text>
        <Space align="center" size={12}>
          <Button type="primary" loading={saving} onClick={() => void save()}>保存</Button>
          {message && <Typography.Text type="success">{message}</Typography.Text>}
          {error && <Typography.Text type="danger">{error}</Typography.Text>}
        </Space>
      </Space>
    </Spin>
  );
}
