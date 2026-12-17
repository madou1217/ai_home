import { lazy, Suspense, useSyncExternalStore } from 'react';
import { useSearchParams } from 'react-router-dom';
import PluginWorkspace from './PluginWorkspace';
import { resolveActiveTransportTarget, subscribeTransportTargetChange } from '@/services/webui-auth-transport';

const MailPanel = lazy(() => import('./mail/MailPanel'));

function activeScope() { return resolveActiveTransportTarget().scopeKey; }

export default function PluginPage() {
  const scope = useSyncExternalStore(subscribeTransportTargetChange, activeScope, activeScope);
  const [params, setParams] = useSearchParams();
  const target = resolveActiveTransportTarget();
  const selectMail = (open: boolean) => {
    const next = new URLSearchParams(params);
    next.delete('panel');
    next.delete('resource');
    if (open) next.set('plugin', 'aih.mail');
    else next.delete('plugin');
    setParams(next, { replace: true });
  };
  if (params.get('plugin') === 'aih.mail') {
    return <Suspense fallback={<span role="status">正在读取邮箱插件…</span>}>
      <MailPanel key={scope} target={target} back={() => selectMail(false)} />
    </Suspense>;
  }
  return <PluginWorkspace key={scope} target={target} openMail={() => selectMail(true)} />;
}
