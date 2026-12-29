import { memo, useState } from 'react';
import { Button, Popover, Tag } from 'antd';
import { FingerprintIcon } from './FingerprintIcon';
import type { ProviderFingerprintPolicy } from '@/types';
import { describeAccountEgress } from '@/features/egress-upstream/egress-upstream-presentation';
import type { AccountEgressEntry } from '@/features/egress-upstream/use-account-egress-summary';

interface AccountFingerprintBadgeProps {
  accountRef: string;
  policy: ProviderFingerprintPolicy | undefined;
  entry: AccountEgressEntry | undefined;
  onOpen?: () => void;
}

interface FingerprintFactor {
  label: string;
  value: string;
}

// 稳定展示用短 hash：同一组因素得到同一值，换出口/版本会变化。
// 只用于列表对比，不是安全哈希。
function fnvIndex(value: string, count: number): number {
  if (count <= 0) return -1;
  let hash = 2166136261;
  for (let index = 0; index < value.length; index += 1) {
    hash ^= value.charCodeAt(index);
    hash = Math.imul(hash, 16777619);
  }
  return (hash >>> 0) % count;
}

function shortFingerprint(value: string): string {
  let hash = 2166136261;
  for (let index = 0; index < value.length; index += 1) {
    hash ^= value.charCodeAt(index);
    hash = Math.imul(hash, 16777619);
  }
  return (hash >>> 0).toString(16).padStart(8, '0');
}

/**
 * OAuth 账号的出站请求指纹徽标。
 *
 * 版本/TLS/头策略由服务端指纹接口下发；同一 Provider 的账号共用这套客户端策略，
 * 出口不同会得到不同指纹 hash。点击展开因素清单。
 */
export const AccountFingerprintBadge = memo(function AccountFingerprintBadge({
  accountRef,
  policy,
  entry,
  onOpen,
}: AccountFingerprintBadgeProps) {
  const [popoverOpen, setPopoverOpen] = useState(false);
  if (!policy) return null;
  const egress = entry ? describeAccountEgress(entry.account) : null;
  const egressValue = egress
    ? [egress.label, egress.detail].filter(Boolean).join(' · ')
    : '未设置 · 默认网络';
  const accountSession = policy.session === 'account-scoped' ? accountRef : '';
  const tlsIndex = policy.tlsProfiles?.length ? fnvIndex(accountRef, policy.tlsProfiles.length) : -1;
  const tlsProfile = tlsIndex >= 0 ? (policy.tlsProfiles?.[tlsIndex] || '') : '';
  const tlsValue = tlsProfile ? policy.tls + ' · ' + tlsProfile : (policy.tls || '未知');
  const fingerprint = shortFingerprint([
    policy.provider,
    policy.version,
    policy.client,
    policy.tls,
    policy.headers,
    policy.session,
    accountSession,
    tlsProfile,
    egressValue,
  ].join('|'));
  const factors: FingerprintFactor[] = [
    { label: '指纹值', value: fingerprint },
    { label: '客户端', value: policy.client || '未知' },
    { label: '版本', value: policy.version || '未知' },
    { label: 'TLS', value: tlsValue },
    { label: '请求头', value: policy.headers || '未知' },
    { label: '出口', value: egressValue },
    {
      label: '会话',
      value: policy.session === 'account-scoped'
        ? 'account-scoped · ' + accountRef.slice(-6)
        : (policy.session || '未知'),
    },
  ];
  if (policy.hop) factors.push({ label: 'Hop', value: policy.hop });
  const tone = entry?.account.network?.status === 'denied' ? 'error' : entry?.account.egress ? 'processing' : 'default';
  const content = (
    <div style={{ width: 300 }}>
      <div style={{ fontSize: 13, fontWeight: 600, marginBottom: 4 }}>
        {policy.provider} 请求指纹
      </div>
      <div style={{ fontSize: 12, color: 'var(--text-secondary, #888)', marginBottom: 8 }}>
        客户端身份由服务端按 Provider 下发；账号级设备/会话与出口不同则 hash 不同。
      </div>
      <div style={{ display: 'grid', gridTemplateColumns: '56px 1fr', gap: '6px 10px', fontSize: 12 }}>
        {factors.map((factor) => (
          <div key={factor.label} style={{ display: 'contents' }}>
            <span style={{ color: 'var(--text-secondary, #888)' }}>{factor.label}</span>
            <span style={{ wordBreak: 'break-word' }}>{factor.value}</span>
          </div>
        ))}
      </div>
      {onOpen && (
        <Button
          type="link"
          size="small"
          className="fingerprint-popover-action"
          onClick={(event) => {
            event.preventDefault();
            event.stopPropagation();
            // 先关掉指纹气泡，再打开运行设置弹窗，避免 Popover 悬浮在 Modal 上层遮挡表单。
            setPopoverOpen(false);
            onOpen();
          }}
        >
          设置账号出口
        </Button>
      )}
    </div>
  );
  return (
    <Popover content={content} trigger="click" placement="bottomLeft" open={popoverOpen} onOpenChange={setPopoverOpen}>
      <Tag
        color={tone}
        icon={<FingerprintIcon />}
        className="account-fingerprint-badge"
        role="button"
        tabIndex={0}
        aria-label={'查看 ' + policy.provider + ' 请求指纹'}
        style={{ cursor: 'pointer', margin: 0 }}
        onClick={(event) => event.stopPropagation()}
        onKeyDown={(event) => {
          if (event.key === 'Escape') {
            setPopoverOpen(false);
            return;
          }
          if (event.key !== 'Enter' && event.key !== ' ') return;
          event.preventDefault();
          event.stopPropagation();
          setPopoverOpen((prev) => !prev);
        }}
      />
    </Popover>
  );
});
