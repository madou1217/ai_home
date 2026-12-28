import { useCallback } from 'react';
import { useHudPreferences } from '@/components/hud/use-hud-preferences';
import { useThemeMode } from '@/hooks/use-theme-mode';
import { crossTabSync } from '@/services/cross-tab-session-sync';
import { applyThemeModeAnimated } from '@/services/theme-transition';

/**
 * 外观个性化：HUD 显示偏好（CRT / 音效，与 HUD 顶栏开关共用同一份状态）与主题。
 */
export function useAppearanceSettings() {
  const [hudPrefs, setHudPrefs] = useHudPreferences();
  const themeMode = useThemeMode();

  const handleThemeModeChange = useCallback((
    dark: boolean,
    event?: { clientX?: number; clientY?: number; currentTarget?: EventTarget | null },
  ) => {
    const next = dark ? 'dark' : 'light';
    let origin: { x: number; y: number } | undefined;
    if (event && ((event.clientX ?? 0) > 0 || (event.clientY ?? 0) > 0)) {
      origin = { x: event.clientX ?? 0, y: event.clientY ?? 0 };
    } else {
      const target = event?.currentTarget;
      if (target && typeof (target as HTMLElement).getBoundingClientRect === 'function') {
        const rect = (target as HTMLElement).getBoundingClientRect();
        if (rect.width > 0 && rect.height > 0) {
          origin = { x: rect.left + rect.width / 2, y: rect.top + rect.height / 2 };
        }
      }
    }
    applyThemeModeAnimated(next, origin);
    crossTabSync.broadcast('THEME_CHANGED', { theme: next });
  }, []);

  return {
    hudPrefs,
    setHudPrefs,
    themeMode,
    handleThemeModeChange
  };
}
