import { useEffect, useState } from 'react';
import { Button, Select, Space, Tag } from 'antd';
import { LinkOutlined, ReloadOutlined } from '@ant-design/icons';
import type { Requirement } from './requirements-api';
import type { WebUiTransportTarget } from '@/services/webui-auth-transport';
import { REQUIREMENT_STAGES, STAGE_COLOR, STAGE_NAME, STAGE_STATUS, outcomePending, recoverySummary, stageTime, type RequirementStageRun } from './requirement-stage-types';
import useRequirementStageRuns from './use-requirement-stage-runs';
import RequirementStageEvidence from './requirement-stage-evidence';
import RequirementStageControls from './requirement-stage-controls';
import RequirementStageInspection from './requirement-stage-inspection';
import RequirementToolHistory from './requirement-tool-history';
import RequirementStageRecovery from './requirement-stage-recovery';
import styles from './requirement-stages.module.css';

export function RequirementStageSummary({ requirement }: { requirement: Requirement }) {
  if (!requirement.workflow) return null;
  const stage = requirement.activeStage;
  const status = requirement.activeStageStatus;
  const config = stage ? requirement.workflow[stage] : undefined;
  return <div className={styles.compact}>
    <Tag color={status ? STAGE_COLOR[status] : 'blue'}>{stage ? STAGE_NAME[stage] : 'Plan / Do / Review'}{status ? ` · ${STAGE_STATUS[status] || status}` : ' · 已配置'}</Tag>
    {config ? <span className={styles.compactModel} title="这是当前阶段的请求配置；实际观测请打开阶段详情。">请求：{config.model} · {config.reasoningEffort} · {config.serviceTier}</span> : null}
  </div>;
}

function newestFirst(runs: RequirementStageRun[]): RequirementStageRun[] {
  return [...runs].sort((left, right) => right.revision - left.revision || right.createdAt - left.createdAt || right.attempt - left.attempt);
}

// Match the read-only historical Do gate. A missing model may be diagnosed;
// a missing account or provider cannot be inferred from another attempt.
function canInspectTools(requirement: Requirement, run: RequirementStageRun): boolean {
  return Boolean(run.id !== requirement.activeStageRunId && run.stage === 'do' && (run.status === 'paused' || run.status === 'failed')
    && run.requested?.provider === 'codex' && run.observed?.provider === 'codex' && run.requested.accountRef
    && run.requested.accountRef === run.observed.accountRef && Number.isSafeInteger(run.cursor) && (run.cursor ?? 0) > 0
    && !run.controlIntent && !run.deferredLoopId && !run.unconfirmed && !run.recovery && run.sessionId && run.nativeThreadId
    && run.boundarySha && run.turnId && run.boundaryTurnId === run.turnId);
}

function requestedTier(value?: string): string {
  return value === 'fast' ? 'Fast（请求）' : value === 'default' ? '标准模式（请求）' : value || '未配置';
}

interface Props {
  requirement: Requirement;
  device: WebUiTransportTarget;
  onChanged: () => Promise<void>;
}

export default function RequirementStageRuns({ requirement, onChanged, device }: Props) {
  const { runs, supportsPlanRecovery, loading, failure, refresh } = useRequirementStageRuns(requirement, device);
  const [selectedId, setSelectedId] = useState('');
  useEffect(() => { setSelectedId(requirement.activeStageRunId || ''); }, [requirement.id, requirement.activeStageRunId]);
  const ordered = newestFirst(runs);
  const selected = ordered.find((run) => run.id === selectedId) || ordered.find((run) => run.id === requirement.activeStageRunId) || ordered[0];
  const matchesCandidate = (run: RequirementStageRun) => Boolean(run.candidateSha && run.candidateSha === requirement.reviewSnapshot?.commitSha
    && run.revision === requirement.reviewSnapshot.revision);
  const current = (run: RequirementStageRun) => run.id === requirement.activeStageRunId && run.revision === (requirement.executionRevision || 1)
    && (run.stage !== 'review' || matchesCandidate(run));
  const completed = !failure && !loading && requirement.activeStageStatus === 'completed' && ordered.find(run =>
    current(run) && run.stage === requirement.activeStage && (run.stage === 'review' || run.stage === 'do') && run.status === 'completed' && run.turnId);
  const currentReview = selected && current(selected) && requirement.status === 'review';
  const held = selected && current(selected) && (outcomePending(requirement) || selected.status === 'outcome_unknown');
  const live = selected && current(selected) && !held && ['queued', 'running'].includes(selected.status);
  const observed = selected?.observed?.evidenceSource ? selected.observed : undefined;
  const instructionCharacters = Array.from(selected?.instruction || '');

  if (!requirement.workflow) return <section className={styles.legacy}>
    <h3>模型阶段记录</h3>
    <p>此需求未启用分阶段模型流程。已有需求优化、执行会话和人工 / 外部 Review 保留真实来源，不补记为 Plan 或 Review 模型运行。</p>
  </section>;

  return <section className={styles.runs} aria-label="阶段执行记录">
    <div className={styles.heading}><h3>阶段执行与模型证据</h3><Button size="small" icon={<ReloadOutlined />} loading={loading} onClick={() => void refresh()}>刷新记录</Button></div>
    <p className={styles.muted}>Plan、Do、Review 分别运行；配置、解析与原生观测独立记录。阶段变化随服务端事件更新。</p>
    {completed ? <RequirementStageInspection key={JSON.stringify([device.scopeKey, requirement.id, requirement.updatedAt, completed.id, completed.revision, completed.turnId, completed.candidateSha])}
      device={device} requirement={requirement} active={completed} runs={runs} onSelect={setSelectedId} /> : null}
    <div className={styles.phaseRail}>{REQUIREMENT_STAGES.map((phase) => {
      const latest = ordered.find((run) => run.stage === phase && run.revision === (requirement.executionRevision || 1) && (phase !== 'review' || matchesCandidate(run)));
      const spec = requirement.workflow![phase];
      return <button type="button" key={phase} disabled={!latest} className={styles.phase} data-selected={selected?.id === latest?.id && Boolean(latest)} onClick={() => latest && setSelectedId(latest.id)}>
        <span className={styles.phaseIdentity}><strong>{STAGE_NAME[phase]}</strong><span>{latest ? STAGE_STATUS[latest.status] || latest.status : '尚未运行'}</span></span>
        <span className={styles.phaseConfiguration}><span className={styles.phaseConfigLabel}>配置模型</span><strong className={styles.phaseModel}>{spec.model || '未配置'}</strong><span>Effort：{spec.reasoningEffort || '未配置'}</span><span>服务模式：{requestedTier(spec.serviceTier)}</span></span>
      </button>;
    })}</div>
    <details className={styles.instructions}><summary>当前阶段配置</summary>
      <ul className={styles.configSummary}>{REQUIREMENT_STAGES.map((phase) => {
        const spec = requirement.workflow![phase];
        return <li key={phase}><strong>{STAGE_NAME[phase]} · {spec.name}</strong><span>{spec.model} · {spec.reasoningEffort} · {spec.serviceTier}</span><small>{spec.provider} · {spec.accountRef}</small><pre>{spec.developerInstructions || '未记录自定义指令'}</pre></li>;
      })}</ul>
    </details>
    {failure ? <div role="alert" className={styles.error}>阶段记录读取失败：{failure}。已有记录保留，尚未确认最新状态。</div> : null}
    {ordered.length > 1 ? <label className={styles.field}><span>当前与历史运行</span><Select aria-label="选择阶段运行记录" value={selected?.id} options={ordered.map((run) => ({ value: run.id, label: `修订 ${run.revision} · ${STAGE_NAME[run.stage]} · 第 ${run.attempt} 次 · ${STAGE_STATUS[run.status] || run.status}${current(run) ? ' · 当前' : ''}` }))} onChange={setSelectedId} /></label> : null}
    {selected ? <article className={styles.run}>
      <div className={styles.heading}><h4>{STAGE_NAME[selected.stage]}</h4><Space size={6} wrap><Tag color={STAGE_COLOR[selected.status]}>{STAGE_STATUS[selected.status] || selected.status}</Tag><Tag>修订 {selected.revision} · 第 {selected.attempt} 次</Tag>{!current(selected) ? <Tag>历史运行</Tag> : null}</Space></div>
      {selected.revision !== (requirement.executionRevision || 1) ? <p className={styles.muted}>这是历史修订。沿用的步骤仍需核对原实施记录，不能替代当前修订的阶段完成或验收凭证。</p> : null}
      <section className={styles.observedSummary} aria-label="本轮实际模型">
        <span>本轮实际</span><strong>{observed?.model || '待确认'}</strong>
        <small>Effort：{observed?.reasoningEffort || '待确认'} · 服务模式：{observed?.serviceTier === 'priority' ? 'priority（Fast 原生档位）' : observed?.serviceTier || '待确认'}</small>
        {!observed?.model ? <small className={styles.muted}>尚未收到可核实的模型回执，不使用配置值补齐。</small> : null}
      </section>
      {selected.stepBlockage ? <p role="status" className={styles.blockage}>{selected.stepBlockage}</p> : null}
      {selected.blockedReason ? <p role="status" className={styles.muted}>{selected.status === 'paused' ? '暂停决定：' : '阻塞原因：'}{selected.blockedReason}</p> : null}
      {selected.stage === 'review' ? <dl className={styles.metadata}><div><dt>本次审查 SHA</dt><dd>{selected.candidateSha || '尚未绑定固定候选'}</dd></div></dl> : null}
      {selected.stage === 'review' && selected.verdict ? <div className={styles.verdict}><Tag color={selected.verdict === 'approve' ? 'green' : 'orange'}>{selected.verdict === 'approve' ? 'AI Review 通过' : 'AI Review 要求修改'}</Tag>{currentReview ? <span>{selected.verdict === 'approve' ? '最终验收仍需人工核对并批准同一个候选 SHA。' : '保存纠偏指导并重新规划后，再执行和审查新的候选。'}</span> : null}</div> : null}
      {canInspectTools(requirement, selected)
        ? <RequirementToolHistory key={`${device.scopeKey}:${requirement.id}:${selected.id}:${selected.revision}:${selected.turnId}:${selected.cursor}`}
          device={device} id={requirement.id} run={selected} disabled={loading || Boolean(failure)} /> : null}
      {selected.sessionId ? <Button type="link" size="small" icon={<LinkOutlined />} href={`/ui/work?sessionId=${encodeURIComponent(selected.sessionId)}`}>打开此阶段的 Work 会话</Button> : null}
      {held ? <><p role="status" className={styles.muted}>{requirement.nextAction || selected.nextAction || '请核对原会话，工作区已保留。'}</p>
        {!failure && !loading && (selected.stage !== 'plan' || supportsPlanRecovery) ? <RequirementStageRecovery key={`${device.scopeKey}:${requirement.id}:${selected.id}:${selected.revision}:${selected.unconfirmed?.eventId}`}
          device={device} requirement={requirement} run={selected} onChanged={onChanged} onRefresh={refresh} /> : null}
        {!failure && !loading && selected.stage === 'plan' && !supportsPlanRecovery
          ? <span className={styles.muted}>当前设备未声明规划核对能力，请先核实服务版本。</span> : null}</>
        : current(selected) ? <RequirementStageControls device={device} requirement={requirement} run={selected} onChanged={onChanged} onRefresh={refresh} /> : null}
      {selected.unconfirmed ? <p className={styles.muted}>管理端记录：{selected.unconfirmed.kind} #{selected.unconfirmed.seq} · {stageTime(selected.unconfirmed.at)}</p> : null}
      {selected.recovery ? <p className={styles.muted}>{recoverySummary(selected.recovery)}{stageTime(selected.recovery.at)} 已核对外部影响，仅交接到新规划，未验收。<br />现场树：{selected.recovery.treeSha}</p> : null}
      <section className={styles.result} aria-label="阶段实时进度">
        <h5>{live ? '当前动作' : '该次运行最后记录的动作'}</h5><p>{selected.currentAction || '尚未收到此阶段的当前动作'}</p>
        <p className={styles.muted}>最近活动：{selected.lastActivityAt ? stageTime(selected.lastActivityAt) : '尚无原生活动时间'} · 记录更新：{stageTime(selected.updatedAt)}</p>
        {live ? <><h5>下一步</h5><p>{selected.nextAction || '尚未收到此阶段的下一步安排'}</p></> : null}
      </section>
      {selected.instruction ? <section className={styles.result} aria-label="本轮用户补充"><h5>本轮用户补充</h5>
        {instructionCharacters.length > 300 ? <>
          <pre className={styles.instructionPreview}>{instructionCharacters.slice(0, 300).join('')}…</pre>
          <details className={styles.instructions}><summary>展开完整补充 · {instructionCharacters.length} 字</summary><pre className={styles.fullInstruction} tabIndex={0}>{selected.instruction}</pre></details>
        </> : <pre>{selected.instruction}</pre>}
      </section> : null}
      <RequirementStageEvidence run={selected} />
      <section className={styles.result}><h5>阶段结果</h5>{selected.outputSummary ? <pre>{selected.outputSummary}</pre> : <p className={styles.muted}>尚未收到此阶段的结果摘要。不会使用旧阶段或配置文本代替执行结果。</p>}</section>
      <details className={styles.instructions}>
        <summary>运行追溯与会话标识</summary>
        <dl className={styles.metadata}>
          <div><dt>阶段运行</dt><dd>{selected.id}</dd></div>
          <div><dt>创建 / 更新</dt><dd>{stageTime(selected.createdAt)} / {stageTime(selected.updatedAt)}</dd></div>
          <div><dt>会话</dt><dd>{selected.sessionId || '尚未创建'}</dd></div>
          <div><dt>本轮 Turn</dt><dd>{selected.turnId || '尚未记录'}</dd></div>
          {selected.unconfirmed ? <>
            <div><dt>原生运行</dt><dd>{selected.unconfirmed.runId}</dd></div>
            <div><dt>核对事件</dt><dd>{selected.unconfirmed.eventId}</dd></div>
            {selected.unconfirmed.nativeThreadId && selected.unconfirmed.nativeThreadId !== selected.nativeThreadId ? <div><dt>终态观测线程</dt><dd>{selected.unconfirmed.nativeThreadId}</dd></div> : null}
          </> : null}
          {selected.nativeThreadId ? <div><dt>原生线程</dt><dd>{selected.nativeThreadId}</dd></div> : null}
          {selected.parentRunId ? <div><dt>前序运行</dt><dd>{selected.parentRunId}</dd></div> : null}
        </dl>
      </details>
    </article> : <p className={styles.muted}>{loading ? '正在读取阶段记录…' : failure ? '尚无法确认阶段运行记录。' : '已保存阶段配置，尚未启动原生阶段会话。进入排期并通过依赖门禁后，从 Plan 开始推进。'}</p>}
  </section>;
}
