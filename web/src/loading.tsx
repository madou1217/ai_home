import HudPageTransitionVeil from '@/components/hud/HudRouteTransition';

export default function RouteLoading() {
  const pathname = typeof window !== 'undefined' ? window.location.pathname : undefined;
  return <HudPageTransitionVeil mode="chunk" pathname={pathname} />;
}
