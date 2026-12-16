import { useLayoutEffect, useMemo, useState } from 'react';
import {
  resolveActiveTransportTarget,
  resolveWebUiManagementKey,
  subscribeTransportTargetChange,
} from '@/services/webui-auth-transport';

// An account list and a session list are valid only for the device and
// credential that requested them. Keep the credential out of cache keys.
export function useChatDevice(enabled = true) {
  const [revision, setRevision] = useState(0);
  const target = resolveActiveTransportTarget();
  const credential = resolveWebUiManagementKey();
  const binding = useMemo(() => ({
    target,
    matches: () => {
      const next = resolveActiveTransportTarget();
      return next.serverId === target.serverId && next.scopeKey === target.scopeKey
        && resolveWebUiManagementKey() === credential;
    },
  }), [target.serverId, target.scopeKey, credential, revision, enabled]);
  useLayoutEffect(() => {
    if (!enabled) return;
    const changed = () => {
      if (!binding.matches()) setRevision((value) => value + 1);
    };
    const unsubscribe = subscribeTransportTargetChange(changed);
    changed();
    return unsubscribe;
  }, [binding, enabled]);
  return binding;
}
