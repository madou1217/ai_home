import type { WebUiTransportTarget } from '@/services/webui-auth-transport';
import { useState } from 'react';
import { ReloadOutlined } from '@ant-design/icons';
import { Button, Segmented, Select, Tag } from 'antd';
import type { Requirement, RequirementEvent } from './requirements-api';
import { STAGE_NAME } from './requirement-stage-types';
import type { RequirementTimelineFilters } from './requirement-timeline-types';
import { useRequirementTimeline } from './use-requirement-timeline';
import styles from './requirement-timeline.module.css';

const EVENT_LABEL: Record<string, string> = {
  created: '需求创建', scheduled: '进入排期', queued: '已领取任务', running: '开始执行',
  progress: '执行进展', 'step.started': '步骤开始', 'step.completed': '步骤完成', 'step.blocked': '步骤受阻',
  paused: '用户暂停', resumed: '继续执行', canceled: '取消执行', completed: '执行结束',
  'review.started': '开始 Review', 'review.approved': '人工验收通过', 'review.snapshot': '待审快照已固定', 'workspace.drift': '工作区变更，验收已阻断',
  'loop.waiting': '循环暂停，等待确认', 'loop.continue': '循环续跑决定', 'loop.completed': '执行阶段完成',
  submitted: '验收快照', 'source.published': '源码分支已交付', updated: '需求更新',
  'intervention.added': '补充与纠偏', 'correction.requested': '纠偏请求', 'rework.requested': 'Review 返工',
  'turn.started': '执行轮次开始', 'turn.completed': '执行轮次完成', 'turn.failed': '执行轮次失败', 'turn.interrupted': '执行已中断',
  'interaction.requested': '等待用户输入', 'interaction.resolved': '用户输入已处理',
  'tool.started': '工具开始', 'tool.completed': '工具完成', 'tool.failed': '工具失败',
  'tool.cancelled': '工具取消', 'tool.outcome_unknown': '工具结果待核对',
  'plan.updated': '执行计划更新', 'step.progress': '步骤进展',
  'stage.queued': '阶段进入队列', 'stage.started': '阶段开始', 'stage.running': '阶段进展', 'stage.completed': '阶段完成',
  'stage.paused': '阶段暂停', 'stage.resume': '阶段继续', 'stage.resumed': '阶段继续', 'stage.cancelled': '阶段取消',
  'stage.control.requested': '已请求暂停 / 取消', 'stage.replan': '阶段纠偏', 'stage.replanned': '已重新规划',
  'stage.retry-review': '重新审核同一候选', 'stage.blocked': '阶段受阻', 'stage.failed': '阶段失败',
  'stage.outcome_unknown': '阶段结果待核对',
  'stage.observed': '原生执行证据', 'stage.resolved': '阶段配置已解析'
};

function labelEvent(event: RequirementEvent): string {
  if (event.kind === 'stage.observed' && /^(?:plan|do|review) · 已核对本轮原生事件$/.test(event.message)) return '执行事件同步';
  return EVENT_LABEL[event.kind] || (event.kind.startsWith('stage.') ? '阶段记录' : event.kind.startsWith('subagent.') ? '原生子代理事件' : event.kind.startsWith('intervention.') ? '补充与纠偏' : event.kind.startsWith('step.') ? '步骤更新' : '执行记录');
}
function formatTime(value: number): string {
  return value ? new Date(value).toLocaleString('zh-CN', { hour12: false }) : '时间未记录';
}

function EventMessage({ content }: { content: string }) {
  const characters = Array.from(content);
  if (characters.length <= 300) return <p>{content}</p>;
  return <>
    <p className={styles.messagePreview}>{characters.slice(0, 300).join('')}…</p>
    <details className={styles.fullMessage}>
      <summary>展开完整记录 · {characters.length} 字</summary>
      <pre tabIndex={0}>{content}</pre>
    </details>
  </>;
}

export default function RequirementTimeline({ requirement, device }: { requirement: Requirement; device: WebUiTransportTarget }) {
  const [filters, setFilters] = useState<RequirementTimelineFilters>({ view: 'activity', scope: 'all', stage: 'all' });
  const timeline = useRequirementTimeline(requirement.id, requirement.updatedAt, filters, device);
  const failure = timeline.failure;
  return (
    <section className={styles.section} aria-label="执行时间线">
      <div className={styles.heading}>
        <h3>执行时间线</h3>
        <Button size="small" icon={<ReloadOutlined />} loading={timeline.refreshing} disabled={timeline.loading || Boolean(failure?.needsReload)} onClick={timeline.refresh}>刷新新记录</Button>
      </div>
      <div className={styles.filters}>
        <Segmented aria-label="时间线视图" size="small" value={filters.view} onChange={(value) => setFilters((current) => ({ ...current, view: value as RequirementTimelineFilters['view'] }))} options={[{ label: '活动记录', value: 'activity' }, { label: '原始审计', value: 'raw' }]} />
        <Segmented aria-label="时间线范围" size="small" value={filters.scope} onChange={(value) => setFilters((current) => ({ ...current, scope: value as RequirementTimelineFilters['scope'] }))} options={[{ label: '全部', value: 'all' }, { label: '步骤', value: 'steps' }, { label: '决策', value: 'decisions' }]} />
        <Select className={styles.stageSelect} aria-label="时间线阶段" size="small" value={filters.stage} onChange={(value) => setFilters((current) => ({ ...current, stage: value, runId: undefined }))} options={[{ label: '所有阶段', value: 'all' }, { label: 'Plan · 规划', value: 'plan' }, { label: 'Do · 实施', value: 'do' }, { label: 'Review · 审查', value: 'review' }]} />
      </div>
      {filters.runId ? <div className={styles.runFilter}><span>仅看阶段运行</span><code>{filters.runId}</code><Button size="small" type="link" onClick={() => setFilters((current) => ({ ...current, runId: undefined }))}>清除此筛选</Button></div> : null}
      <p className={styles.hint}>{filters.view === 'activity' ? '隐藏重复的状态同步，保留每次实际操作；可切换到原始审计查看完整记录。' : '包含原始状态同步记录。按服务端记录顺序排列，较新的记录在前。'}</p>
      <div className={styles.status} role="status">
        <span>{timeline.loading ? '正在加载时间线…' : '已显示 ' + timeline.events.length + ' 条记录'}</span>
        {timeline.refreshing ? <span>正在接收新记录…</span> : null}
      </div>
      {failure ? <div className={styles.failure} role="alert">
        <span>{failure.message}{timeline.events.length ? ' 已加载记录仍保留。' : ''}</span>
        <Button size="small" onClick={failure.needsReload ? timeline.reload : failure.operation === 'before' ? timeline.loadOlder : timeline.refresh} loading={timeline.loading || timeline.loadingOlder || timeline.refreshing}>{failure.needsReload ? '重新加载当前筛选' : '重试加载'}</Button>
      </div> : null}
      <div className={styles.scroll} tabIndex={0} aria-label="执行时间线记录" aria-busy={timeline.loading || timeline.loadingOlder}>
        {timeline.events.length ? <ol className={styles.events}>{timeline.events.map((event) => (
          <li key={event.id} data-event-id={event.id} data-event-sequence={event.sequence} data-event-kind={event.kind}>
            <div className={styles.eventHeading}>
              <Tag>{labelEvent(event)}</Tag>
              {event.stage ? <Tag color="purple">{STAGE_NAME[event.stage] || event.stage}</Tag> : null}
              {event.stepIndex != null && event.stepIndex >= 0 ? <Tag color="blue">步骤 {event.stepIndex + 1}</Tag> : null}
              {event.revision ? <Tag>修订 {event.revision}</Tag> : null}
              {event.actor ? <span>{event.actor === 'user' ? '用户' : event.actor === 'ai' ? 'AI 执行器' : event.actor === 'system' ? '系统' : event.actor}</span> : null}
            </div>
            <EventMessage content={event.message || '状态已更新'} />
            <time dateTime={event.at ? new Date(event.at).toISOString() : undefined}>{formatTime(event.at)}</time>
            <details className={styles.audit}>
              <summary>查看记录来源{filters.view === 'raw' ? ' · #' + event.sequence + ' · ' + event.kind : ''}</summary>
              <dl>
                <div><dt>记录顺序</dt><dd>#{event.sequence}</dd></div>
                <div><dt>事件类型</dt><dd>{event.kind}</dd></div>
                <div><dt>事件 ID</dt><dd>{event.id}</dd></div>
                {event.stageRunId ? <div><dt>阶段运行</dt><dd>{event.stageRunId}</dd></div> : null}
                {event.reviewRunId ? <div><dt>关联审查运行</dt><dd>{event.reviewRunId}</dd></div> : null}
                {event.actorSource ? <div><dt>操作来源</dt><dd>{event.actorSource === 'webui_operator' ? 'WebUI 操作员' : event.actorSource === 'management_api' ? '管理 API' : event.actorSource}</dd></div> : null}
                {event.turnId ? <div><dt>执行轮次</dt><dd>{event.turnId}</dd></div> : null}
                {event.stepStatus ? <div><dt>步骤状态</dt><dd>{event.stepStatus}</dd></div> : null}
                {typeof event.progress === 'number' ? <div><dt>进度</dt><dd>{event.progress}%</dd></div> : null}
              </dl>
              {event.stageRunId && filters.runId !== event.stageRunId ? <Button size="small" type="link" onClick={() => setFilters((current) => ({ ...current, runId: event.stageRunId }))}>仅看此阶段运行</Button> : null}
            </details>
          </li>
        ))}</ol> : !timeline.loading && !failure ? <p className={styles.empty}>当前筛选没有记录；后续匹配的新记录会自动显示。</p> : null}
        {!timeline.loading ? <div className={styles.older}>
          {timeline.hasOlder ? <Button size="small" onClick={timeline.loadOlder} loading={timeline.loadingOlder} disabled={Boolean(failure?.needsReload)}>加载更早记录</Button> : !failure && timeline.events.length ? <span>已到当前筛选的最早记录</span> : null}
        </div> : null}
      </div>
    </section>
  );
}
