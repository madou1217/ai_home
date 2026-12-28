import { memo, useCallback, useMemo, useState } from 'react';
import {
  AimOutlined,
  BellOutlined,
  BranchesOutlined,
  CheckOutlined,
  CodeOutlined,
  CopyOutlined,
  FileTextOutlined,
  FolderOpenOutlined,
  InfoCircleOutlined
} from '@ant-design/icons';
import { message as toast } from 'antd';
import EventBlock, { type EventStatus } from './EventBlock';
import evt from './EventBlock.module.css';
import MessageMarkdown from './MessageMarkdown';
import type { SystemNoticeVariant } from './provider-blocks';
import { writeClipboardText } from '@/utils/clipboard';
import styles from './RuntimeTagBlock.module.css';

interface BackgroundResultBlockProps {
  resultKind: string;
  id?: string;
  state?: string;
  command?: string;
  value: string;
  mobile?: boolean;
  mdComponents?: any;
}

interface SystemNoticeBlockProps {
  variant: SystemNoticeVariant;
  name: string;
  value: string;
  attrs?: Record<string, string>;
  mobile?: boolean;
  mdComponents?: any;
}

function compactId(id?: string): string {
  const raw = String(id || '').trim();
  if (!raw) return '';
  if (raw.length <= 16) return raw;
  return `${raw.slice(0, 10)}…${raw.slice(-4)}`;
}

function firstNonEmptyLine(text: string, maxLen = 72): string {
  const line = String(text || '')
    .split('\n')
    .map((entry) => entry.trim())
    .find(Boolean) || '';
  if (!line) return '';
  return line.length > maxLen ? `${line.slice(0, maxLen)}…` : line;
}

function parseBackgroundOutput(raw: string): {
  body: string;
  exitLabel: string | null;
  exitCode: number | null;
  timeoutText: string | null;
} {
  let text = String(raw || '').replace(/\r\n?/g, '\n').trim();
  let exitLabel: string | null = null;
  let exitCode: number | null = null;
  let timeoutText: string | null = null;

  const exitMatch = text.match(/(?:^|\n)Exit code:\s*(\d+)(?:\s*\(([^)]+)\))?\s*$/i);
  if (exitMatch) {
    exitCode = Number(exitMatch[1]);
    exitLabel = exitMatch[2] ? `${exitCode} (${exitMatch[2]})` : String(exitCode);
    text = text.slice(0, exitMatch.index).trim();
  }

  const inlineZeroMatch = text.match(/^\(no output,\s*exit code\s*(\d+)\)$/i);
  if (inlineZeroMatch) {
    exitCode = Number(inlineZeroMatch[1]);
    exitLabel = String(exitCode);
    text = '(no output)';
  }

  const timeoutMatch = text.match(/(?:^|\n)(Command timed out after [^\n]+)\s*$/i);
  if (timeoutMatch) {
    timeoutText = timeoutMatch[1].trim();
    text = text.slice(0, timeoutMatch.index).trim();
  }

  return { body: text, exitLabel, exitCode, timeoutText };
}

function resolveBackgroundStatus(
  state: string | undefined,
  parsed: ReturnType<typeof parseBackgroundOutput>
): EventStatus {
  const normalized = String(state || '').trim().toLowerCase();
  if (normalized === 'running' || normalized === 'in_progress' || normalized === 'pending') {
    return { label: '运行中', tone: 'running', dot: true };
  }
  if (normalized === 'cancelled' || normalized === 'canceled' || normalized === 'aborted') {
    return { label: '已取消', tone: 'cancelled' };
  }
  if (parsed.timeoutText) {
    return {
      label: parsed.exitCode != null ? `超时 · 退出 ${parsed.exitCode}` : '超时',
      tone: 'attention'
    };
  }
  if (parsed.exitCode != null && parsed.exitCode !== 0) {
    return {
      label: parsed.exitLabel ? `退出 ${parsed.exitLabel}` : `退出 ${parsed.exitCode}`,
      tone: 'failed'
    };
  }
  if (normalized === 'failed' || normalized === 'error') {
    return { label: '失败', tone: 'failed' };
  }
  return { label: '完成', tone: 'success' };
}

export const BackgroundResultBlock = memo(function BackgroundResultBlock({
  resultKind,
  id,
  state,
  command,
  value,
  mobile = false,
  mdComponents
}: BackgroundResultBlockProps) {
  const [copied, setCopied] = useState(false);
  const parsed = useMemo(() => parseBackgroundOutput(value), [value]);
  const status = useMemo(() => resolveBackgroundStatus(state, parsed), [parsed, state]);

  const isSubagent = resultKind.toLowerCase() === 'subagent';
  const isShell = resultKind.toLowerCase() === 'shell' || Boolean(command);
  const title = isSubagent ? '后台子代理结果' : isShell ? '后台命令结果' : '后台任务结果';
  const icon = isSubagent ? <BranchesOutlined /> : isShell ? <CodeOutlined /> : <BellOutlined />;
  const preview = firstNonEmptyLine(command || parsed.body || value, 68);

  const handleCopyCommand = useCallback(() => {
    if (!command || copied) return;
    writeClipboardText(command).then(() => {
      setCopied(true);
      toast.success('命令已复制', 1);
      window.setTimeout(() => setCopied(false), 1800);
    }).catch(() => {
      toast.error('复制失败');
    });
  }, [command, copied]);

  const isNoOutput = !parsed.body || /^\(no output\)$/i.test(parsed.body);

  return (
    <EventBlock
      tone={isSubagent ? 'plan' : 'tool'}
      icon={icon}
      title={title}
      preview={preview}
      meta={id ? <span className={evt.metaText} title={id}>{compactId(id)}</span> : null}
      status={status}
      collapsible
      defaultOpen={false}
      dense={mobile}
      aria-label={title}
    >
      {command ? (
        <div className={styles.commandStrip}>
          <pre className={styles.commandCode}>{`$ ${command}`}</pre>
          <button type="button" className={styles.copyBtn} onClick={handleCopyCommand} aria-label="复制命令">
            {copied ? <CheckOutlined /> : <CopyOutlined />}
            <span>{copied ? '已复制' : '复制'}</span>
          </button>
        </div>
      ) : null}
      {isSubagent && !isNoOutput ? (
        <div className={evt.prose}>
          <MessageMarkdown value={parsed.body} components={mdComponents} forceMarkdown />
        </div>
      ) : isNoOutput ? (
        <div className={styles.emptyOutput}>(无输出)</div>
      ) : (
        <pre className={styles.outputPre}>{parsed.body}</pre>
      )}
      {parsed.timeoutText ? <div className={styles.timeoutNote}>{parsed.timeoutText}</div> : null}
    </EventBlock>
  );
});

function extractNestedObjective(text: string): { objective: string; note: string } | null {
  const match = String(text || '').match(/<untrusted_objective(?:\s+[^>]*)?>([\s\S]*?)<\/untrusted_objective>/i);
  if (!match) return null;
  const objective = match[1].trim();
  const note = String(text || '').replace(match[0], '').trim();
  return { objective, note };
}

function parseSystemMessageRules(text: string): Array<{ name: string; body: string }> | null {
  const rules: Array<{ name: string; body: string }> = [];
  const pattern = /<rule(?:\s+name="([^"]*)")?[^>]*>([\s\S]*?)<\/rule>/gi;
  let match: RegExpExecArray | null;
  while ((match = pattern.exec(String(text || ''))) !== null) {
    rules.push({ name: match[1] || '规则', body: match[2].trim() });
  }
  return rules.length > 0 ? rules : null;
}

function extractCwdPreview(text: string): string {
  const cwdMatch = String(text || '').match(/<cwd>([^<]+)<\/cwd>/i);
  if (cwdMatch?.[1]) return cwdMatch[1].trim();
  return firstNonEmptyLine(text, 72);
}

export const SystemNoticeBlock = memo(function SystemNoticeBlock({
  variant,
  value,
  attrs,
  mobile = false,
  mdComponents
}: SystemNoticeBlockProps) {
  if (variant === 'fork_notice') {
    return (
      <EventBlock
        tone="notify"
        icon={<BranchesOutlined />}
        title="会话分支提示"
        preview="此会话从另一会话分支复制而来，共享工作区但独立演进"
        collapsible
        defaultOpen={false}
        dense={mobile}
        aria-label="会话分支提示"
      >
        <div className={evt.prose}>
          <MessageMarkdown value={value} components={mdComponents} forceMarkdown />
        </div>
      </EventBlock>
    );
  }

  if (variant === 'system_update') {
    const nested = extractNestedObjective(value);
    if (nested) {
      return (
        <EventBlock
          tone="goal"
          icon={<AimOutlined />}
          title="系统更新 · 目标提醒"
          preview={firstNonEmptyLine(nested.objective, 68)}
          collapsible
          defaultOpen={false}
          dense={mobile}
          aria-label="系统更新 · 目标提醒"
        >
          <div className={styles.objectiveText}>{nested.objective}</div>
          <div className={styles.noteCaption}>会话目标持续生效</div>
        </EventBlock>
      );
    }
    return (
      <EventBlock
        tone="notify"
        icon={<InfoCircleOutlined />}
        title="系统更新"
        preview={firstNonEmptyLine(value, 72)}
        collapsible
        defaultOpen={false}
        dense={mobile}
        aria-label="系统更新"
      >
        <div className={evt.prose}>
          <MessageMarkdown value={value} components={mdComponents} forceMarkdown />
        </div>
      </EventBlock>
    );
  }

  if (variant === 'untrusted_objective') {
    const isActivation = attrs?.mode === 'goal_activation';
    const directive = attrs?.directive;
    return (
      <EventBlock
        tone="goal"
        icon={<AimOutlined />}
        title={isActivation ? '会话目标' : '用户目标'}
        status={isActivation ? { label: '目标生效', tone: 'running', dot: false } : undefined}
        collapsible
        defaultOpen
        dense={mobile}
        aria-label={isActivation ? '会话目标' : '用户目标'}
      >
        <div className={styles.objectiveText}>{value}</div>
        {directive ? (
          <details className={styles.directiveDetails}>
            <summary className={styles.directiveSummary}>查看系统目标执行指令</summary>
            <div className={styles.directiveBody}>{directive}</div>
          </details>
        ) : null}
      </EventBlock>
    );
  }

  if (variant === 'system_message' || variant === 'system_reminder') {
    const isMessage = variant === 'system_message';
    const rules = isMessage ? parseSystemMessageRules(value) : null;
    const previewText = rules ? rules.map((r) => r.name).join(' · ') : firstNonEmptyLine(value, 72);
    return (
      <EventBlock
        tone="notify"
        icon={<InfoCircleOutlined />}
        title={isMessage ? '系统规则' : '系统提醒'}
        preview={previewText}
        collapsible
        defaultOpen={false}
        dense={mobile}
        aria-label={isMessage ? '系统规则' : '系统提醒'}
      >
        {rules ? (
          rules.map((rule, idx) => (
            <div key={`${rule.name}-${idx}`} className={styles.ruleSection}>
              <div className={styles.ruleTitle}>{rule.name}</div>
              <div className={evt.prose}>
                <MessageMarkdown value={rule.body} components={mdComponents} forceMarkdown />
              </div>
            </div>
          ))
        ) : (
          <div className={evt.prose}>
            <MessageMarkdown value={value} components={mdComponents} forceMarkdown />
          </div>
        )}
      </EventBlock>
    );
  }

  if (variant === 'environment_context') {
    return (
      <EventBlock
        tone="neutral"
        icon={<FolderOpenOutlined />}
        title="环境上下文"
        preview={extractCwdPreview(value)}
        collapsible
        defaultOpen={false}
        dense={mobile}
        aria-label="环境上下文"
      >
        <pre className={styles.outputPre}>{value}</pre>
      </EventBlock>
    );
  }

  if (variant === 'command_output') {
    return (
      <EventBlock
        tone="tool"
        icon={<CodeOutlined />}
        title="本地命令输出"
        preview={firstNonEmptyLine(value, 72)}
        collapsible
        defaultOpen={false}
        dense={mobile}
        aria-label="本地命令输出"
      >
        <pre className={styles.outputPre}>{value}</pre>
      </EventBlock>
    );
  }

  if (variant === 'slash_command') {
    const commandLabel = attrs?.command || '/command';
    const args = attrs?.args || value;
    const isLong = args.length > 80 || args.includes('\n');
    return (
      <EventBlock
        tone="plan"
        icon={<CodeOutlined />}
        title={commandLabel}
        preview={firstNonEmptyLine(args, 68)}
        collapsible={isLong}
        defaultOpen={false}
        dense={mobile}
        aria-label={`斜杠命令 ${commandLabel}`}
      >
        {args ? <div className={styles.objectiveText}>{args}</div> : null}
      </EventBlock>
    );
  }

  // skill_content
  const cleanedSkillBody = String(value || '').replace(/<skill_files>[\s\S]*?<\/skill_files>/gi, '').trim();
  const skillTitle = attrs?.name ? `技能 · ${attrs.name}` : '技能内容';
  return (
    <EventBlock
      tone="memory"
      icon={<FileTextOutlined />}
      title={skillTitle}
      preview={firstNonEmptyLine(cleanedSkillBody, 68)}
      collapsible
      defaultOpen={false}
      dense={mobile}
      aria-label={skillTitle}
    >
      <div className={evt.prose}>
        <MessageMarkdown value={cleanedSkillBody} components={mdComponents} forceMarkdown />
      </div>
    </EventBlock>
  );
});
