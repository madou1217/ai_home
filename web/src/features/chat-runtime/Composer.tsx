import type { CarryDraft } from './composer-draft-store';
import { useCallback, useEffect, useRef, type ClipboardEvent } from 'react';
import { Input, message } from 'antd';
import Button from '@/components/ui/AppButton';
import { useSessionSelector } from '@/chat-runtime';
import type { ChatAccount } from '@/types';
import type { SessionProjectionStore, SessionRuntimeController } from '@/chat-runtime';
import type { RuntimeComposerCatalogState } from './use-runtime-composer-catalog';
import type { ApprovalMode } from './session-surface-policy';
import type { SessionRuntimeActions } from './session-runtime-actions';
import ComposerToolbar from './ComposerToolbar';
import ComposerAttachmentPreview from './ComposerAttachmentPreview';
import SessionMetrics from './SessionMetrics';
import ChatSessionSettings from './ChatSessionSettings';
import { useComposerController } from './use-composer-controller';
import { useComposerFileReferences } from './use-composer-file-references';
import FileReferencePopover from '@/components/chat/FileReferencePopover';
import styles from './session-runtime.module.css';
import { CHAT_ATTACHMENT_ACCEPT, buildPastedTextFile, shouldConvertLargePaste } from '@/components/chat/attachment-files';
import { ensureLargePasteSettingsLoaded } from './use-large-paste-settings';
import {
  CHAT_MINI_WINDOW_REFERENCE_EVENT,
  takePendingChatReferences,
  type ChatReferenceDetail,
} from '@/components/chat/chat-global-shortcuts';

export interface ComposerProps {
  readonly workspaceMode?: 'chat' | 'work';
  readonly store: SessionProjectionStore;
  readonly actions: SessionRuntimeActions;
  readonly accounts: readonly ChatAccount[];
  readonly accountRef: string;
  readonly provider: string;
  readonly projectPath?: string;
  /** 会话尚未绑定原生/运行时会话（新会话草稿）。 */
  readonly draft?: boolean;
  readonly draftInstance?: string;
  readonly catalog: RuntimeComposerCatalogState;
  readonly selectedModel: string;
  readonly approvalMode: ApprovalMode;
  readonly onAccountChange: (account: ChatAccount, carryDraft: CarryDraft) => void;
  readonly onModelChange: (model: string) => void;
  readonly onApprovalModeChange: (mode: ApprovalMode) => void;
  readonly uploadAttachments: SessionRuntimeController['uploadAttachments'];
  readonly terminalOpen: boolean;
  readonly onToggleTerminal: () => void;
  /** 快速窗口：把「引用到 Chat」的文字 / 文件作为附件收进来。 */
  readonly acceptsReferences?: boolean;
}

export default function Composer(props: ComposerProps) {
  const controller = useComposerController(props);
  const textareaRef = useRef<HTMLTextAreaElement | null>(null);
  const fileRefs = useComposerFileReferences(controller.input, controller.setInput, props.projectPath, textareaRef);
  // 粘贴阈值来自 Server 配置（默认 200，最小 50）。
  useEffect(() => { void ensureLargePasteSettingsLoaded(); }, []);
  const fileInputRef = useRef<HTMLInputElement>(null);
  const selectImages = useCallback(() => fileInputRef.current?.click(), []);
  const compactContext = useCallback((): void => {
    void props.actions.executeSlash('compact').catch((error) => {
      message.error(error instanceof Error ? error.message : '压缩失败');
    });
  }, [props.actions]);
  const handlePaste = useCallback((event: ClipboardEvent<HTMLTextAreaElement>): void => {
    const files = Array.from(event.clipboardData?.files || []);
    if (files.length > 0) {
      if (!controller.canAttach) {
        event.preventDefault();
        message.error('当前投递方式不支持附件');
        return;
      }
      event.preventDefault();
      void controller.addAttachments(files);
      return;
    }
    const text = event.clipboardData?.getData('text/plain') || '';
    if (!shouldConvertLargePaste(text)) return;
    event.preventDefault();
    if (!controller.canAttach) {
      message.error('当前投递方式不支持大文本附件');
      return;
    }
    void controller.addAttachments([buildPastedTextFile(text)]);
  }, [controller]);
  // 「万物皆可引用」：文字一律走附件（与大段粘贴同一条路径，可切割读取），文件原样附上。
  const acceptReference = useCallback((detail: ChatReferenceDetail | null | undefined): void => {
    if (!detail) return;
    const files = [...(detail.files || [])];
    const text = String(detail.text || '').trim();
    if (text) files.push(buildPastedTextFile(text));
    if (files.length === 0) return;
    if (!controller.canAttach) {
      message.error('当前投递方式不支持附件');
      return;
    }
    void controller.addAttachments(files);
  }, [controller]);
  useEffect(() => {
    if (!props.acceptsReferences) return undefined;
    // 窗口打开前排队的引用在挂载时一次收下；之后到达的引用由事件直接投递。
    takePendingChatReferences().forEach(acceptReference);
    const onReference = (event: Event): void => {
      takePendingChatReferences();
      acceptReference((event as CustomEvent<ChatReferenceDetail>).detail);
    };
    window.addEventListener(CHAT_MINI_WINDOW_REFERENCE_EVENT, onReference);
    return () => window.removeEventListener(CHAT_MINI_WINDOW_REFERENCE_EVENT, onReference);
  }, [acceptReference, props.acceptsReferences]);
  return (
    <div className={styles.composerStack}>
      {props.workspaceMode === 'chat' ? (
        <ChatSessionBar store={props.store} actions={props.actions} onCompact={compactContext} />
      ) : null}
      <section className={styles.composer} data-turn-active={controller.policy.turnActive ? 'true' : undefined} aria-label="消息输入"
      onDragOver={(event) => { if (controller.canAttach) event.preventDefault(); }}
      onDrop={(event) => {
        event.preventDefault();
        if (controller.canAttach) void controller.addAttachments(Array.from(event.dataTransfer.files));
      }}>
      {controller.slashMatches.length > 0 ? (
        <div className={styles.slashSuggestions} role="listbox" aria-label="斜杠指令建议">
          {controller.slashMatches.map((command) => (
            <button key={command} type="button" onClick={() => controller.setInput(`/${command} `)}>
              /{command}
            </button>
          ))}
        </div>
      ) : null}
      <ComposerAttachmentPreview
        attachments={controller.attachments}
        onRemove={controller.removeAttachment}
        onRetry={(key) => { void controller.retryAttachment(key); }}
      />
      <FileReferencePopover
        candidates={fileRefs.candidates}
        loading={fileRefs.loading}
        fetchError={fileRefs.fetchError}
        hasProject={Boolean(props.projectPath)}
        selectedIndex={fileRefs.selectedIndex}
        onSelect={fileRefs.apply}
        onHoverIndex={fileRefs.setSelectedIndex}
        visible={fileRefs.open}
      />
      {controller.restoreDraft && !controller.busy ? (
        <Button type="link" size="small" onClick={controller.restoreDraft}
          title="旧草稿没有记录设备地址，请确认当前设备后再恢复。仅填入输入框，不会发送。">
          恢复旧版远程草稿
        </Button>
      ) : null}
      <Input.TextArea
        ref={(instance) => { textareaRef.current = instance?.resizableTextArea?.textArea || null; }}
        value={controller.input}
        autoSize={{ minRows: 2, maxRows: 8 }}
        placeholder={controller.policy.turnActive ? '插话，或加入本轮后的队列…'
          : props.workspaceMode === 'chat' ? '输入消息…' : '输入指令或问题…'}
        onChange={(event) => controller.setInput(event.target.value)}
        onKeyDown={(event) => { if (!fileRefs.handleKeyDown(event)) controller.handleKeyDown(event); }}
        onPaste={handlePaste}
      />
      <input
        ref={fileInputRef}
        type="file"
        accept={CHAT_ATTACHMENT_ACCEPT}
        multiple
        hidden
        onChange={(event) => {
          void controller.addAttachments(Array.from(event.target.files || []));
          event.target.value = '';
        }}
      />
        <ComposerToolbar
          props={props}
          controller={controller}
          onSelectImages={selectImages}
        />
      </section>
    </div>
  );
}

function ChatSessionBar({
  store,
  actions,
  onCompact,
}: {
  readonly store: SessionProjectionStore;
  readonly actions: SessionRuntimeActions;
  readonly onCompact: () => void;
}) {
  const autoCompactPercent = useSessionSelector(
    store,
    (projection) => Number(projection.policy.autoCompactPercent) || 80,
  );
  return (
    <div className={styles.chatSessionBar} aria-label="会话状态">
      <div className={styles.chatSessionSummary}>
        <SessionMetrics store={store} actions={actions} onCompact={onCompact} />
      </div>
      <div className={styles.chatSessionPolicyGroup}>
        <span className={styles.chatSessionPolicyText} title={`上下文达到 ${autoCompactPercent}% 时自动压缩`}>
          自动压缩 {autoCompactPercent}%
        </span>
        <ChatSessionSettings store={store} actions={actions} />
      </div>
    </div>
  );
}
