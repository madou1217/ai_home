import { useEffect } from 'react';
import { useLocation } from '@umijs/max';
import RequirementsBoard from '@/features/requirements/RequirementsBoard';
import { buildServerScopedAppHref } from '@/services/app-navigation';
import { listControlPlaneProfiles } from '@/services/control-plane-profiles';
import { isSameServerOrigin } from '@/services/webui-auth-transport';

// A native window authenticates to its loopback server. The browser may have
// a different default profile, and even the local profile ID is configurable.
export default function Requirements() {
  const location = useLocation();
  const query = new URLSearchParams(location.search);
  const fromDesktop = query.get('markdownHost') === 'local' && Boolean(query.get('requirement'));
  let localHref = '';
  if (fromDesktop && typeof window !== 'undefined') {
    const local = listControlPlaneProfiles().find(profile => isSameServerOrigin(profile.endpoint, window.location.origin));
    if (local) {
      query.delete('markdownHost');
      localHref = buildServerScopedAppHref('/projects/requirements', local.id, query.toString());
    }
  }
  useEffect(() => {
    if (localHref) window.location.replace(localHref);
  }, [localHref]);
  if (fromDesktop) return <p role="status">{localHref ? '正在打开本机需求…' : '请在 Server 配置中添加当前本机服务，再从 Markdown 打开这条需求。'}</p>;
  return <RequirementsBoard />;
}
