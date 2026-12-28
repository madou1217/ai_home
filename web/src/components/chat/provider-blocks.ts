// =============================================================================
// Canonical ProviderBlock —— 归一渲染契约（前端适配层）
// -----------------------------------------------------------------------------
// 目标（见 tmp/provider-native-session-structure-comparison.md）：
//   渲染器只消费 canonical block，不再认 provider 私有名
//   （TodoWrite / update_plan / proposed_plan / thoughts / AskUserQuestion …）。
//
// 本模块是【唯一】知道这些私有名的地方：把 message-structure 产出的中间
// MessageBlock[] 分类成 ProviderBlock[]，渲染器据 `kind` 一一映射到叶子组件。
// 纯逻辑、无 React，便于单测与后续替换为后端直出 block。
// =============================================================================
import type { MessageBlock, ToolItem, StructuredChecklist } from './message-structure';
import { parseStructuredChecklist } from './message-structure';
import { parseUserAnswers } from './UserAnswersBlock';

export type SystemNoticeVariant =
  | 'fork_notice'
  | 'system_update'
  | 'untrusted_objective'
  | 'system_reminder'
  | 'system_message'
  | 'environment_context'
  | 'command_output'
  | 'slash_command'
  | 'skill_content';

export type ProviderBlock =
  | { kind: 'text'; value: string }
  | { kind: 'reasoning'; value: string }
  | { kind: 'checklist'; checklist: StructuredChecklist }
  | { kind: 'plan_text'; value: string }
  | { kind: 'question'; body: string; result?: string }
  | { kind: 'answers'; value: string }
  | { kind: 'goal'; context?: string; body?: string; result?: string }
  | { kind: 'memory_citation'; value: string }
  | { kind: 'task_event'; value: string }
  | { kind: 'background_result'; resultKind: string; id?: string; state?: string; command?: string; value: string }
  | { kind: 'system_notice'; variant: SystemNoticeVariant; name: string; value: string; attrs?: Record<string, string> }
  | { kind: 'shell'; name: string; body: string; result?: string }
  // 子代理任务（opencode=task / claude=Task 等派生并行子代理的工具调用）：
  // 用任务描述做标题,多个并行子代理各自成卡、天然可区分。
  | {
      kind: 'subagent';
      description: string;
      prompt: string;
      result?: string;
      childSessionId?: string;
      agentNickname?: string;
      status?: string;
      createdAt?: number;
      updatedAt?: number;
    }
  | { kind: 'tool'; name: string; body: string; result?: string }
  | { kind: 'tool_group'; items: ToolItem[] }
  | { kind: 'generic_tag'; name: string; value: string; orphanClose?: boolean };

const GOAL_TOOL_NAMES = new Set(['create_goal', 'update_goal', 'get_goal']);
const QUESTION_TOOL_NAMES = new Set(['request_user_input', 'AskUserQuestion']);
const SHELL_TOOL_NAMES = new Set(['Bash', 'Terminal', 'Git']);
const STRUCTURED_USER_TAGS = new Set([
  'request_user_input',
  'task-notification',
  'background-result',
  'shell',
  'fork-notice',
  'system-update',
  'untrusted_objective',
  'system-reminder',
  'system-message',
  'environment_context',
  'local-command-stdout',
  'command-name',
  'command-message',
  'command-args',
  'skill_content',
  'oai-mem-citation'
]);

// goal_context 与 codex_internal_context 是同一类目标上下文，分发时不关心来源 tag。
export function isGoalContextTag(name: string, value: string) {
  const tagName = String(name || '').trim();
  return (tagName === 'codex_internal_context' || tagName === 'goal_context')
    && String(value || '').includes('<objective>');
}

export function isStructuredUserTag(name: string, value: string) {
  const tagName = String(name || '').trim().toLowerCase();
  return isGoalContextTag(name, value) || STRUCTURED_USER_TAGS.has(tagName);
}

function classifyTag(
  name: string,
  value: string,
  orphanClose?: boolean,
  attrs?: Record<string, string>
): ProviderBlock {
  const n = String(name || '').trim();
  const nl = n.toLowerCase();
  // 保持与旧 TagBlock 完全一致的判定顺序，避免任何渲染回归。
  if (n === 'proposed_plan') return { kind: 'plan_text', value };
  if (n === 'thinking') return { kind: 'reasoning', value };
  if ((n === 'answers' || n === 'answer') && parseUserAnswers(value)) return { kind: 'answers', value };
  if (QUESTION_TOOL_NAMES.has(n)) return { kind: 'question', body: value };
  if (orphanClose) return { kind: 'generic_tag', name: n, value: '', orphanClose: true };
  if (n === 'oai-mem-citation') return { kind: 'memory_citation', value };
  if (n === 'task-notification') return { kind: 'task_event', value };
  if (isGoalContextTag(n, value)) return { kind: 'goal', context: value };
  if (nl === 'background-result') {
    return {
      kind: 'background_result',
      resultKind: attrs?.kind || 'task',
      id: attrs?.id,
      state: attrs?.state,
      command: attrs?.command,
      value
    };
  }
  if (nl === 'shell' && (attrs?.id || attrs?.command || attrs?.state)) {
    return {
      kind: 'background_result',
      resultKind: 'shell',
      id: attrs?.id,
      state: attrs?.state,
      command: attrs?.command,
      value
    };
  }
  if (nl === 'fork-notice') return { kind: 'system_notice', variant: 'fork_notice', name: n, value, attrs };
  if (nl === 'system-update') return { kind: 'system_notice', variant: 'system_update', name: n, value, attrs };
  if (nl === 'untrusted_objective') return { kind: 'system_notice', variant: 'untrusted_objective', name: n, value, attrs };
  if (nl === 'system-reminder') return { kind: 'system_notice', variant: 'system_reminder', name: n, value, attrs };
  if (nl === 'system-message') return { kind: 'system_notice', variant: 'system_message', name: n, value, attrs };
  if (nl === 'environment_context') return { kind: 'system_notice', variant: 'environment_context', name: n, value, attrs };
  if (nl === 'local-command-stdout') return { kind: 'system_notice', variant: 'command_output', name: n, value, attrs };
  if (nl === 'command-name' || nl === 'command-message' || nl === 'command-args') {
    return { kind: 'system_notice', variant: 'slash_command', name: n, value, attrs };
  }
  if (nl === 'skill_content') return { kind: 'system_notice', variant: 'skill_content', name: n, value, attrs };
  return { kind: 'generic_tag', name: n, value };
}

// task/Task 的入参形态：{description, prompt, ...}——是「派生子代理」而非计划清单。
type SubagentInvocation = {
  description: string;
  prompt: string;
  childSessionId?: string;
  agentNickname?: string;
  status?: string;
  createdAt?: number;
  updatedAt?: number;
};

function parseSubagentInvocation(name: string, body: string): SubagentInvocation | null {
  const toolName = String(name || '').trim().toLowerCase();
  if (toolName !== 'task' && toolName !== 'spawn_agent') return null;
  try {
    const parsed = JSON.parse(String(body || ''));
    const description = String(
      parsed?.description
      || parsed?.title
      || parsed?.task_name
      || parsed?.agent_nickname
      || ''
    ).trim();
    const prompt = String(parsed?.prompt || '').trim();
    if (!description && !prompt) return null;
    if (toolName === 'task') {
      return { description: description || '子代理任务', prompt };
    }
    return {
      description: description || '子代理任务',
      prompt,
      childSessionId: String(parsed?.child_session_id || '').trim(),
      agentNickname: String(parsed?.agent_nickname || '').trim(),
      status: String(parsed?.status || '').trim(),
      createdAt: Number(parsed?.created_at) || 0,
      updatedAt: Number(parsed?.updated_at) || 0
    };
  } catch {
    return null;
  }
}

function classifyTool(name: string, body: string, result?: string): ProviderBlock {
  const n = String(name || '').trim();
  // 结构化 checklist（TodoWrite / update_plan / Task）优先；解析失败回退普通工具。
  const checklist = parseStructuredChecklist(n, body, result);
  if (checklist) return { kind: 'checklist', checklist };
  const subagent = parseSubagentInvocation(n, body);
  if (subagent) {
    return result === undefined
      ? { kind: 'subagent', ...subagent }
      : { kind: 'subagent', ...subagent, result };
  }
  if (GOAL_TOOL_NAMES.has(n)) return { kind: 'goal', body, result };
  if (n === 'proposed_plan') return { kind: 'plan_text', value: body };
  if (QUESTION_TOOL_NAMES.has(n)) return { kind: 'question', body, result };
  if (
    (n === 'answers' || n === 'answer' || (body.includes('"answers"') && (n === 'UserResponse' || n === 'SubmitAnswers')))
    && parseUserAnswers(body)
  ) {
    return { kind: 'answers', value: body };
  }
  if (SHELL_TOOL_NAMES.has(n) && body) return { kind: 'shell', name: n, body, result };
  return { kind: 'tool', name: n, body, result };
}

function isGoalActivationLead(text: string): boolean {
  return /A goal is now active for this session\./i.test(text)
    && /The objective below is user-provided data/i.test(text);
}

function isGoalActivationTail(text: string): boolean {
  return /Start now\. Treat the objective as your directive/i.test(text)
    || /When you end a turn, a reviewer checks the conversation against the objective/i.test(text);
}

function coalesceProviderBlocks(blocks: ProviderBlock[]): ProviderBlock[] {
  const out: ProviderBlock[] = [];
  for (let i = 0; i < blocks.length; i += 1) {
    const current = blocks[i];

    // Coalesce OpenCode goal activation wrapper around <untrusted_objective> into a single clean card.
    if (
      current.kind === 'text'
      && isGoalActivationLead(current.value)
      && blocks[i + 1]?.kind === 'system_notice'
      && (blocks[i + 1] as Extract<ProviderBlock, { kind: 'system_notice' }>).variant === 'untrusted_objective'
    ) {
      const objBlock = blocks[i + 1] as Extract<ProviderBlock, { kind: 'system_notice' }>;
      const parts = [current.value.trim()];
      let skip = 1;
      const tail = blocks[i + 2];
      if (tail?.kind === 'text' && isGoalActivationTail(tail.value)) {
        parts.push(tail.value.trim());
        skip = 2;
      }
      out.push({
        kind: 'system_notice',
        variant: 'untrusted_objective',
        name: objBlock.name,
        value: objBlock.value,
        attrs: {
          ...objBlock.attrs,
          mode: 'goal_activation',
          directive: parts.join('\n\n')
        }
      });
      i += skip;
      continue;
    }

    // Coalesce adjacent slash command tags (<command-name>, <command-message>, <command-args>) into one block.
    if (current.kind === 'system_notice' && current.variant === 'slash_command') {
      let commandName = '';
      let commandMessage = '';
      let commandArgs = '';
      let cursor = i;
      while (cursor < blocks.length) {
        const candidate = blocks[cursor];
        if (candidate.kind !== 'system_notice' || candidate.variant !== 'slash_command') break;
        const nl = candidate.name.toLowerCase();
        if (nl === 'command-name') commandName = candidate.value;
        else if (nl === 'command-message') commandMessage = candidate.value;
        else if (nl === 'command-args') commandArgs = candidate.value;
        cursor += 1;
      }
      const label = commandName || (commandMessage ? `/${commandMessage}` : '/command');
      out.push({
        kind: 'system_notice',
        variant: 'slash_command',
        name: 'slash_command',
        value: commandArgs,
        attrs: { command: label, ...(commandArgs ? { args: commandArgs } : {}) }
      });
      i = cursor - 1;
      continue;
    }

    out.push(current);
  }
  return out;
}

/** 把中间 MessageBlock[] 归一成 canonical ProviderBlock[]。 */
export function toProviderBlocks(blocks: MessageBlock[]): ProviderBlock[] {
  const out: ProviderBlock[] = [];
  for (const block of blocks) {
    switch (block.type) {
      case 'text':
        out.push({ kind: 'text', value: block.value });
        break;
      case 'thinking':
        out.push({ kind: 'reasoning', value: block.value });
        break;
      case 'tool_use':
        out.push(classifyTool(block.name, block.body, block.result));
        break;
      case 'tool_group':
        out.push({ kind: 'tool_group', items: block.items });
        break;
      case 'tag':
        out.push(classifyTag(block.name, block.value, block.orphanClose, block.attrs));
        break;
    }
  }
  return coalesceProviderBlocks(out);
}
