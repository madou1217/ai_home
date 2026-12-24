import { Tag } from 'antd';
import type { RequirementStageRun, StageIdentity } from './requirement-stage-types';
import styles from './requirement-stages.module.css';

const FIELDS: Array<{ key: keyof StageIdentity; label: string }> = [
  { key: 'provider', label: 'Provider' }, { key: 'accountRef', label: '账号' },
  { key: 'model', label: '模型' }, { key: 'reasoningEffort', label: 'Effort' },
  { key: 'serviceTier', label: '服务模式' }, { key: 'sandbox', label: '文件权限' },
  { key: 'approvalPolicy', label: '审批策略' }, { key: 'networkAccess', label: '网络访问' }
];

function identityValue(identity: StageIdentity | undefined, key: keyof StageIdentity): string | undefined {
  const value = identity?.[key];
  if (typeof value === 'boolean') return value ? '允许（原生回执）' : '禁止（原生回执）';
  if (key === 'serviceTier' && value === 'priority') return 'priority（Fast 原生档位）';
  if (key === 'sandbox') return value === 'readOnly' ? '只读' : value === 'workspaceWrite' ? '工作区可写' : value;
  return value;
}

export default function RequirementStageEvidence({ run }: { run: RequirementStageRun }) {
  const observed = run.observed?.evidenceSource ? run.observed : undefined;
  return <section className={styles.evidence} aria-label="阶段模型证据">
    <div className={styles.evidenceColumns}>
      {[
        { title: '用户配置', identity: run.requested as StageIdentity, empty: '未配置', source: '本次运行冻结的请求' },
        { title: '运行环境解析', identity: run.resolved, empty: '尚未解析', source: run.resolved?.evidenceSource || '运行环境回执尚未提供来源' },
        { title: 'Codex 本轮观测', identity: observed, empty: '尚无原生观测', source: observed?.evidenceSource || '尚无可核实的原生证据来源' }
      ].map((column) => <section key={column.title} className={styles.identity}>
        <h5>{column.title}</h5>
        <dl>{FIELDS.map((field) => <div key={field.key}><dt>{field.label}</dt><dd>{identityValue(column.identity, field.key) || <span className={styles.muted}>{column.empty}</span>}</dd></div>)}</dl>
        <small className={styles.evidenceSource}>{column.source}</small>
      </section>)}
    </div>
    <p className={styles.muted}>观测只说明 Codex 本轮报告的选择；未提供的模型、Effort 或 Fast 回执保持未知，不使用配置值补齐，也不据此判断代理上游的物理模型。</p>
    <p className={styles.muted}>文件权限、审批与网络访问仅展示原生回执提供的字段。指令中的“只读”或名为 plan 的模式不会生成权限证明；未报告网络权限时保持未知。</p>
    <details className={styles.instructions}><summary>本次 Agent 配置 · {run.requested.name}</summary>
      {run.requested.description ? <p>{run.requested.description}</p> : null}
      <pre>{run.requested.developerInstructions || '未记录自定义指令'}</pre>
    </details>
    <details className={styles.instructions}><summary>原生子代理记录{run.subagents?.length ? ` · ${run.subagents.length}` : ''}</summary>
      {run.subagents?.length ? <ul className={styles.subagents}>{run.subagents.map((agent, index) => <li key={`${agent.threadId || 'event'}-${index}`}>
        <div className={styles.heading}><strong>{agent.role || '原生子代理事件'}</strong>{agent.status ? <Tag>{agent.status}</Tag> : null}</div>
        <dl className={styles.metadata}>
          <div><dt>父线程</dt><dd>{agent.parentThreadId || '原生关系未提供'}</dd></div>
          <div><dt>子线程</dt><dd>{agent.threadId || '原生线程未提供'}</dd></div>
          <div><dt>模型</dt><dd>{agent.model || '尚无原生观测'}</dd></div>
          <div><dt>Effort</dt><dd>{agent.reasoningEffort || '尚无原生观测'}</dd></div>
        </dl>
      </li>)}</ul> : <p className={styles.muted}>尚未收到可关联的原生子线程记录。对话中的代理名称、普通分支和工具 ID 不会被画成执行关系。</p>}
      <p className={styles.muted}>子代理运行设置以原生回执为准。此处尚未收到的账号、权限与服务模式不推断，也不提供独立 Fast 配置。</p>
    </details>
  </section>;
}
