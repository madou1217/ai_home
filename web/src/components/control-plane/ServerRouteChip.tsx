import type { ServerRouteView } from '@/services/server-route-presentation';
import '@/components/settings/ControlPlaneServerList.css';

const ROUTE_HEALTH_LED: Record<string, string> = {
  green: 'hud-led--ok',
  orange: 'hud-led--warn',
  red: 'hud-led--err'
};

export default function ServerRouteChip({
  route,
  showHealth = false
}: {
  route: ServerRouteView;
  showHealth?: boolean;
}) {
  const detail = [route.endpoint, route.healthLabel, route.detail].filter(Boolean).join(' · ');
  return (
    <span
      className={`cp-route-chip cp-route-chip--health-${route.healthColor}${route.primary ? ' cp-route-chip--primary' : ''}`}
      title={detail}
    >
      <span
        className={`cp-route-dot cp-route-dot--${route.healthColor} hud-led ${ROUTE_HEALTH_LED[route.healthColor] || ''}`}
        aria-hidden="true"
      />
      <span className="cp-route-kind">{route.channelLabel || route.kindLabel}</span>
      <span className="cp-route-endpoint">{route.endpointLabel}</span>
      {showHealth ? <span className="cp-route-health">{route.healthLabel}</span> : null}
      <span className="cp-route-rtt">{route.rttLabel}</span>
    </span>
  );
}
