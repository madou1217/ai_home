import type { CarryDraft } from './composer-draft-store';
import { useLayoutEffect, useRef } from 'react';
import type { ChatAccount, Provider, Session } from '@/types';
import SessionRuntimeSurface from './SessionRuntimeSurface';
import {
  resolveSessionRuntimeTarget,
  runtimeAccountsForSession,
} from './session-surface-policy';
import type { ApprovalMode } from './session-surface-policy';
import type { CanonicalSessionDirectory } from './use-canonical-session-directory';
import { useNativeSessionAdoption } from './use-native-session-adoption';

interface ProjectRefreshSelection {
  readonly sessionId?: string;
  readonly provider?: Provider;
  readonly projectPath?: string;
}

interface Props {
  readonly session: Session;
  readonly bindingLookup: CanonicalSessionDirectory['bindingLookup'];
  readonly retryBindingLookup: () => Promise<void>;
  readonly account: ChatAccount | null;
  readonly accounts: readonly ChatAccount[];
  readonly selectedModel: string;
  readonly approvalMode: ApprovalMode;
  readonly approvalModeReady: boolean;
  readonly title: string;
  readonly mobile?: boolean;
  readonly onAccountChange: (account: ChatAccount, carryDraft: CarryDraft) => void;
  readonly onModelChange: (model: string) => void;
  readonly onApprovalModeChange: (mode: ApprovalMode) => void;
  readonly onSessionChange: (session: Session) => void;
  readonly onProjectsRefresh: (selection: ProjectRefreshSelection) => Promise<void>;
}

export default function CanonicalChatRuntime(props: Props) {
  const adoption = useNativeSessionAdoption({
    ...props,
    projectPath: props.session.projectPath,
  });
  const runtimeAccounts = runtimeAccountsForSession(props.session, props.accounts);
  // 目录先到时不要抢用默认账号：精确查询命中后由 restore 补齐原账号再打开。
  // 已接入的运行时（含草稿取得 native id）不能因后台目录刷新而断开。
  const openedKey = useRef<string>();
  const runtimeKey = [props.session.projectPath, props.session.provider, adoption.runtimeInstanceKey].join('\0');
  const canOpen = !props.session.projectPath || props.session.draft || Boolean(props.session.accountRef)
    || props.bindingLookup === 'unbound' || openedKey.current === runtimeKey;
  useLayoutEffect(() => {
    openedKey.current = canOpen ? runtimeKey : undefined;
  }, [runtimeKey, canOpen]);
  if (!canOpen) {
    if (props.bindingLookup === 'failed') {
      return (
        <div role="status">
          无法核对会话绑定的账号。
          <button type="button" onClick={props.retryBindingLookup}>重试</button>
        </div>
      );
    }
    return <div role="status">正在核对会话账号…</div>;
  }
  const resolution = resolveRuntimeTarget(props);

  return (
    <SessionRuntimeSurface
      key={runtimeKey}
      resolution={resolution}
      runtimeInstanceKey={adoption.runtimeInstanceKey}
      title={props.title}
      mobile={props.mobile}
      accounts={runtimeAccounts}
      selectedModel={props.selectedModel}
      approvalMode={props.approvalMode}
      onAccountChange={props.onAccountChange}
      onModelChange={props.onModelChange}
      onApprovalModeChange={props.onApprovalModeChange}
      onWorkDraftFailed={adoption.onWorkDraftFailed}
      onNativeSessionBound={adoption.onNativeSessionBound}
      onFreshNativeSessionBound={adoption.onFreshNativeSessionBound}
      onSessionResolved={adoption.onSessionResolved}
      onProjectsRefresh={props.onProjectsRefresh}
      onBranchSession={(session) => {
        props.onSessionChange(session);
        if (session.projectPath) void props.onProjectsRefresh({
          sessionId: session.id, provider: session.provider, projectPath: session.projectPath,
        });
      }}
    />
  );
}

function resolveRuntimeTarget(props: Props) {
  if (!props.approvalModeReady) return { status: 'pending' as const };
  return resolveSessionRuntimeTarget({
    session: props.session,
    account: props.account,
    projectPath: props.session.projectPath,
    approvalMode: props.approvalMode,
  });
}
