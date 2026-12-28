export type PlanStepStatus = 'pending' | 'in_progress' | 'completed';

export interface PlanStep {
  readonly step: string;
  readonly status: PlanStepStatus;
}

export interface TimelineMessageMetrics {
  durationMs?: number;
  ttftMs?: number;
  outputTokens?: number;
  tokensPerSec?: number;
  inputTokens?: number;
  contextTokens?: number;
  contextWindow?: number;
}

export interface SubagentReceiverAgent {
  readonly threadId: string;
  readonly agentNickname?: string;
  readonly agentRole?: string;
}

export interface SubagentStateEntry {
  readonly status?: string;
  readonly message?: string;
}

export interface TimelineDetailByKind {
  message: {
    role: 'user' | 'assistant' | 'system';
    originalContent?: string;
    phase?: string;
    model?: string;
    /** 本轮实际生效的推理强度；provider 没有档位概念时缺省（界面留空）。 */
    effort?: string;
    images?: readonly string[];
    metrics?: TimelineMessageMetrics;
  };
  reasoning: { summary?: string; segments?: readonly string[]; metrics?: TimelineMessageMetrics };
  plan: {
    state?: 'draft' | 'proposed' | 'accepted' | 'rejected';
    steps?: readonly PlanStep[];
  };
  tool: {
    name: string; callId?: string; input?: unknown; result?: unknown;
    exitCode?: number; server?: string;
  };
  shell: {
    command: string; cwd?: string; callId?: string; output?: string;
    exitCode?: number; processId?: string | number; actions?: readonly unknown[];
  };
  diff: { paths?: readonly string[]; patch?: string };
  file_change: { callId?: string; changes: readonly unknown[]; diff?: string };
  terminal: {
    stream: 'stdin' | 'stdout' | 'stderr'; terminalId?: string; artifactId?: string;
  };
  question: { interactionId: string; options?: readonly string[]; answered?: boolean };
  approval: { interactionId: string; action: string; decision?: 'allow' | 'deny' };
  subagent: {
    agentId: string;
    state?: string;
    tool?: string;
    prompt?: string;
    model?: string;
    reasoningEffort?: string;
    agentNickname?: string;
    agentRole?: string;
    senderThreadId?: string;
    receiverThreadIds?: readonly string[];
    receiverAgents?: readonly SubagentReceiverAgent[];
    agentsStates?: Readonly<Record<string, SubagentStateEntry>>;
  };
  command: { commandId: string; command: string };
  attachment: { name: string; mimeType: string; url?: string };
  artifact: { artifactId: string; name: string; mimeType: string; size?: number };
  notice: { level: 'info' | 'warning' | 'success'; code?: string };
  error: { code: string; retryable?: boolean };
}
