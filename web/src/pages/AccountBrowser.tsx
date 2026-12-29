import { useMemo } from 'react';
import { useNavigate, useSearchParams } from 'react-router-dom';
import BrowserView from '@/features/account-browser/BrowserView';
import { useBrowserFloat } from '@/features/browser-float/browser-float-context';

const authStoragePrefix = 'aih:account-browser:oauth:';

export default function AccountBrowserPage() {
  const [params] = useSearchParams();
  const navigate = useNavigate();
  const browserFloat = useBrowserFloat();
  const provider = String(params.get('provider') || '').trim();
  const accountRef = String(params.get('accountRef') || '').trim();
  const authJob = String(params.get('authJob') || '').trim();
  const instance = String(params.get('instance') || '').trim();
  const requestedScope = String(params.get('scope') || '').trim();
  const initialUrl = useMemo(() => {
    if (!authJob || typeof window === 'undefined') return undefined;
    const key = `${authStoragePrefix}${authJob}`;
    const url = String(window.sessionStorage.getItem(key) || '').trim();
    return url || undefined;
  }, [authJob]);
  const browserScope = provider && accountRef
    ? { scope: 'account' as const, provider, accountRef }
    : requestedScope === 'job' && authJob
      ? { scope: 'job' as const, authJob }
      : instance
        ? { scope: 'task' as const, instance }
        : undefined;

  const openDetachedWindow = () => {
    const query = new URLSearchParams({ auto: '1' });
    if (browserScope?.scope) query.set('scope', browserScope.scope);
    if (provider) query.set('provider', provider);
    if (accountRef) query.set('accountRef', accountRef);
    if (authJob) query.set('authJob', authJob);
    if (instance) query.set('instance', instance);
    if (initialUrl) query.set('url', initialUrl);
    const popup = window.open(
      `/ui/browser-window?${query.toString()}`,
      'aih-browser-window',
      'popup=yes,width=1100,height=800',
    );
    // Leaving this page unmounts the in-page surface and releases the server slot.
    if (popup) navigate('/dashboard');
  };

  const openFloat = browserFloat
    ? () => {
        browserFloat.open({ ...(browserScope || { scope: 'task' }), ...(initialUrl ? { initialUrl } : {}) });
        navigate('/dashboard');
      }
    : undefined;

  return (
    <div className="unified-page-standalone">
      <BrowserView
        scope={browserScope}
        initialUrl={initialUrl}
        onOpenFloat={openFloat}
        onDetachWindow={openDetachedWindow}
        onOpenSessions={() => navigate('/browser-sessions')}
      />
    </div>
  );
}
