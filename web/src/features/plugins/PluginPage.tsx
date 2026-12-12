import { useSyncExternalStore } from 'react';
import PluginWorkspace from './PluginWorkspace';
import { resolveActiveTransportTarget, subscribeTransportTargetChange } from '@/services/webui-auth-transport';

function activeScope() { return resolveActiveTransportTarget().scopeKey; }

export default function PluginPage() {
  const scope = useSyncExternalStore(subscribeTransportTargetChange, activeScope, activeScope);
  return <PluginWorkspace key={scope} target={resolveActiveTransportTarget()} />;
}
