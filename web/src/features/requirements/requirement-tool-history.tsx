import { useEffect, useRef, useState } from 'react';
import { Button } from 'antd';
import type { WebUiTransportTarget } from '@/services/webui-auth-transport';
import type { RequirementStageRun, StageToolEvidence } from './requirement-stage-types';
import { requirementsAPI } from './requirements-api';
import styles from './requirement-stages.module.css';

function describe(evidence: StageToolEvidence): string {
  const notes: string[] = [];
  if (evidence.unknownCount) notes.push(`${evidence.unknownCount} 条工具回执结果未确认，首条为管理端事件 #${evidence.firstUnknownSeq}`);
  if (evidence.pending) notes.push('有工具缺少结束记录');
  if (evidence.terminalUnknown) {
    notes.push('管理端无法确认原生执行结果');
    const shell = evidence.shellComparison;
    if (shell) {
      notes.push(`原生记录有 ${shell.nativeCompleted} 条命令结束回执，其中 ${shell.missing} 条命令未出现在管理时间线中`);
      if (shell.missingAfterTerminal) notes.push(`缺失的记录中有 ${shell.missingAfterTerminal} 条晚于管理端报错`);
    } else {
      notes.push('无法核实是否漏记整条命令');
    }
  }
  const tools = notes.length ? `${notes.join('；')}。请核对原会话，勿按旧记录重试。` : '本轮记录中没有结果待核对的工具回执，不代表执行成功。';
  if (!evidence.modelCheck) return tools;
  const model = {
    matched: '原生记录的模型和推理强度与派发一致',
    mismatch: '原生记录、历史观测或派发配置中的模型或推理强度不一致',
    unavailable: '无法从原生记录核实模型和推理强度',
  }[evidence.modelCheck];
  return `${tools} ${model}。原阶段缺少模型观测，审计结论不变。`;
}

interface Props {
  disabled: boolean;
  device: WebUiTransportTarget;
  id: string;
  run: RequirementStageRun;
}

// Mounted only for the selected historical turn. No background history scans.
export default function RequirementToolHistory({ device, id, run, disabled }: Props) {
  const active = useRef<AbortController>();
  const [reading, setReading] = useState(false);
  const [note, setNote] = useState('');
  useEffect(() => () => active.current?.abort(), []);
  async function inspect() {
    if (disabled || active.current) return;
    const controller = new AbortController();
    active.current = controller;
    setReading(true);
    setNote('');
    try {
      const evidence = await requirementsAPI.historicalTools(id, run, device, controller.signal);
      if (!controller.signal.aborted) setNote(describe(evidence));
    } catch {
      if (!controller.signal.aborted) setNote('无法核对本轮原始回执，请检查原设备及记录是否完整。');
    } finally {
      active.current = undefined;
      if (!controller.signal.aborted) setReading(false);
    }
  }
  return <div className={styles.muted}>
    <Button size="small" disabled={disabled} loading={reading} onClick={() => void inspect()}>核对本轮工具回执</Button>{' '}
    <span role="status">{note || '只读，不会重试或修改历史。'}</span>
  </div>;
}
