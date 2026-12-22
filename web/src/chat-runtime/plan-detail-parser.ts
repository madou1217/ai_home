import { protocolFailure, record, text } from './dto-guards';
import type {
  PlanStep,
  PlanStepStatus,
  TimelineDetailByKind,
} from './timeline-details';

const PLAN_STATES = new Set(['draft', 'proposed', 'accepted', 'rejected'] as const);
const PLAN_STEP_STATUSES = new Set<PlanStepStatus>([
  'pending', 'in_progress', 'completed',
]);

export function parsePlanDetail(value: unknown): TimelineDetailByKind['plan'] {
  const source = record(value, 'chat_runtime_timeline_detail_invalid');
  return {
    ...(source.state === undefined || source.state === null ? {} : optionalState(source.state)),
    ...(source.steps === undefined || source.steps === null ? {} : { steps: planSteps(source.steps) }),
  };
}

// state 是展示用的可选字段：旧数据/异构 Provider 可能给出别的取值，
// 丢弃它即可，不能让整个会话因为一个可选字段打不开。
function optionalState(value: unknown): Partial<TimelineDetailByKind['plan']> {
  if (typeof value !== 'string' || !PLAN_STATES.has(value as never)) return {};
  return { state: value as NonNullable<TimelineDetailByKind['plan']['state']> };
}

function planSteps(value: unknown): readonly PlanStep[] {
  if (!Array.isArray(value)) return protocolFailure(code('steps'));
  return value.map((entry) => {
    const source = record(entry, code('steps'));
    return {
      step: text(source.step, code('step')),
      status: planStepStatus(source.status),
    };
  });
}

function planStepStatus(value: unknown): PlanStepStatus {
  const status = text(value, code('status')) as PlanStepStatus;
  if (!PLAN_STEP_STATUSES.has(status)) protocolFailure(code('status'));
  return status;
}

function code(field: string): string {
  return `chat_runtime_timeline_detail_${field}_invalid`;
}
