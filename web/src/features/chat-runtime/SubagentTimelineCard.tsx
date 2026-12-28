import { memo, useCallback, useMemo, useState } from 'react';
import { Tooltip, message as toast } from 'antd';
import {
  BranchesOutlined,
  CopyOutlined,
  ProfileOutlined,
  RobotOutlined,
} from '@ant-design/icons';
import EventBlock, { StatusBadge, type EventStatus } from '@/components/chat/EventBlock';
import MessageMarkdown from '@/components/chat/MessageMarkdown';
import { writeClipboardText } from '@/utils/clipboard';
import type { Provider } from '@/types';
import {
  buildSubagentViewModel,
  type SubagentTargetEntry,
  type SubagentTimelineItem,
} from './subagent-presentation';
import SubagentDetailDrawer from './SubagentDetailDrawer';
import runtimeStyles from './session-runtime.module.css';
import styles from './SubagentTimelineCard.module.css';

interface Props {
  readonly item: SubagentTimelineItem;
  readonly provider: Provider;
  readonly projectPath: string;
  readonly accountRef?: string;
  readonly status: EventStatus;
  readonly mobile?: boolean;
}

function SubagentTimelineCard({
  item,
  provider,
  projectPath,
  accountRef,
  status,
  mobile = false,
}: Props) {
  const vm = useMemo(() => buildSubagentViewModel(item), [item]);
  const [activeTarget, setActiveTarget] = useState<SubagentTargetEntry | null>(null);

  const copyId = useCallback((label: string, value: string) => {
    void writeClipboardText(value).then(
      () => toast.success(`已复制${label}`),
      (err) => toast.error(err instanceof Error ? err.message : `复制${label}失败`),
    );
  }, []);

  const hasContent = vm.targets.length > 0 || Boolean(vm.prompt);

  return (
    <>
      <EventBlock
        tone="plan"
        icon={<BranchesOutlined />}
        title={vm.title}
        preview={vm.preview}
        meta={vm.headerMeta ? <span className={styles.headerMeta}>{vm.headerMeta}</span> : undefined}
        status={status}
        running={item.status === 'running'}
        defaultOpen={item.status === 'running' || item.status === 'waiting_input'}
        dense={mobile}
        aria-label={`${vm.title} ${vm.preview}`}
      >
        {item.status === 'unknown' ? (
          <div className={runtimeStyles.runtimeNotice} role="status">
            执行结果未收到，无法确认是否完成。请先核对实际结果，再决定是否重试。
          </div>
        ) : null}
        <div className={styles.body}>
          <div className={styles.metaStrip}>
            <span className={styles.codePill}>{vm.toolCode}</span>
            <Tooltip title={`点击复制调用 ID：${vm.callId}`}>
              <button
                type="button"
                className={styles.idButton}
                onClick={() => copyId('调用 ID', vm.callId)}
              >
                <span>{vm.shortCallId}</span>
                <CopyOutlined />
              </button>
            </Tooltip>
            {vm.model ? <span className={styles.metaChip}>{vm.model}</span> : null}
            {vm.reasoningEffort ? <span className={styles.metaChip}>{vm.reasoningEffort}</span> : null}
          </div>

          {vm.prompt ? (
            <section className={styles.promptCard} aria-label="派发指令">
              <div className={styles.promptHead}>
                <span className={styles.promptLabel}>派发指令</span>
              </div>
              <div className={styles.promptBody}>
                <MessageMarkdown value={vm.prompt} forceMarkdown />
              </div>
            </section>
          ) : null}

          {vm.targets.length > 0 ? (
            <div className={styles.targetList}>
              {vm.targets.map((target) => {
                const isRunning = target.status === 'running' || target.status === 'inProgress' || target.status === 'pendingInit';
                return (
                  <section
                    key={target.threadId}
                    className={styles.targetCard}
                    data-running={isRunning ? 'true' : undefined}
                    aria-label={target.nickname || `子代理 ${target.shortThreadId}`}
                  >
                    <header className={styles.targetHead}>
                      <div className={styles.targetIdentity}>
                        <RobotOutlined className={styles.targetIcon} />
                        <span className={styles.targetName}>{target.nickname || '子代理'}</span>
                        {target.role ? <span className={styles.metaChip}>{target.role}</span> : null}
                        <Tooltip title={`点击复制线程 ID：${target.threadId}`}>
                          <button
                            type="button"
                            className={styles.idButton}
                            onClick={() => copyId('线程 ID', target.threadId)}
                          >
                            <span>#{target.shortThreadId}</span>
                            <CopyOutlined />
                          </button>
                        </Tooltip>
                      </div>
                      <div className={styles.targetActions}>
                        <StatusBadge {...target.statusBadge} />
                        <button
                          type="button"
                          className={styles.detailBtn}
                          onClick={() => setActiveTarget(target)}
                        >
                          <ProfileOutlined />
                          <span>查看完整会话</span>
                        </button>
                      </div>
                    </header>
                    {target.message ? (
                      <div className={styles.targetBody}>
                        <MessageMarkdown value={target.message} forceMarkdown />
                      </div>
                    ) : (
                      <div className={styles.emptyHint}>
                        {isRunning
                          ? '子代理正在运行中，点击「查看完整会话」查看实时进展'
                          : '暂无文本回执，点击「查看完整会话」查看执行明细'}
                      </div>
                    )}
                  </section>
                );
              })}
            </div>
          ) : !hasContent ? (
            <div className={styles.fallbackNote}>
              <span>本次调用未返回具体目标子代理状态</span>
            </div>
          ) : null}
        </div>
      </EventBlock>

      {activeTarget ? (
        <SubagentDetailDrawer
          open
          onClose={() => setActiveTarget(null)}
          provider={provider}
          projectPath={projectPath}
          accountRef={accountRef}
          threadId={activeTarget.threadId}
          nickname={activeTarget.nickname}
          role={activeTarget.role}
          callId={vm.callId}
          toolTitle={vm.title}
          entryStatus={activeTarget.statusBadge}
          inlineReport={activeTarget.message}
          prompt={vm.prompt}
          mobile={mobile}
        />
      ) : null}
    </>
  );
}

export default memo(SubagentTimelineCard);
