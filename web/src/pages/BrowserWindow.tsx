import { useEffect, useMemo } from 'react';
import { useSearchParams } from 'react-router-dom';
import BrowserView from '@/features/account-browser/BrowserView';

const authStoragePrefix = 'aih:account-browser:oauth:';

/**
 * Detached browser surface. It is deliberately the same BrowserView as the
 * in-app page so the WebUI and the separate OS window share one implementation.
 * The opener closes its own surface before opening this window, leaving the
 * server's single control slot to this window.
 */
export default function BrowserWindowPage() {
  const [params] = useSearchParams();
  const scopeParam = String(params.get('scope') || '').trim();
  const provider = String(params.get('provider') || '').trim();
  const accountRef = String(params.get('accountRef') || '').trim();
  const authJob = String(params.get('authJob') || '').trim();
  const instance = String(params.get('instance') || '').trim();
  const auto = params.get('auto') === '1';
  const browserScope = provider && accountRef
    ? { scope: 'account' as const, provider, accountRef }
    : scopeParam === 'job' && authJob
      ? { scope: 'job' as const, authJob }
      : instance
        ? { scope: 'task' as const, instance }
        : undefined;
  const initialUrl = useMemo(() => {
    const explicit = String(params.get('url') || '').trim();
    if (explicit) return explicit;
    if (!authJob || typeof window === 'undefined') return undefined;
    return String(window.sessionStorage.getItem(`${authStoragePrefix}${authJob}`) || '').trim() || undefined;
  }, [authJob, params]);

  useEffect(() => {
    const root = document.documentElement;
    root.setAttribute('data-aih-browser-window', '1');
    document.title = '浏览器';
    return () => { root.removeAttribute('data-aih-browser-window'); };
  }, []);

  return (
    <div className="browser-window-page">
      <BrowserView scope={browserScope} initialUrl={initialUrl} autoStart={auto} embedded active />
    </div>
  );
}
