import coverArchitecture from '@/assets/studio/studio-cover-architecture.webp';
import coverResearch from '@/assets/studio/studio-cover-research.webp';
import coverWorkflow from '@/assets/studio/studio-cover-workflow.webp';
import coverAnalytics from '@/assets/studio/studio-cover-analytics.webp';
import dashboardCommandCore from '@/assets/studio/dashboard-command-core.webp';

export type PageReticleKind = 'network' | 'prism' | 'orbit' | 'aperture' | 'gyro';
export type PageBannerAccent = 'cyan' | 'violet' | 'emerald' | 'indigo';

export interface PageScaffoldVisual {
  cover: string;
  reticle: PageReticleKind;
  accent: PageBannerAccent;
}

const DEFAULT_VISUAL: PageScaffoldVisual = {
  cover: dashboardCommandCore,
  reticle: 'gyro',
  accent: 'cyan',
};

export function resolvePageScaffoldVisual(code?: string): PageScaffoldVisual {
  const key = String(code || '').trim().toUpperCase();
  switch (key) {
    case 'ACCOUNTS':
    case 'QUOTA':
      return { cover: coverArchitecture, reticle: 'network', accent: 'cyan' };
    case 'MODELS':
    case 'USAGE':
      return { cover: coverAnalytics, reticle: 'prism', accent: 'indigo' };
    case 'WINDOWS':
    case 'REQUIRE':
    case 'SCHEDULE':
      return { cover: coverWorkflow, reticle: 'orbit', accent: 'emerald' };
    case 'IMAGE':
    case 'TRANSLATE':
    case 'LUMEN':
    case 'STUDIO':
    case 'MD':
      return { cover: coverResearch, reticle: 'aperture', accent: 'violet' };
    case 'DASHBOARD':
      return { cover: coverAnalytics, reticle: 'orbit', accent: 'cyan' };
    default:
      return DEFAULT_VISUAL;
  }
}
