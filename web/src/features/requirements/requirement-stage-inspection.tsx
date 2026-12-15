import { useEffect, useRef, useState } from 'react';
import { Button, Tag } from 'antd';
import type { WebUiTransportTarget } from '@/services/webui-auth-transport';
import type { Requirement } from './requirements-api';
import type { RequirementStageRun } from './requirement-stage-types';
import { readStageInspection, type StageInspection } from './read-stage-inspection';
import styles from './requirement-stages.module.css';

interface Props {
  device: WebUiTransportTarget;
  requirement: Requirement;
  active: RequirementStageRun;
  runs: RequirementStageRun[];
  onSelect: (id: string) => void;
}

export default function RequirementStageInspection({ device, requirement, active, runs, onSelect }: Props) {
  const request = useRef<AbortController>();
  const [result, setResult] = useState<StageInspection | 'loading' | 'unavailable'>();
  useEffect(() => () => request.current?.abort(), []);
  async function inspect() {
    if (request.current) return;
    const controller = new AbortController();
    request.current = controller;
    setResult('loading');
    try {
      const view = await readStageInspection(requirement, active, runs, device, controller.signal);
      if (!controller.signal.aborted) setResult(view);
    } catch {
      if (!controller.signal.aborted) setResult('unavailable');
    } finally {
      request.current = undefined;
    }
  }
  const check = typeof result === 'object' ? result : undefined;
  return <section aria-label="当前修订执行证据">
    <div className={styles.verdict}>
      <Button size="small" loading={result === 'loading'} onClick={() => void inspect()}>核对执行证据</Button>
      <span role="status">
        {check ? <Tag color={check.verified ? 'success' : 'orange'}>修订 {active.revision} · {check.verified ? '阶段身份和步骤来源一致' : '证据未通过核对'}</Tag>
          : result === 'loading' ? '正在核对…' : result === 'unavailable' ? '未取得匹配的核对结果，请刷新记录并确认服务版本。' : '只读核对当前修订及沿用的步骤，不改变验收和交付记录。'}
      </span>
    </div>
    {check?.groups.map(({ steps, source, field }) => <div className={styles.compact} key={steps[0]}>
      <strong>步骤 {steps.join('、')}</strong>
      {source ? <>
        <span>{field === 'observed.model' ? '原生模型观测缺失或与派发不符' : `${field} 证据缺失或与派发不符`}</span>
        <Button size="small" type="link" onClick={() => onSelect(source.id)}>查看修订 {source.revision} · Do 第 {source.attempt} 次</Button>
      </> : <span>未能核实原始产出或纠偏记录</span>}
    </div>)}
    {check?.truncated ? <p className={styles.muted}>仅列出前 32 个受影响步骤，请核对完整时间线。</p> : null}
    {check ? <p className={styles.muted}>{check.verified ? '记录一致不代表业务验收或上线。' : '请核对原阶段和步骤记录。后续执行不能补签原始证据。'}</p> : null}
  </section>;
}
