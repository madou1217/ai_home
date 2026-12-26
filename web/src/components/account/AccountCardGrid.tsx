import { memo, type ReactNode } from 'react';
import { useFlipReorder } from '@/hooks/use-flip-reorder';
import { Checkbox, Dropdown, Tag, Tooltip, type MenuProps } from 'antd';
import Button from '@/components/ui/AppButton';
import {
  CopyOutlined,
  MoreOutlined,
  DesktopOutlined,
  CodeOutlined,
  SyncOutlined,
} from '@ant-design/icons';
import type { Account, ManagementAccountActivity, Provider } from '@/types';
import AccountRefreshLogo from '@/features/accounts/AccountRefreshLogo';
import AccountSubscriptionLines from '@/features/accounts/AccountSubscriptionLines';
import { RotatingAccountTitle } from '@/features/accounts/RotatingAccountTitle';
import { AccountCliId } from '@/features/accounts/AccountCliId';
import {
  getAccountSecondaryLabel,
  getPlanTagColor,
  getPlanTagLabels,
  renderAccountDisplayBadge,
  renderAccountLoginTypeTag,
  renderAccountRegionTag,
  renderAccountVendorTag,
  renderAccountRoleIcons,
} from '@/features/accounts/AccountBadges';
import { canCopyAccountEmail, requiresAccountReauth } from '@/features/accounts/account-state';
import TokenUsageCell from './TokenUsageCell';
import HudStateView from '@/components/hud/HudStateView';
import HudSkeleton from '@/components/ui/HudSkeleton';
import { formatTimeCell } from '@/utils/datetime';
import styles from './AccountCardGrid.module.css';

interface AccountCardGridProps {
  accounts: Account[];
  provider: Provider;
  loading?: boolean;
  getActivity: (account: Account) => ManagementAccountActivity | null;
  onRefresh: (account: Account) => void;
  isRefreshing: (account: Account) => boolean;
  /** 健康红绿图标（悬停看 90 天 / 24 小时明细），与列表账号列同一组件。 */
  renderHealth: (account: Account) => ReactNode;
  /** 剩余额度（全部窗口 + 消耗动效），与列表「剩余额度」列同一组件。 */
  renderUsage: (account: Account) => ReactNode;
  /** 标签行末尾的附加标签（例如出口徽标），与列表账号列同一组件。 */
  renderExtraTags?: (account: Account) => ReactNode;
  /** ⋮ 菜单与列表操作列共用同一套 items + 点击分发。 */
  getMenuItems: (account: Account) => MenuProps['items'];
  onMenuClick: (account: Account, key: string) => void;
  onCopy: (account: Account) => void;
  isDesktopSupported: (account: Account) => boolean;
  onOpenApp: (account: Account) => void;
  onOpenCli: (account: Account) => void;
  /** 订阅到期待确认时的「确认」动作（刷新额度），与列表同源。 */
  onConfirmSubscription?: (account: Account) => void;
  isConfirmingSubscription?: (account: Account) => boolean;
  /** 批量选择：选中的账号引用集合与勾选回调。 */
  selectedAccountRefs?: ReadonlySet<string>;
  onToggleSelect?: (accountRef: string) => void;
}

/**
 * 账号卡片网格（Cyber HUD）：信息与列表模式对齐——账号名 / 健康 / 订阅有效期 / 调度状态 /
 * 套餐 / 全部额度窗口 / Token 用量 / 上次使用。展示逻辑全部复用列表同源的徽章与单元格组件，
 * 卡片只负责排版，避免两套判定分叉（此前卡片自行推导“不可用”，与列表调度状态不一致）。
 */
export const AccountCardGrid = memo(function AccountCardGrid({
  accounts,
  provider,
  loading = false,
  getActivity,
  onRefresh,
  isRefreshing,
  renderHealth,
  renderUsage,
  renderExtraTags,
  getMenuItems,
  onMenuClick,
  onCopy,
  onConfirmSubscription,
  isConfirmingSubscription,
  isDesktopSupported,
  onOpenApp,
  onOpenCli,
  selectedAccountRefs,
  onToggleSelect,
}: AccountCardGridProps) {
  // 切换 provider / 状态筛选后卡片按 FLIP 滑到新位置（与列表模式的 FLIP 同一套）。
  const flipRef = useFlipReorder<HTMLDivElement>(accounts);
  if (accounts.length === 0 && loading) {
    return <HudSkeleton variant="account-cards" count={8} label="正在读取账号列表" />;
  }
  if (accounts.length === 0 && !loading) {
    return (
      <div key="empty" className={`${styles.emptyGrid} hud-panel hud-panel--sm`}>
        <HudStateView
          compact
          code="NO_ACCOUNTS"
          title={`暂无配置的 ${provider.toUpperCase()} 账号`}
          description="点击右上角添加账号或导入凭据即可接入网关调度池。"
        />
      </div>
    );
  }

  // 空态 ↔ 卡片网格两个分支的根都是 div，保持独立 key 避免 DOM 复用混乱。
  return (
    <div key="grid" ref={flipRef} className={styles.gridContainer}>
      {accounts.map((acc) => {
        const secondaryLabel = getAccountSecondaryLabel(acc);
        const lastUsed = formatTimeCell(acc.lastUsedAt);
        const requiresReauth = requiresAccountReauth(acc);

        const selected = Boolean(selectedAccountRefs?.has(acc.accountRef));

        return (
          <div
            key={acc.accountRef}
            data-flip-key={acc.accountRef}
            data-account-ref={acc.accountRef}
            className={`${styles.accountCard} hud-panel hud-panel--sm ${selected ? styles.accountCardSelected : ''}`.trim()}
          >
            <div className={styles.cardHeader}>
              {onToggleSelect ? (
                <Checkbox
                  className={styles.selectCheckbox}
                  checked={selected}
                  aria-label="选择账号"
                  onChange={() => onToggleSelect(acc.accountRef)}
                />
              ) : null}
              <div className={styles.avatarWrapper}>
                <AccountRefreshLogo account={acc} activity={getActivity(acc)} size={20} refreshing={isRefreshing(acc)} onRefresh={onRefresh} />
              </div>
              <div className={styles.accountInfo}>
                <div className={styles.titleRow}>
                  <strong className={styles.accountTitle}>
                    <RotatingAccountTitle record={acc} />
                  </strong>
                  <span className={styles.titleIcons}>
                    {renderHealth(acc)}
                    {renderAccountRoleIcons(acc)}
                    {canCopyAccountEmail(acc) ? (
                      <Tooltip title="复制账号">
                        <button type="button" className={styles.iconBtn} aria-label="复制账号" onClick={() => onCopy(acc)}>
                          <CopyOutlined />
                        </button>
                      </Tooltip>
                    ) : null}
                  </span>
                </div>
                <AccountCliId record={acc} className={styles.accountCliId} />
                {secondaryLabel ? <span className={styles.accountSubtitle}>{secondaryLabel}</span> : null}
                <AccountSubscriptionLines
                  record={acc}
                  onConfirm={onConfirmSubscription}
                  confirming={Boolean(isConfirmingSubscription && isConfirmingSubscription(acc))}
                />
              </div>
              <Dropdown
                menu={{ items: getMenuItems(acc), onClick: ({ key }) => onMenuClick(acc, String(key)) }}
                trigger={['click']}
                placement="bottomRight"
              >
                <Button type="text" shape="circle" size="small" icon={<MoreOutlined />} className={styles.moreBtn} />
              </Dropdown>
            </div>

            <div className={styles.cardBody}>
              <div className={styles.statusRow}>
                {renderAccountDisplayBadge(acc)}
                <span className={styles.tagGroup}>
                  {/* 套餐标签**逐个渲染**：后端会把叠加的多个套餐拼成 `A + B` 塞进
                      planType，整串当一个标签会随套餐增减变宽、且在窄列里被截断。
                      拆开后每个标签宽度稳定，行内自动换行。 */}
                  {getPlanTagLabels(acc).map((label) => (
                    <Tag key={label} color={getPlanTagColor(acc)} className={styles.planTag}>{label}</Tag>
                  ))}
                  {renderAccountRegionTag(acc)}
                  {renderAccountVendorTag(acc)}
                  {renderAccountLoginTypeTag(acc)}
                  {renderExtraTags ? renderExtraTags(acc) : null}
                </span>
              </div>
              <div className={styles.usageBlock}>{renderUsage(acc)}</div>
              <div className={styles.metaRow}>
                <TokenUsageCell usage={acc.tokenUsage} />
              </div>
            </div>

            <div className={styles.cardFooter}>
              <Tooltip title="仅统计经 aih server 成功转发的请求">
                <span className={styles.lastUsed}>
                  上次使用 {lastUsed ? lastUsed.relative : '—'}
                </span>
              </Tooltip>
              {requiresReauth ? (
                <Button size="small" icon={<SyncOutlined />} onClick={() => onMenuClick(acc, 'reauth')}>
                  重新登录
                </Button>
              ) : (
                <span className={styles.footerActions}>
                  <Tooltip title="快速进入 CLI 会话">
                    <Button size="small" icon={<CodeOutlined />} onClick={() => onOpenCli(acc)}>
                      终端
                    </Button>
                  </Tooltip>
                  {isDesktopSupported(acc) ? (
                    <Tooltip title="拉起官方桌面 App">
                      <Button size="small" icon={<DesktopOutlined />} onClick={() => onOpenApp(acc)}>
                        客户端
                      </Button>
                    </Tooltip>
                  ) : null}
                </span>
              )}
            </div>
          </div>
        );
      })}
    </div>
  );
});

export default AccountCardGrid;
