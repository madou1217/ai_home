import {
  buildServerScopedHref,
  getExplicitServerProfileId
} from './server-selection-scope';

const BROWSER_APP_BASE_PATH = '/ui';

export function resolveAppRoutePathname(pathname: string) {
  const raw = String(pathname || '').trim().split(/[?#]/u, 1)[0];
  const normalized = `${raw.startsWith('/') ? '' : '/'}${raw}`.replace(/\/+$/u, '') || '/';
  if (normalized === BROWSER_APP_BASE_PATH) return '/';
  if (normalized.startsWith(`${BROWSER_APP_BASE_PATH}/`)) {
    return normalized.slice(BROWSER_APP_BASE_PATH.length) || '/';
  }
  return normalized;
}

export function scopedRoute(route: string) {
  const id = getExplicitServerProfileId();
  return id ? buildServerScopedHref(route, id) : route;
}

export function accountReturnRoute(provider?: string | null, accountRef?: string) {
  const query = provider && accountRef ? `?${new URLSearchParams({ provider, accountRef })}` : '';
  return scopedRoute(`/accounts${query}`);
}

export function buildAppHref(pathname: string, search = '') {
  const path = pathname.startsWith('/') ? pathname : `/${pathname}`;
  const [route, ...fragment] = path.split('#');
  const suffix = fragment.length ? `#${fragment.join('#')}` : '';
  const extra = search.replace(/^\?/, '');
  const query = extra ? (route.includes('?') ? '&' : '?') + extra : '';
  return scopedRoute(`${BROWSER_APP_BASE_PATH}${route}${query}${suffix}`);
}

export function buildServerScopedAppHref(pathname: string, profileId: string, search = '') {
  return buildServerScopedHref(buildAppHref(pathname, search), profileId);
}
