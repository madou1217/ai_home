import { useEffect, useState } from 'react';
import { Button, Modal, Tabs } from 'antd';

import type { Account } from '@/types';
import { getAccountPrimaryLabel } from './AccountBadges';
import { canConfigureWindowActivation } from './account-state';
import AccountConcurrency from './AccountConcurrency';
import { AccountEgressModal } from './ZcodeEgressModal';
import { AccountWindowActivationModal } from './AccountWindowActivationModal';
import { AccountAliasPoolModal } from './AccountAliasPoolModal';
import { AccountModelContextModal } from './AccountModelContextModal';
import { AccountUpstream429RetryModal } from './AccountUpstream429RetryModal';
import { AccountMCPPolicySection } from './AccountMCPPolicySection';
import { AccountCodexAgentsSection } from './AccountCodexAgentsSection';
import { AccountCodexHistoryScopeSection } from './AccountCodexHistoryScopeSection';
import './account-overlays.css';

export type AccountRuntimeSettingsTab = 'limits' | 'egress' | 'codexAgents';

interface AccountRuntimeSettingsModalProps {
  account: Account | null;
  initialTab?: AccountRuntimeSettingsTab;
  /** 该账号当前可服务的模型 id（来自账号模型目录），供上下文窗口面板使用。 */
  models?: readonly string[];
  /** 仅桌面端账号页显式开启 429 重试 Tab，保持移动端界面范围不变。 */
  showUpstream429Retry?: boolean;
  showMCPPolicy?: boolean;
  onClose: () => void;
}

/**
 * 账号的「运行设置」入口：把出口设置、窗口激活、别名选号、上下文窗口合并成一项，
 * 弹窗内用 Tab 切换。这些动作改的都是「这个账号怎么跑」，以前在「更多」子菜单里
 * 一个动作占一行，既扫不完也看不出同类关系。
 */
export function AccountRuntimeSettingsModal({
  account,
  initialTab = 'egress',
  models = [],
  showUpstream429Retry = false,
  showMCPPolicy = false,
  onClose
}: AccountRuntimeSettingsModalProps) {
  const open = Boolean(account);
  const [activeTab, setActiveTab] = useState<string>(initialTab);
  useEffect(() => {
    if (open) setActiveTab(initialTab);
  }, [open, initialTab, account?.provider, account?.accountRef]);
  const tabs = [
    {
      key: 'egress',
      label: '出口设置',
      children: <AccountEgressModal account={account} onClose={onClose} embedded />
    },
    ...(account ? [{
      key: 'limits',
      label: '限流与并发',
      children: <AccountConcurrency account={account} models={models} />
    }] : []),
    ...(account && canConfigureWindowActivation(account) ? [{
      key: 'window',
      label: '窗口激活',
      children: <AccountWindowActivationModal account={account} onClose={onClose} embedded />
    }] : []),
    {
      key: 'alias',
      label: '别名选号',
      children: <AccountAliasPoolModal account={account} onClose={onClose} embedded />
    },
    {
      key: 'context',
      label: '上下文窗口',
      children: <AccountModelContextModal account={account} models={models} onClose={onClose} embedded />
    },
    ...(showUpstream429Retry ? [{
      key: 'upstream429',
      label: '429 重试',
      children: <AccountUpstream429RetryModal account={account} onClose={onClose} embedded />
    }] : []),
    ...(showMCPPolicy ? [{ key: 'mcp', label: 'MCP', children: <AccountMCPPolicySection account={account} /> }] : []),
    ...(account?.provider === 'codex' ? [{
      key: 'codexAgents',
      label: 'Agents',
      children: <AccountCodexAgentsSection account={account} />
    }, {
      key: 'codexHistoryScope',
      label: '会话范围',
      children: <AccountCodexHistoryScopeSection account={account} />
    }] : [])
  ];
  const resolvedTab = tabs.some((tab) => tab.key === activeTab) ? activeTab : 'egress';
  return (
    <Modal
      title={account ? `运行设置 · ${getAccountPrimaryLabel(account)}` : '运行设置'}
      open={open}
      className="account-runtime-modal"
      style={{ top: 28 }}
      width={account?.provider === 'codex' ? 1000 : 960}
      destroyOnHidden
      onCancel={onClose}
      footer={['egress', 'window', 'alias', 'upstream429'].includes(resolvedTab) ? null : <Button onClick={onClose}>关闭</Button>}
    >
      <Tabs
        key={`${account?.provider}:${account?.accountRef}:${initialTab}`}
        activeKey={resolvedTab}
        onChange={setActiveTab}
        animated={{ inkBar: true, tabPane: false }}
        items={tabs}
      />
    </Modal>
  );
}
