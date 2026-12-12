import { useCallback, useEffect, useRef, useState, useSyncExternalStore } from 'react';
import { Modal } from 'antd';
import { isPluginTargetCurrent } from '@/services/plugin-control-client';
import { resolveActiveTransportTarget, subscribeTransportTargetChange, type WebUiTransportTarget } from '@/services/webui-auth-transport';

const activeScope = () => resolveActiveTransportTarget().scopeKey;

export function useActiveDeviceScope() {
  return useSyncExternalStore(subscribeTransportTargetChange, activeScope, activeScope);
}

// An operation and its confirmation belong to the device that opened them.
// A late async response must not recreate a dialog after its workspace unmounts.
export function useDeviceOperationScope(boundTarget?: WebUiTransportTarget) {
  const [target] = useState(() => boundTarget || resolveActiveTransportTarget());
  const mounted = useRef(true);
  const dialogs = useRef(new Set<ReturnType<typeof Modal.confirm>>());
  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
      dialogs.current.forEach(dialog => dialog.destroy());
      dialogs.current.clear();
    };
  }, []);
  const isCurrent = useCallback(() => mounted.current && isPluginTargetCurrent(target), [target]);
  const confirm = useCallback((options: Parameters<typeof Modal.confirm>[0]) => {
    if (!isCurrent()) return;
    const dialog = Modal.confirm({
      ...options,
      afterClose: () => {
        dialogs.current.delete(dialog);
        options.afterClose?.();
      }
    });
    dialogs.current.add(dialog);
    return dialog;
  }, [isCurrent]);
  return { target, isCurrent, confirm };
}
