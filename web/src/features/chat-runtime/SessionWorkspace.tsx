import type { CarryDraft } from './composer-draft-store';
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { buildAppHref } from '@/services/app-navigation';
import { useSessionSelector } from '@/chat-runtime';
import SettingStatusTag, { type SettingStatusState } from '@/components/ui/SettingStatusTag';
import type {
  SessionProjection,
  SessionRuntimeController,
  SessionState,
} from '@/chat-runtime';
import type { ChatAccount, Session } from '@/types';
import type { Provider } from '@/types';
import { useOpenProjectTerminal } from '@/features/web-terminal/use-open-project-terminal';
import Composer from './Composer';
import ConversationTimeline from './ConversationTimeline';
import BranchParentLink from './BranchParentLink';
import InteractionDock from './InteractionDock';
import PlanImplementationPrompt from './PlanImplementationPrompt';
import QueueDock from './QueueDock';
import { useAssistantCompletionNotification } from './use-assistant-completion-notification';
import RuntimeTerminalDock from './RuntimeTerminalDock';
import TaskDock from '@/components/chat/TaskDock';
import { sameChecklist, selectActiveChecklist } from './timeline-checklist';
import { BrowserFreshPlanRuntimePort } from './browser-fresh-plan-runtime-port';
import { BrowserFirstTextPaintProbe } from './browser-first-text-paint-probe';
import {
  FreshPlanImplementationWorkflow,
} from './fresh-plan-implementation-workflow';
import { PlanImplementationWorkflow } from './plan-implementation-workflow';
import type { PlanImplementationRuntimePort } from './plan-implementation-workflow';
import { runtimeFailurePresentation, sessionConnectionPresentation } from './session-connection-presentation';
import { SessionRuntimeActions } from './session-runtime-actions';
import type { ApprovalMode, SessionRuntimeTarget } from './session-surface-policy';
import { useChatAccountSwitch } from './use-chat-account-switch';
import { useRuntimeComposerCatalog } from './use-runtime-composer-catalog';
import { workspaceStatusLabel } from './workspace-status-presentation';
import styles from './session-runtime.module.css';

interface Props {
  readonly controller: SessionRuntimeController;
  readonly draftInstance?: string;
  readonly runtimeTarget: SessionRuntimeTarget;
  readonly title: string;
  readonly mobile?: boolean;
  readonly accounts: readonly ChatAccount[];
  readonly accountRef: string;
  readonly selectedModel: string;
  readonly approvalMode: ApprovalMode;
  readonly onAccountChange: (account: ChatAccount, carryDraft: CarryDraft) => void;
  readonly onModelChange: (model: string) => void;
  readonly onApprovalModeChange: (mode: ApprovalMode) => void;
  readonly onFreshNativeSessionBound: (nativeSessionId: string) => void;
  readonly onWorkDraftFailed?: (sessionId: string, accountRef: string, title?: string) => void;
  readonly onNativeSessionBound?: (nativeSessionId: string) => void;
  readonly onBranchSession?: (session: Session) => void;
  /** Chat 快速窗口：接收「引用到 Chat」事件（选中文字 / 文件）作为附件。 */
  readonly acceptsReferences?: boolean;
  readonly onProjectsRefresh: (selection: { readonly sessionId?: string; readonly provider?: Provider; readonly projectPath?: string }) => Promise<void>;
}

export default function SessionWorkspace(props: Props) {
  // Chat / Work 只有一个来源：运行目标的 projectPath。空 = 纯聊天，非空 = 项目工作区。
  const workspaceMode = props.runtimeTarget.projectPath ? 'work' : 'chat';
  // 唯一终端入口：直接打开全局 Web Terminal 浮窗（不依赖是否处于 Work 三栏）。
  const openProjectTerminal = useOpenProjectTerminal();
  const projection = useSessionSelector(props.controller.store, selectWorkspaceProjection);
  const firstTextPaintProbe = useMemo(
    () => new BrowserFirstTextPaintProbe(props.controller.sessionId),
    [props.controller],
  );
  const active = useRef<SessionRuntimeController>();
  useLayoutEffect(() => {
    active.current = props.controller;
    return () => { active.current = undefined; };
  }, [props.controller]);
  const actions = useMemo(
    () => new SessionRuntimeActions(props.controller, undefined, firstTextPaintProbe),
    [firstTextPaintProbe, props.controller],
  );
  const composerCatalog = useRuntimeComposerCatalog(props.controller);
  const accountError = composerCatalog.error === 'native_account_disabled'
    || composerCatalog.error === 'native_account_not_found' ? composerCatalog.error : undefined;
  const accountSwitch = useChatAccountSwitch(
    props.controller, props.runtimeTarget, props.onAccountChange, projection.runtimeId,
  );
  const readOnly = Boolean(props.runtimeTarget.readOnly || accountError || accountSwitch.notice);
  const verifyingAccount = workspaceMode === 'work' && composerCatalog.loading
    && Boolean(props.runtimeTarget.sessionId || props.runtimeTarget.nativeSessionId);
  const connection = sessionConnectionPresentation(projection.connectionState);
  useEffect(() => () => firstTextPaintProbe.dispose(), [firstTextPaintProbe]);
  useNativeSessionReporter(projection.nativeSessionId, props.onNativeSessionBound);
  const failedWorkDraft = workspaceMode === 'work' && projection.state === 'idle'
    && projection.failedTurnId && !projection.nativeSessionId
    && !props.runtimeTarget.sessionId && !props.runtimeTarget.nativeSessionId;
  useEffect(() => {
    if (failedWorkDraft) props.onWorkDraftFailed?.(props.controller.sessionId, props.accountRef, projection.title);
  }, [failedWorkDraft, props.controller.sessionId, props.accountRef, props.onWorkDraftFailed, projection.title]);
  useCanonicalApprovalMode(projection.approvalMode, props);
  const currentPlanWorkflow = useMemo(
    () => new PlanImplementationWorkflow(currentPlanRuntimePort(props.controller)),
    [props.controller],
  );
  const freshPlanWorkflow = useMemo(
    () => new FreshPlanImplementationWorkflow(new BrowserFreshPlanRuntimePort()),
    [props.controller],
  );
  useEffect(() => () => freshPlanWorkflow.dispose(), [freshPlanWorkflow]);
  useTurnCompletionNotification(props.controller.store, props.runtimeTarget.provider as Provider);
  // An initial idle snapshot is not a completion. Also handle a resync that
  // skips the terminal event, without refreshing on a callback identity change.
  const lastTurn = useRef({ controller: props.controller, state: projection.state, ended: projection.turnEndedSeq });
  useEffect(() => {
    const previous = lastTurn.current;
    lastTurn.current = { controller: props.controller, state: projection.state, ended: projection.turnEndedSeq };
    if (previous.controller !== props.controller || projection.state !== 'idle'
      || (previous.state === 'idle' && previous.ended === projection.turnEndedSeq)) return;
    if (workspaceMode === 'chat') {
      window.dispatchEvent(new Event('aih:chat-sessions-changed'));
      return;
    }
    void props.onProjectsRefresh({
      sessionId: props.controller.sessionId,
      provider: props.runtimeTarget.provider as Provider,
      projectPath: props.runtimeTarget.projectPath,
    });
  }, [projection.state, projection.turnEndedSeq, props.controller, props.onProjectsRefresh,
    workspaceMode, props.runtimeTarget.projectPath, props.runtimeTarget.provider]);
  const implementCurrent = useCallback(async (sourceTurnId: string): Promise<void> => {
    await currentPlanWorkflow.execute(sourceTurnId);
    if (active.current === props.controller) props.onApprovalModeChange('confirm');
  }, [currentPlanWorkflow, props.controller, props.onApprovalModeChange]);
  const implementFresh = useCallback(async (
    sourceTurnId: string,
    planMarkdown: string,
  ): Promise<void> => {
    const result = await freshPlanWorkflow.execute(
      props.runtimeTarget,
      sourceTurnId,
      planMarkdown,
    );
    if (active.current === props.controller) props.onFreshNativeSessionBound(result.nativeSessionId);
  }, [freshPlanWorkflow, props.controller, props.onFreshNativeSessionBound, props.runtimeTarget]);

  return (
    <main className={styles.workspace} data-runtime-workspace="true">
      <WorkspaceHeader title={projection.title || props.title} projection={projection} mobile={props.mobile}
        chat={workspaceMode === 'chat'} />
      {projection.parentSessionId ? <BranchParentLink parentSessionId={projection.parentSessionId}
        regenerated={projection.regenerated} target={props.runtimeTarget} /> : null}
      {readOnly ? (
        <div className={styles.runtimeNotice} role="status">
          {accountSwitch.notice || (accountError ? (
            <>
              {runtimeFailurePresentation({ code: accountError, message: accountError }).title}，当前仅可查看。
              <a href={buildAppHref('/accounts', new URLSearchParams({
                provider: props.runtimeTarget.provider, accountRef: props.accountRef,
              }).toString())}>管理原账号</a>，或用其他账号新建会话。
            </>
          ) : projection.state === 'idle' || projection.state === 'closed'
            ? '当前窗口为只读预览，发送需要会话绑定的账号。'
            : '当前会话正在运行，此窗口仅提供实时预览。')}
          {accountSwitch.recheck && (
            <button type="button" onClick={accountSwitch.recheck}>重新核对会话</button>
          )}
        </div>
      ) : null}
      <ConversationTimeline
        controller={props.controller}
        actions={actions}
        firstTextPaintProbe={firstTextPaintProbe}
        provider={props.runtimeTarget.provider as Provider}
        projectPath={props.runtimeTarget.projectPath}
        accountRef={props.accountRef}
        workspaceMode={workspaceMode}
        mobile={props.mobile}
        onBranchSession={props.onBranchSession}
        readOnly={readOnly || verifyingAccount}
      />
      <div className={styles.workspaceDock} data-runtime-workspace-dock="true">
        <fieldset
          className={styles.workspaceDockControls}
          disabled={!connection.interactive || readOnly || verifyingAccount}
          data-disabled={!connection.interactive || readOnly || verifyingAccount}
        >
          {workspaceMode !== 'chat' ? <PlanImplementationPrompt
            store={props.controller.store}
            actions={actions}
            onImplementCurrent={implementCurrent}
            onImplementFresh={implementFresh}
          /> : null}
          <InteractionDock store={props.controller.store} actions={actions} />
          <RuntimeTerminalDock store={props.controller.store} />
          <ActiveChecklistDock store={props.controller.store} />
          <QueueDock store={props.controller.store} actions={actions} />
          <Composer
            key={props.controller.sessionId}
            draftInstance={props.draftInstance}
            workspaceMode={workspaceMode}
            store={props.controller.store}
            actions={actions}
            accounts={props.accounts}
            accountRef={props.accountRef}
            provider={props.runtimeTarget.provider}
            projectPath={props.runtimeTarget.projectPath}
            draft={!props.runtimeTarget.nativeSessionId && !props.runtimeTarget.sessionId
              && !props.runtimeTarget.chatSessionId}
            catalog={composerCatalog}
            selectedModel={props.selectedModel}
            approvalMode={projection.approvalMode || props.approvalMode}
            onAccountChange={accountSwitch.change}
            onModelChange={props.onModelChange}
            onApprovalModeChange={props.onApprovalModeChange}
            uploadAttachments={(attachments) => props.controller.uploadAttachments(attachments)}
            terminalOpen={false}
            onToggleTerminal={() => void openProjectTerminal(props.runtimeTarget.projectPath)}
            acceptsReferences={props.acceptsReferences === true}
          />
        </fieldset>
      </div>
    </main>
  );
}

function useCanonicalApprovalMode(
  mode: ApprovalMode | undefined,
  props: Pick<Props, 'approvalMode' | 'onApprovalModeChange'>,
): void {
  useEffect(() => {
    if (mode && mode !== props.approvalMode) props.onApprovalModeChange(mode);
  }, [mode, props.approvalMode, props.onApprovalModeChange]);
}

function useNativeSessionReporter(
  nativeSessionId: string | undefined,
  onNativeSessionBound: ((nativeSessionId: string) => void) | undefined,
): void {
  const reportedNativeIdRef = useRef('');
  useEffect(() => {
    const currentId = nativeSessionId || '';
    if (!currentId || currentId === reportedNativeIdRef.current) return;
    reportedNativeIdRef.current = currentId;
    onNativeSessionBound?.(currentId);
  }, [nativeSessionId, onNativeSessionBound]);
}

function WorkspaceHeader({
  title,
  projection,
  chat,
  mobile,
}: {
  title: string;
  projection: ReturnType<typeof selectWorkspaceProjection>;
  chat: boolean;
  mobile?: boolean;
}) {
  const connection = sessionConnectionPresentation(projection.connectionState);
  const now = useSecondClock(projection.activeTurnStartedAt);
  const stateLabel = workspaceStatusLabel(
    projection.state,
    projection.connectionState,
    projection.activeTurnStartedAt,
    now,
  );
  const meta = `${connection.label} · ${projection.version || '默认运行环境'} · seq ${projection.throughSeq}`;
  // 连接状态优先于会话状态：connecting 现在也允许输入，但徽标仍要告诉用户数据还在路上。
  const connectionPending = projection.connectionState !== 'connected';
  const statusTagState: SettingStatusState = connectionPending
    ? (projection.connectionState === 'reconnecting' ? 'dirty' : 'saving')
    : STATE_TAG[projection.state];
  if (mobile && chat && projection.state === 'idle' && !connectionPending) return null;
  return (
    <header className={styles.workspaceHeader}>
      <div className={styles.workspaceHeaderMain}>
        {!mobile ? (
          <strong className={styles.workspaceTitle} data-workspace-title="true" title={title}>{title}</strong>
        ) : null}
        <SettingStatusTag
          status={statusTagState}
          label={connectionPending ? connection.label : stateLabel}
          detail={!chat ? meta : undefined}
          compact
        />
      </div>
      {!chat ? <div className={styles.workspaceHeaderMeta} title={meta}>{meta}</div> : null}
    </header>
  );
}

function selectWorkspaceProjection(projection: SessionProjection) {
  const lineage = projection.policy.lineage as { parentSessionId?: string; operation?: string } | undefined;
  return {
    state: projection.state,
    connectionState: projection.connectionState,
    throughSeq: projection.throughSeq,
    turnEndedSeq: projection.turnEndedSeq,
    runtimeId: projection.runtimeBinding?.runtimeId,
    nativeSessionId: projection.runtimeBinding?.nativeSessionId,
    failedTurnId: projection.failedTurn?.turnId,
    activeTurnStartedAt: projection.activeTurn?.startedAt,
    version: projection.runtimeBinding?.version,
    approvalMode: canonicalApprovalMode(projection.policy.approvalMode),
    title: typeof projection.policy.title === 'string' ? projection.policy.title : undefined,
    parentSessionId: lineage?.parentSessionId,
    regenerated: lineage?.operation === 'turn.regenerate',
  };
}

function canonicalApprovalMode(value: unknown): ApprovalMode | undefined {
  return value === 'bypass' || value === 'confirm' || value === 'plan' ? value : undefined;
}

function currentPlanRuntimePort(
  controller: SessionRuntimeController,
): PlanImplementationRuntimePort {
  return {
    confirmPolicy: (commandId) => controller.dispatch({
      commandId,
      type: 'session.policy.set',
      payload: { key: 'approvalMode', value: 'confirm' },
    }),
    submit: (commandId, content) => controller.dispatch({
      commandId,
      type: 'turn.submit',
      payload: { content },
    }),
  };
}

// 会话状态 → 统一状态标签（含图标与中文文本，不依赖纯颜色）
const STATE_TAG: Readonly<Record<SessionState, SettingStatusState>> = {
  idle: 'applied',
  starting: 'saving',
  running: 'saving',
  waiting_input: 'dirty',
  interrupting: 'dirty',
  completing: 'saving',
  recovering: 'dirty',
  closed: 'unset',
};

function useSecondClock(startedAt: number | undefined): number {
  const [now, setNow] = useState(Date.now);
  useEffect(() => {
    if (startedAt === undefined) return;
    setNow(Date.now());
    const timer = window.setInterval(() => setNow(Date.now()), 1000);
    return () => window.clearInterval(timer);
  }, [startedAt]);
  return now;
}

// 最近一份仍有未完成项的计划/待办：钉在输入框上方（legacy TaskDock 同款卡片）。
// 独立组件 + 内容等价选择器：只在清单变化时重渲染，不跟随流式输出的每帧发布。
function ActiveChecklistDock({ store }: { readonly store: SessionRuntimeController['store'] }) {
  const checklist = useSessionSelector(store, selectActiveChecklist, sameChecklist);
  return checklist ? <TaskDock checklist={checklist} /> : null;
}

// 桌面完成通知（legacy 同款）：本轮从运行中回到空闲、且页面不在前台时，弹系统通知（首次发送时请求权限）。
// 只看状态转移，不跟随流式输出的每帧发布。
function useTurnCompletionNotification(store: SessionRuntimeController['store'], provider: Provider): void {
  const { requestPermission, notify } = useAssistantCompletionNotification();
  const state = useSessionSelector(store, (projection) => projection.state);
  const previous = useRef(state);
  useEffect(() => {
    const before = previous.current;
    previous.current = state;
    if (state === 'running' || state === 'starting') requestPermission();
    if (state !== 'idle' || (before !== 'running' && before !== 'completing')) return;
    const items = store.getSnapshot().items;
    const last = [...items].reverse().find((item) => item.kind === 'message' && item.detail.role === 'assistant');
    notify(provider, last?.content || '');
  }, [notify, provider, requestPermission, state, store]);
}
