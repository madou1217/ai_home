import type {
  ControlPlaneProfile,
  ServerRoute,
  ServerRouteHealth,
  ServerRouteKind
} from '@/types';
import { mergeServerRoutes, scoreServerRoute } from './server-routes/server-route-service';
import { classifyDirectServerEndpoint } from './server-routes/server-route-normalizer';

const ROUTE_HEALTH_VIEW: Record<ServerRouteHealth, { color: string; label: string }> = {
  healthy: { color: 'green', label: '正常' },
  degraded: { color: 'orange', label: '不稳定' },
  offline: { color: 'red', label: '离线' },
  unknown: { color: 'default', label: '未检测' }
};

export interface ServerRouteView {
  id: string;
  profileId: string;
  channelLabel: string;
  endpoint: string;
  endpointLabel: string;
  primary: boolean;
  roleLabel: 'Server 地址' | '可用路径';
  kindLabel: string;
  healthLabel: string;
  healthColor: string;
  rttLabel: string;
}

export interface ServerRouteRow {
  stableServerId: string;
  logicalName: string;
  /** 代表通道（优先当前生效 / 就绪 / 有 Key / 最近更新）。 */
  profile: ControlPlaneProfile;
  /** 这台逻辑 Server 的所有通道（同一 stableServerId 的 profile）。 */
  profiles: ControlPlaneProfile[];
  profileIds: string[];
  authorizationPending: boolean;
  authorizationLabel: '已授权' | '已发现，待授权';
  routes: ServerRouteView[];
}

function routeKindLabel(
  kind: ServerRouteKind,
  endpoint: string,
  viaServerId: string,
  serverNames: Map<string, string>
) {
  if (kind === 'direct') {
    const scope = classifyDirectServerEndpoint(endpoint);
    if (scope === 'loopback') return '本机直连';
    if (scope === 'lan') return '局域网直连';
    return '直接连接';
  }
  const serverName = serverNames.get(viaServerId) || '';
  return serverName ? `经 ${serverName} 中转` : '经 Server 中转';
}

function routeRttLabel(rttMs: number) {
  return rttMs > 0 ? `${Math.round(rttMs)} ms` : '未测速';
}

function routeEndpointLabel(route: ServerRoute) {
  if (route.kind !== 'relay-via-server') return route.endpoint;
  try {
    return new URL(route.endpoint).origin;
  } catch (_error) {
    return '经已配置 Server';
  }
}

function stripChannelSuffix(name: string): string {
  const trimmed = String(name || '').trim();
  if (!trimmed) return '';
  const stripped = trimmed.replace(/\s*[（(][^（）()]*[）)]\s*$/u, '').trim();
  return stripped || trimmed;
}

function channelSuffix(name: string): string {
  const match = String(name || '').trim().match(/[（(]([^（）()]*)[）)]\s*$/u);
  return match ? match[1].trim() : '';
}

function endpointHostLabel(endpoint: string): string {
  try {
    const parsed = new URL(endpoint);
    return parsed.host || endpoint;
  } catch (_error) {
    return endpoint;
  }
}

function hasConfiguredKey(profile: ControlPlaneProfile): boolean {
  return Boolean(profile.managementKey || profile.managementKeyConfigured);
}

function profileHealth(profile: ControlPlaneProfile): ServerRouteHealth {
  if (profile.state === 'ready' && hasConfiguredKey(profile)) return 'healthy';
  if (profile.state === 'degraded' || Boolean(profile.lastError)) return 'degraded';
  return 'offline';
}

function selectRepresentativeProfile(
  profiles: ControlPlaneProfile[],
  activeProfileId: string
): ControlPlaneProfile {
  const active = activeProfileId
    ? profiles.find((profile) => profile.id === activeProfileId)
    : null;
  if (active) return active;
  const ready = profiles.filter((profile) => profileHealth(profile) === 'healthy');
  const configured = profiles.filter(hasConfiguredKey);
  const pool = ready.length > 0 ? ready : configured.length > 0 ? configured : profiles;
  return [...pool].sort((left, right) => (
    right.updatedAt - left.updatedAt || left.name.localeCompare(right.name)
  ))[0] || profiles[0];
}

function deriveLogicalName(
  profiles: ControlPlaneProfile[],
  preferred: ControlPlaneProfile
): string {
  const preferredBase = stripChannelSuffix(preferred.name || preferred.endpoint)
    || preferred.name || preferred.endpoint;
  const counts = new Map<string, number>();
  profiles.forEach((profile) => {
    const base = stripChannelSuffix(profile.name || profile.endpoint);
    if (base) counts.set(base, (counts.get(base) || 0) + 1);
  });
  let best = preferredBase;
  let bestCount = counts.get(preferredBase) || 0;
  counts.forEach((count, base) => {
    if (count > bestCount || (count === bestCount && base.length < best.length)) {
      best = base;
      bestCount = count;
    }
  });
  return best || preferred.name || preferred.endpoint;
}

function deriveChannelLabel(profile: ControlPlaneProfile, logicalName: string): string {
  const name = String(profile.name || '').trim();
  const suffix = channelSuffix(name);
  if (suffix) return suffix;
  if (name && name !== logicalName) return name;
  return endpointHostLabel(profile.endpoint);
}

function toRouteViews(
  routes: ServerRoute[],
  primaryRouteId: string,
  serverNames: Map<string, string>,
  ownerForRoute: (route: ServerRoute) => ControlPlaneProfile | null,
  logicalName: string
): ServerRouteView[] {
  return [...routes]
    .sort((left, right) => {
      const primaryDelta = Number(right.id === primaryRouteId) - Number(left.id === primaryRouteId);
      return primaryDelta || scoreServerRoute(right) - scoreServerRoute(left) || left.id.localeCompare(right.id);
    })
    .map((route) => {
      const primary = route.id === primaryRouteId;
      const health = ROUTE_HEALTH_VIEW[route.health];
      const owner = ownerForRoute(route);
      const kindLabel = routeKindLabel(route.kind, route.endpoint, route.viaServerId, serverNames);
      return {
        id: route.id,
        profileId: owner?.id || '',
        channelLabel: owner ? deriveChannelLabel(owner, logicalName) : kindLabel,
        endpoint: route.endpoint,
        endpointLabel: routeEndpointLabel(route),
        primary,
        roleLabel: primary ? 'Server 地址' : '可用路径',
        kindLabel,
        healthLabel: health.label,
        healthColor: health.color,
        rttLabel: routeRttLabel(route.rttMs)
      };
    });
}

export function buildServerRouteRows(
  profiles: ControlPlaneProfile[],
  activeProfileId = ''
): ServerRouteRow[] {
  const serverNames = new Map(
    profiles.map((profile) => [profile.stableServerId, profile.name || profile.stableServerId])
  );
  const grouped = new Map<string, ControlPlaneProfile[]>();
  profiles.forEach((profile) => {
    const stableServerId = String(profile.stableServerId || profile.id).trim();
    if (!stableServerId) return;
    const existing = grouped.get(stableServerId);
    if (existing) existing.push(profile);
    else grouped.set(stableServerId, [profile]);
  });

  return Array.from(grouped.entries())
    .map(([stableServerId, members]) => {
      const representative = selectRepresentativeProfile(members, activeProfileId);
      const logicalName = deriveLogicalName(members, representative);
      const routeOwnerById = new Map<string, ControlPlaneProfile>();
      const routeOwnerByEndpoint = new Map<string, ControlPlaneProfile>();
      const healthByProfileId = new Map<string, ServerRouteHealth>();
      members.forEach((profile) => {
        healthByProfileId.set(profile.id, profileHealth(profile));
        profile.routes.forEach((route) => {
          routeOwnerById.set(route.id, profile);
          routeOwnerByEndpoint.set(route.endpoint, profile);
        });
      });
      const routes = mergeServerRoutes(
        ...members.map((profile) => profile.routes.map((route) => ({
          ...route,
          health: healthByProfileId.get(profile.id) || route.health
        })))
      );
      const primaryEndpoint = representative.endpoint;
      const activeRoute = routes.find((route) => route.endpoint === primaryEndpoint)
        || routes.find((route) => route.id === representative.activeRouteId)
        || routes[0]
        || null;
      const profile: ControlPlaneProfile = {
        ...representative,
        routes,
        activeRouteId: activeRoute?.id || '',
        endpoint: activeRoute?.endpoint || representative.endpoint
      };
      const hasConfiguredKey = members.some((member) => member.managementKey || member.managementKeyConfigured);
      const authorizationPending = !hasConfiguredKey;
      const authorizationLabel: ServerRouteRow['authorizationLabel'] = authorizationPending
        ? '已发现，待授权'
        : '已授权';
      return {
        stableServerId,
        logicalName,
        profile,
        profiles: members,
        profileIds: members.map((member) => member.id),
        authorizationPending,
        authorizationLabel,
        routes: toRouteViews(
          routes,
          profile.activeRouteId,
          serverNames,
          (route) => routeOwnerById.get(route.id) || routeOwnerByEndpoint.get(route.endpoint) || null,
          logicalName
        )
      };
    })
    .sort((left, right) => (
      left.logicalName.localeCompare(right.logicalName)
        || left.stableServerId.localeCompare(right.stableServerId)
    ));
}
