import { CloseOutlined } from '@ant-design/icons';
import { Tooltip } from 'antd';
import type { ServerRouteView } from '@/services/server-route-presentation';
import '@/components/settings/ControlPlaneServerList.css';

const ROUTE_HEALTH_LED: Record<string, string> = {
  green: 'hud-led--ok',
  orange: 'hud-led--warn',
  red: 'hud-led--err'
};

export default function ServerRouteChip({
  route,
  showHealth = false,
  onRemove
}: {
  route: ServerRouteView;
  showHealth?: boolean;
  /** 传入后渲染移除按钮：保存 profile 时通道只合并不删除，离线兜底地址需要显式清理。 */
  onRemove?: (route: ServerRouteView) => void;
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
      {onRemove ? (
        <Tooltip title="移除这条通道">
          <button
            type="button"
            className="cp-route-remove"
            aria-label={`移除通道 ${route.channelLabel || route.endpointLabel}`}
            onClick={(event) => {
              event.stopPropagation();
              onRemove(route);
            }}
          >
            <CloseOutlined />
          </button>
        </Tooltip>
      ) : null}
    </span>
  );
}
