// antd 的颜色型主题 token（深浅两套）。
// 结构型 token（圆角、字体、控件高度）与主题无关，留在 config.ts 的构建期配置里；
// 这里只放会随主题翻转的颜色，取值与 design-tokens.css 的语义层一一对应（Cyber HUD，见 web/DESIGN.md）：
//   - DARK  = Cyber HUD：Void Black 画布、Electric Cyan 强调、Matrix Green / Amber / Rose 状态
//   - LIGHT = 日光 HUD：同一套几何，冷灰画布 + 深青强调
// 主按钮的「半透明青底 → 悬停实底」外观由 App.css 负责，这里只给出实底取值。

import type { ThemeMode } from '@/services/theme-mode';

export interface AntdColorTheme {
  token: Record<string, string>;
  components: Record<string, Record<string, string>>;
}

const LIGHT: AntdColorTheme = {
  token: {
    colorPrimary: '#0284c7',
    colorInfo: '#0284c7',
    colorLink: '#0284c7',
    colorSuccess: '#059669',
    colorWarning: '#d97706',
    colorError: '#e11d48',
    colorText: '#1e293b',
    colorTextHeading: '#0f172a',
    colorTextSecondary: '#334155',
    colorTextTertiary: '#475569',
    colorTextQuaternary: '#64748b',
    colorBorder: '#cbd5e1',
    colorBorderSecondary: '#e2e8f0',
    colorSplit: 'rgba(15, 23, 42, 0.08)',
    colorFillSecondary: 'rgba(2, 132, 199, 0.07)',
    colorFillTertiary: 'rgba(2, 132, 199, 0.04)',
    colorFillQuaternary: 'rgba(2, 132, 199, 0.025)',
    colorBgContainer: '#ffffff',
    colorBgElevated: '#f8fafc',
    colorBgLayout: '#f1f5f9',
    colorBgMask: 'rgba(9, 15, 29, 0.44)',
    controlOutline: 'rgba(2, 132, 199, 0.20)',
    controlItemBgActive: 'rgba(2, 132, 199, 0.09)',
    controlItemBgHover: 'rgba(2, 132, 199, 0.05)',
  },
  components: {
    Button: {
      colorPrimary: '#0284c7',
      colorPrimaryHover: '#0ea5e9',
      colorPrimaryActive: '#0369a1',
      primaryColor: '#ffffff',
      defaultBorderColor: '#cbd5e1',
      defaultHoverBorderColor: '#0284c7',
      defaultHoverColor: '#0284c7',
      defaultHoverBg: '#f8fafc',
    },
    Table: {
      headerBg: '#f1f5f9',
      headerColor: '#475569',
      rowHoverBg: 'rgba(2, 132, 199, 0.04)',
      borderColor: '#e2e8f0',
    },
    Card: {
      colorBgContainer: '#ffffff',
      colorBorderSecondary: '#e2e8f0',
    },
    Modal: {
      contentBg: '#ffffff',
    },
    Drawer: {
      colorBgElevated: '#ffffff',
    },
    Segmented: {
      trackBg: '#e8eef5',
      itemSelectedBg: '#ffffff',
      itemColor: '#475569',
      itemSelectedColor: '#0369a1',
    },
    Tabs: {
      itemColor: '#475569',
      itemSelectedColor: '#0369a1',
      itemHoverColor: '#0284c7',
      inkBarColor: '#0284c7',
    },
    Menu: {
      itemBg: 'transparent',
      itemColor: '#334155',
      itemHoverColor: '#0284c7',
      itemHoverBg: 'rgba(2, 132, 199, 0.06)',
      itemSelectedBg: 'rgba(2, 132, 199, 0.10)',
      itemSelectedColor: '#0369a1',
      subMenuItemBg: 'transparent',
    },
  },
};

const DARK: AntdColorTheme = {
  token: {
    colorPrimary: '#22d3ee',
    colorInfo: '#22d3ee',
    colorLink: '#22d3ee',
    colorSuccess: '#10b981',
    colorWarning: '#f59e0b',
    colorError: '#f43f5e',
    colorText: '#dce7f3',
    colorTextHeading: '#f4f8fc',
    colorTextSecondary: '#a3b8cc',
    colorTextTertiary: '#7d96ae',
    colorTextQuaternary: '#5b738b',
    colorBorder: 'rgba(148, 184, 218, 0.16)',
    colorBorderSecondary: 'rgba(148, 184, 218, 0.10)',
    colorSplit: 'rgba(148, 184, 218, 0.08)',
    colorFillSecondary: 'rgba(34, 211, 238, 0.08)',
    colorFillTertiary: 'rgba(34, 211, 238, 0.05)',
    colorFillQuaternary: 'rgba(34, 211, 238, 0.03)',
    colorBgContainer: '#0b111c',
    colorBgElevated: '#111927',
    colorBgLayout: '#060911',
    colorBgMask: 'rgba(2, 5, 11, 0.76)',
    controlOutline: 'rgba(34, 211, 238, 0.24)',
    controlItemBgActive: 'rgba(34, 211, 238, 0.11)',
    controlItemBgHover: 'rgba(34, 211, 238, 0.05)',
  },
  components: {
    Button: {
      colorPrimary: '#22d3ee',
      colorPrimaryHover: '#67e8f9',
      colorPrimaryActive: '#0891b2',
      primaryColor: '#04101a',
      defaultBorderColor: 'rgba(148, 184, 218, 0.18)',
      defaultHoverBorderColor: '#22d3ee',
      defaultHoverColor: '#22d3ee',
      defaultHoverBg: '#111927',
    },
    Table: {
      headerBg: '#0d1524',
      headerColor: '#7d96ae',
      rowHoverBg: 'rgba(34, 211, 238, 0.045)',
      borderColor: 'rgba(148, 184, 218, 0.10)',
    },
    Card: {
      colorBgContainer: '#0b111c',
      colorBorderSecondary: 'rgba(148, 184, 218, 0.13)',
    },
    Modal: {
      contentBg: '#0e1624',
    },
    Drawer: {
      colorBgElevated: '#0d1523',
    },
    Segmented: {
      trackBg: '#09101d',
      itemSelectedBg: 'rgba(34, 211, 238, 0.14)',
      itemColor: '#7d96ae',
      itemSelectedColor: '#22d3ee',
    },
    Tabs: {
      itemColor: '#7d96ae',
      itemSelectedColor: '#22d3ee',
      itemHoverColor: '#dce7f3',
      inkBarColor: '#22d3ee',
    },
    Menu: {
      itemBg: 'transparent',
      itemColor: '#8ea6bd',
      itemHoverColor: '#f4f8fc',
      itemHoverBg: 'rgba(34, 211, 238, 0.055)',
      itemSelectedBg: 'rgba(34, 211, 238, 0.11)',
      itemSelectedColor: '#22d3ee',
      subMenuItemBg: 'transparent',
    },
  },
};

/** 两套主题的键集必须一致，否则切换到另一主题时会残留上一主题的取值。 */
export function buildAntdColorTheme(mode: ThemeMode): AntdColorTheme {
  return mode === 'dark' ? DARK : LIGHT;
}

export const ANTD_COLOR_THEMES = { light: LIGHT, dark: DARK };
