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
import type { Account, ManagementAccountActivity } from '@/types';
import type { AccountProviderFilter } from '@/features/accounts/account-view-model';
import AccountRefreshLogo from '@/features/accounts/AccountRefreshLogo';
import AccountSubscriptionLines from '@/features/accounts/AccountSubscriptionLines';
import { RotatingAccountTitle } from '@/features/accounts/RotatingAccountTitle';
import { AccountCliId } from '@/features/accounts/AccountCliId';
import {
  type AccountBadgeStatus,
  getAccountDisplayBadgeMeta,
  getAccountSecondaryLabel,
  getPlanTagColor,
  getPlanTagLabels,
  renderAccountDisplayBadge,
  renderAccountLoginTypeTag,
  renderAccountRegionTag,
  renderAccountVendorTag,
  renderAccountRoleIcons,
} from '@/features/accounts/AccountBadges';
import { canCopyAccountEmail, isAccountEnabled, requiresAccountReauth } from '@/features/accounts/account-state';
import { getFamilyLabel } from '@/providers/catalog';
import TokenUsageCell from './TokenUsageCell';
import HudStateView from '@/components/hud/HudStateView';
import HudSkeleton from '@/components/ui/HudSkeleton';
import { formatTimeCell } from '@/utils/datetime';
import styles from './AccountCardGrid.module.css';

type CardTone = 'ok' | 'warn' | 'danger' | 'info' | 'muted';

function resolveCardTone(status: AccountBadgeStatus): CardTone {
  switch (status) {
    case 'success':
      return 'ok';
    case 'warning':
      return 'warn';
    case 'error':
      return 'danger';
    case 'processing':
      return 'info';
    default:
      return 'muted';
  }
}

interface AccountCardGridProps {
  accounts: Account[];
  provider: AccountProviderFilter;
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
  isCliSupported?: (account: Account) => boolean;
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
 * 账号卡片网格（Cyber HUD）：信息与列表模式同源对齐，采用 4 段式结构：
 * 1) 身份顶栏（勾选 + 刷新徽标 / 名称 + 复制 + CLI ID / 健康 + 角色 + 菜单）
 * 2) 左对齐状态与元数据标签条（调度状态胶囊 + 套餐 / 区域 / 厂商 / 登录方式 / 出口 / 指纹）
 * 3) 遥测甲板（可伸缩 QUOTA 凹槽 + 横向对齐 TOKENS 周期分布条）
 * 4) 底部操作栏（上次使用时间 + 语义化功能按钮）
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
  isCliSupported,
  isDesktopSupported,
  onOpenApp,
  onOpenCli,
  selectedAccountRefs,
  onToggleSelect,
}: AccountCardGridProps) {
  // 切换 provider / 状态筛选后卡片按 FLIP 滑到新位置（与列表模式的 FLIP 同一套）。
  const flipRef = useFlipReorder<HTMLDivElement>(accounts);
  if (accounts.length === 0 && loading) {
    return <HudSkeleton variant="account-cards" count={6} label="正在读取账号列表" />;
  }
  if (accounts.length === 0 && !loading) {
    return (
      <div key="empty" className={`${styles.emptyGrid} hud-panel hud-panel--sm`}>
        <HudStateView
          compact
          code="NO_ACCOUNTS"
          title={provider === 'all' ? '暂无已接入账号' : `暂无配置的 ${getFamilyLabel(provider)} 账号`}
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
        const badgeMeta = getAccountDisplayBadgeMeta(acc);
        const cardTone = resolveCardTone(badgeMeta.status);
        const selected = Boolean(selectedAccountRefs?.has(acc.accountRef));

        return (
          <div
            key={acc.accountRef}
            data-flip-key={acc.accountRef}
            data-account-ref={acc.accountRef}
            data-account-tone={cardTone}
            className={`${styles.accountCard} hud-panel hud-panel--sm ${selected ? styles.accountCardSelected : ''}`.trim()}
          >
            <div className={styles.cardHeader}>
              <div className={styles.headerLead}>
                {onToggleSelect ? (
                  <Checkbox
                    className={styles.selectCheckbox}
                    checked={selected}
                    aria-label="选择账号"
                    onChange={() => onToggleSelect(acc.accountRef)}
                  />
                ) : null}
                <div className={styles.avatarWrapper}>
                  <AccountRefreshLogo
                    account={acc}
                    activity={getActivity(acc)}
                    size={20}
                    refreshing={isRefreshing(acc)}
                    onRefresh={onRefresh}
                  />
                </div>
              </div>

              <div className={styles.accountInfo}>
                <div className={styles.titleRow}>
                  <strong className={styles.accountTitle}>
                    <RotatingAccountTitle record={acc} />
                  </strong>
                  {canCopyAccountEmail(acc) ? (
                    <Tooltip title="复制账号">
                      <button
                        type="button"
                        className={styles.iconBtn}
                        aria-label="复制账号"
                        onClick={() => onCopy(acc)}
                      >
                        <CopyOutlined />
                      </button>
                    </Tooltip>
                  ) : null}
                </div>
                <div className={styles.identityMeta}>
                  <AccountCliId record={acc} className={styles.accountCliId} />
                  {secondaryLabel ? (
                    <span className={styles.accountSubtitle} title={secondaryLabel}>
                      {secondaryLabel}
                    </span>
                  ) : null}
                </div>
                <AccountSubscriptionLines
                  record={acc}
                  onConfirm={onConfirmSubscription}
                  confirming={Boolean(isConfirmingSubscription && isConfirmingSubscription(acc))}
                />
              </div>

              <div className={styles.headerActions}>
                {renderHealth(acc)}
                {renderAccountRoleIcons(acc)}
                <Dropdown
                  menu={{ items: getMenuItems(acc), onClick: ({ key }) => onMenuClick(acc, String(key)) }}
                  trigger={['click']}
                  placement="bottomRight"
                >
                  <Button
                    type="text"
                    size="small"
                    icon={<MoreOutlined />}
                    className={styles.moreBtn}
                    aria-label="更多操作"
                  />
                </Dropdown>
              </div>
            </div>

            <div className={styles.statusStrip}>
              <span className={styles.statusPill} data-tone={cardTone}>
                {renderAccountDisplayBadge(acc)}
              </span>
              {/* 套餐标签逐个渲染，避免多套餐拼接在窄卡内被截断 */}
              {getPlanTagLabels(acc).map((label) => (
                <Tag key={label} color={getPlanTagColor(acc)} className={styles.planTag}>
                  {label}
                </Tag>
              ))}
              {renderAccountRegionTag(acc)}
              {renderAccountVendorTag(acc)}
              {renderAccountLoginTypeTag(acc)}
              {renderExtraTags ? renderExtraTags(acc) : null}
            </div>

            <div className={styles.telemetryDeck}>
              <div className={styles.quotaWell}>
                <div className={styles.deckLabel}>QUOTA</div>
                <div className={styles.usageBlock}>{renderUsage(acc)}</div>
              </div>
              <div className={styles.tokenDeck}>
                <div className={styles.tokenDeckMeta}>
                  <span className={styles.deckLabel}>TOKENS</span>
                  <span className={styles.tokenDeckHint}>周期分布</span>
                </div>
                <div className={styles.tokenDeckChart}>
                  <TokenUsageCell usage={acc.tokenUsage} />
                </div>
              </div>
            </div>

            <div className={styles.cardFooter}>
              <Tooltip title="仅统计经 aih server 成功转发的请求">
                <span className={styles.lastUsed}>
                  上次使用 {lastUsed ? lastUsed.relative : '—'}
                </span>
              </Tooltip>
              {requiresReauth ? (
                <Button
                  size="small"
                  danger
                  icon={<SyncOutlined />}
                  className={styles.reauthBtn}
                  onClick={() => onMenuClick(acc, 'reauth')}
                >
                  重新登录
                </Button>
              ) : (
                <span className={styles.footerActions}>
                  {(!isCliSupported || isCliSupported(acc)) ? (
                    <Tooltip title={!acc.configured || !isAccountEnabled(acc) ? '账号未启用或未就绪' : '快速进入 CLI 会话'}>
                      <Button
                        size="small"
                        icon={<CodeOutlined />}
                        className={styles.footerBtn}
                        disabled={!acc.configured || !isAccountEnabled(acc)}
                        onClick={() => onOpenCli(acc)}
                      >
                        终端
                      </Button>
                    </Tooltip>
                  ) : null}
                  {isDesktopSupported(acc) ? (
                    <Tooltip title={!acc.configured || !isAccountEnabled(acc) ? '账号未启用或未就绪' : '拉起官方桌面 App'}>
                      <Button
                        size="small"
                        icon={<DesktopOutlined />}
                        className={styles.footerBtn}
                        disabled={!acc.configured || !isAccountEnabled(acc)}
                        onClick={() => onOpenApp(acc)}
                      >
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
