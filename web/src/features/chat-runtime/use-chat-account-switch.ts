import { useLayoutEffect, useRef, useState } from 'react';
import { ChatRuntimeApiError, type SessionRuntimeController } from '@/chat-runtime';
import { chatAccountIdentity } from '@/components/chat/aih-server-account';
import type { ChatAccount, Provider } from '@/types';
import type { CarryDraft } from './composer-draft-store';
import { matchesChatRuntime, resolveChatAccountChange, sameChatTarget, type SessionRuntimeTarget } from './session-surface-policy';

// A change is a user action, never a side effect of resolving a selection.
// Use the controller's bound transport, not the device active after a render.
export function useChatAccountSwitch(
  controller: SessionRuntimeController,
  target: SessionRuntimeTarget,
  onConfirmed: (account: ChatAccount, carryDraft: CarryDraft) => void,
  runtimeId?: string,
) {
  const owner = useRef<{ controller: SessionRuntimeController; locked: boolean }>();
  const [notice, setNotice] = useState('');
  const [pending, setPending] = useState<{ account: ChatAccount; carryDraft: CarryDraft }>();
  const changedElsewhere = !matchesChatRuntime(target, runtimeId);
  useLayoutEffect(() => {
    owner.current = { controller, locked: false };
    setPending(undefined);
    setNotice('');
    return () => { owner.current = undefined; };
  }, [controller]);

  const change = async (account: ChatAccount, carryDraft: CarryDraft) => {
    const current = owner.current;
    if (current?.controller !== controller || current.locked || changedElsewhere || controller.readOnly || target.readOnly) return;
    if (target.projectPath || !target.sessionId) return onConfirmed(account, carryDraft);
    const action = resolveChatAccountChange({
      provider: target.provider as Provider, runtimeSessionId: target.sessionId,
      accountRef: target.executionAccountRef, account,
    });
    if (action === 'ignore') return;
    if (action === 'new-session') return onConfirmed(account, carryDraft);

    current.locked = true;
    setNotice('正在切换运行账号…');
    const next = chatAccountIdentity(account);
    try {
      const session = await controller.retargetChat(target.provider, next);
      if (session.sessionId !== target.sessionId || session.provider !== target.provider || session.projectPath
        || !sameChatTarget(session.executionAccountRef, next)) throw new Error('chat_session_account_mismatch');
      if (owner.current !== current) return;
      window.dispatchEvent(new Event('aih:chat-sessions-changed'));
      onConfirmed(account, carryDraft);
    } catch (error) {
      // A lost response may follow a successful write. Do not resend or allow
      // subsequent turns to use an unconfirmed identity.
      if (owner.current !== current) return;
      const code = error instanceof ChatRuntimeApiError ? error.code : '';
      setPending({ account, carryDraft });
      setNotice(code === 'chat_session_queue_pending' ? '会话还有待发消息，请核对原账号，处理队列后再换号。'
        : code === 'chat_execution_credential_change_conflict' ? '会话正在运行，暂时不能切换账号。'
          : code === 'chat_session_account_mismatch' ? '会话账号已变化，请核对当前绑定。'
            : '未收到切换确认，请核对实际运行账号后再发送。');
    }
  };

  const recheck = async () => {
    const current = owner.current;
    if (!pending || current?.controller !== controller || !current.locked) return;
    setPending(undefined);
    setNotice('正在核对会话…');
    try {
      // Never replay a write with unknown outcome. The bound client performs
      // a fresh exact GET, including the device, provider and workspace checks.
      const session = await controller.readChatBinding(target.provider);
      if (owner.current !== current) return;
      window.dispatchEvent(new Event('aih:chat-sessions-changed'));
      if (sameChatTarget(session.executionAccountRef, chatAccountIdentity(pending.account))) {
        onConfirmed(pending.account, pending.carryDraft);
        return;
      }
      if (sameChatTarget(session.executionAccountRef, target.executionAccountRef)) {
        current.locked = false;
        setNotice('');
        return;
      }
      setNotice('会话已改用其他账号，请从列表重新打开。');
    } catch {
      if (owner.current !== current) return;
      setNotice('核对失败，请稍后再试。');
      setPending(pending);
    }
  };
  return {
    change,
    notice: notice || (changedElsewhere ? '会话已切换账号，请刷新列表并重新打开。' : ''),
    recheck: pending ? recheck : undefined,
  };
}
