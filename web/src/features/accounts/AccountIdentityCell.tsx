import React from 'react';
import { Tooltip, message } from 'antd';
import { CopyOutlined } from '@ant-design/icons';
import type { Account } from '@/types';
import ProviderIcon from '@/components/chat/ProviderIcon';
import { buildAccountCliCommand } from '@/features/accounts/AccountCliId';
import { getAccountIdentityLabel } from '@/utils/account-labels';
import { writeClipboardText } from '@/utils/clipboard';
import styles from './AccountIdentityCell.module.css';

export interface AccountIdentityParts {
  resolvedProvider: string;
  cliId: string;
  cliCommand: string;
  accountHint: string;
  hasCliIdentity: boolean;
}

export function resolveAccountIdentityParts(
  _accountRef: string,
  account?: Account,
  fallbackProvider?: string
): AccountIdentityParts {
  const cleanFallback = fallbackProvider && fallbackProvider !== 'all' ? fallbackProvider : '';
  const resolvedProvider = String(account?.provider || cleanFallback || '').trim();
  const cliId = String(account?.displayId || '').trim();
  const cliCommand = account
    ? buildAccountCliCommand(account)
    : (resolvedProvider && cliId ? `aih ${resolvedProvider} ${cliId}` : '');
  const vendorLabel = String(account?.vendor?.vendorLabel || '').trim();
  const identity = account ? String(getAccountIdentityLabel(account) || '').trim() : '';
  const usableIdentity = identity && identity !== '账号待识别' && identity !== 'API Key' ? identity : '';
  const accountHint = vendorLabel && usableIdentity && usableIdentity !== vendorLabel
    ? `${vendorLabel} · ${usableIdentity}`
    : (vendorLabel || usableIdentity);
  const hasCliIdentity = Boolean(resolvedProvider && cliId);
  return {
    resolvedProvider,
    cliId,
    cliCommand,
    accountHint,
    hasCliIdentity
  };
}

/** 用于下拉筛选器展示：`claude#25 (CLI) · 千问 Token Plan` 或回退 `acct_...`。 */
export function formatAccountOptionLabel(account: Account): string {
  const { resolvedProvider, cliId, accountHint, hasCliIdentity } = resolveAccountIdentityParts(
    account.accountRef,
    account
  );
  if (hasCliIdentity) {
    const head = `${resolvedProvider}#${cliId} (CLI)`;
    return accountHint ? `${head} · ${accountHint}` : `${head} · ${account.accountRef}`;
  }
  const head = resolvedProvider || account.accountRef;
  return accountHint ? `${head} · ${accountHint}` : head;
}

function copyIdentityText(text: string, event: React.MouseEvent) {
  event.stopPropagation();
  void writeClipboardText(text)
    .then(() => message.success(`已复制：${text}`))
    .catch(() => message.error('复制失败'));
}

export interface AccountIdentityCellProps {
  accountRef: string;
  account?: Account;
  fallbackProvider?: string;
  /** stacked：表格双行主次布局；inline：单行紧凑展示（如请求明细副行）。 */
  layout?: 'stacked' | 'inline';
  /** 是否渲染可点击复制的 button；嵌套在外部 button 内时必须传 false。 */
  interactive?: boolean;
}

/**
 * 统一账号身份展示：`provider#id [CLI]`（主）+ `accid`（次）。
 */
export const AccountIdentityCell: React.FC<AccountIdentityCellProps> = ({
  accountRef,
  account,
  fallbackProvider,
  layout = 'stacked',
  interactive = layout === 'stacked'
}) => {
  const {
    resolvedProvider,
    cliId,
    cliCommand,
    accountHint,
    hasCliIdentity
  } = resolveAccountIdentityParts(accountRef, account, fallbackProvider);
  const refText = accountRef || '—';
  const iconSize = layout === 'inline' ? 13 : 14;

  const primaryTooltip = hasCliIdentity
    ? (interactive
      ? (accountHint ? `点击复制 ${cliCommand}（${accountHint}）` : `点击复制 ${cliCommand}`)
      : (accountHint ? `${cliCommand}（${accountHint}）` : cliCommand))
    : (accountHint || resolvedProvider || refText);

  const primaryInner = hasCliIdentity ? (
    <>
      <ProviderIcon provider={resolvedProvider} size={iconSize} />
      <span className={styles.primaryLabel}>
        <span className={styles.providerName}>{resolvedProvider}</span>
        <span className={styles.cliNum}>#{cliId}</span>
      </span>
      <span className={styles.cliBadge}>CLI</span>
    </>
  ) : resolvedProvider ? (
    <>
      <ProviderIcon provider={resolvedProvider} size={iconSize} />
      <span className={styles.providerName}>{resolvedProvider}</span>
    </>
  ) : (
    <>
      <span className={styles.refText}>{refText}</span>
      {interactive && accountRef ? <CopyOutlined className={styles.copyHintIcon} /> : null}
    </>
  );

  if (layout === 'inline') {
    return (
      <span className={styles.inline} title={accountRef ? `${primaryTooltip} · ${accountRef}` : primaryTooltip}>
        <span className={styles.primaryStatic}>
          {primaryInner}
        </span>
        {(hasCliIdentity || resolvedProvider) && accountRef ? (
          <>
            <span className={styles.inlineDot} aria-hidden="true">·</span>
            <span className={styles.refText}>{accountRef}</span>
          </>
        ) : null}
      </span>
    );
  }

  return (
    <div className={styles.stacked}>
      <div className={styles.primaryRow}>
        {interactive && (hasCliIdentity ? cliCommand : (!resolvedProvider && accountRef)) ? (
          <Tooltip title={hasCliIdentity ? primaryTooltip : `点击复制账号 ID：${accountRef}`} mouseEnterDelay={0.35}>
            <button
              type="button"
              className={styles.primaryBtn}
              aria-label={hasCliIdentity ? `复制 ${cliCommand}` : `复制账号 ID ${accountRef}`}
              onClick={(event) => copyIdentityText(hasCliIdentity ? cliCommand : accountRef, event)}
            >
              {primaryInner}
            </button>
          </Tooltip>
        ) : (
          <Tooltip title={primaryTooltip} mouseEnterDelay={0.35}>
            <span className={styles.primaryStatic}>
              {primaryInner}
            </span>
          </Tooltip>
        )}
      </div>

      {(hasCliIdentity || resolvedProvider) && accountRef ? (
        interactive ? (
          <Tooltip title={`点击复制账号 ID：${accountRef}`} mouseEnterDelay={0.35}>
            <button
              type="button"
              className={styles.secondaryBtn}
              aria-label={`复制账号 ID ${accountRef}`}
              onClick={(event) => copyIdentityText(accountRef, event)}
            >
              <span className={styles.refText}>{accountRef}</span>
              <CopyOutlined className={styles.copyHintIcon} />
            </button>
          </Tooltip>
        ) : (
          <span className={styles.secondaryStatic} title={accountRef}>
            <span className={styles.refText}>{accountRef}</span>
          </span>
        )
      ) : null}
    </div>
  );
};

export default AccountIdentityCell;
