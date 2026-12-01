import { memo } from 'react';
import { Button, Popover, Tag } from 'antd';
import { IdcardOutlined } from '@ant-design/icons';
import type { Account } from '@/types';
import { describeAccountEgress } from '@/features/egress-upstream/egress-upstream-presentation';
import type { AccountEgressEntry } from '@/features/egress-upstream/use-account-egress-summary';

interface AccountFingerprintBadgeProps {
  account: Account;
  entry: AccountEgressEntry | undefined;
  onOpen: () => void;
}

interface FingerprintFactor {
  label: string;
  value: string;
}

/**
 * Codex 出站请求指纹徽标。
 *
 * 账号列表里每个 codex 账号都显示同一套客户端指纹（统一最新版本 / 官方头 / Go TLS），
 * 差异只在出口。点击展开因素清单，避免在列表行里铺开一大块说明。
 */
export const AccountFingerprintBadge = memo(function AccountFingerprintBadge({
  account,
  entry,
  onOpen,
}: AccountFingerprintBadgeProps) {
  if (account.provider !== 'codex') return null;
  const egress = entry ? describeAccountEgress(entry.account) : null;
  const egressValue = egress
    ? [egress.label, egress.detail].filter(Boolean).join(' · ')
    : '未设置 · 默认网络';
  const factors: FingerprintFactor[] = [
    { label: '客户端', value: 'codex_cli_rs（统一最新）' },
    { label: '版本', value: '由服务端解析器统一，账号间无差异' },
    { label: 'TLS', value: 'Go stdlib / HTTP2' },
    { label: '请求头', value: '官方 Codex 头；不发 X-Aih-*' },
    { label: '出口', value: egressValue },
    { label: '会话', value: 'client session（换号复用）' },
    { label: 'Hop', value: '仅 API-key 中继' },
  ];
  const tone = entry?.account.network?.status === 'denied' ? 'error' : entry?.account.egress ? 'processing' : 'default';
  const content = (
    <div style={{ width: 300 }}>
      <div style={{ fontSize: 13, fontWeight: 600, marginBottom: 4 }}>Codex 请求指纹</div>
      <div style={{ fontSize: 12, color: 'var(--text-secondary, #888)', marginBottom: 8 }}>
        codex 账号共用同一套客户端指纹；差异主要在出口 IP。换号时 Session/Thread 仍沿用客户端值。
      </div>
      <div style={{ display: 'grid', gridTemplateColumns: '56px 1fr', gap: '6px 10px', fontSize: 12 }}>
        {factors.map((factor) => (
          <div key={factor.label} style={{ display: 'contents' }}>
            <span style={{ color: 'var(--text-secondary, #888)' }}>{factor.label}</span>
            <span style={{ wordBreak: 'break-word' }}>{factor.value}</span>
          </div>
        ))}
      </div>
      <Button type="link" size="small" style={{ padding: '6px 0 0' }} onClick={onOpen}>
        设置账号出口
      </Button>
    </div>
  );
  return (
    <Popover content={content} trigger="click" placement="bottomLeft">
      <Tag
        color={tone}
        icon={<IdcardOutlined />}
        className="account-fingerprint-badge"
        role="button"
        tabIndex={0}
        aria-label="查看 Codex 请求指纹"
        style={{ cursor: 'pointer', margin: 0 }}
        onClick={(event) => event.stopPropagation()}
        onKeyDown={(event) => {
          if (event.key !== 'Enter' && event.key !== ' ') return;
          event.preventDefault();
          event.stopPropagation();
        }}
      >
        指纹
      </Tag>
    </Popover>
  );
});
