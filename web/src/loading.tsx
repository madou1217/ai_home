import HudSkeleton from '@/components/ui/HudSkeleton';

export default function RouteLoading() {
  return (
    <div className="hud-route-loading" data-route-loading="true" aria-hidden="true">
      <span className="hud-route-loading-bar" />
      <HudSkeleton variant="route" />
    </div>
  );
}
