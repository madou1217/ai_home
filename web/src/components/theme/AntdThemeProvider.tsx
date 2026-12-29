import { ConfigProvider, theme as antdTheme } from 'antd';
import type { ThemeConfig } from 'antd';
import { useEffect, useMemo, type ReactNode } from 'react';
import { useThemeMode } from '@/hooks/use-theme-mode';
import { buildAntdColorTheme } from '@/theme/antd-theme';

// antd 默认在两个汉字的按钮中插入空格（「授 权」「重 置」），控制台里读起来像错字。
const BUTTON_CONFIG = { autoInsertSpace: false } as const;

/**
 * 让 antd 自身的 token 体系跟随 data-theme。
 *
 * 没有这一层时，antd 只有构建期配置的那一套浅色 token：CSS 覆写只能改到我们
 * 显式选中的少数选择器，按钮描边、次级文字、下拉项、Tooltip 等仍是浅色，
 * 深色模式下表现为深底上的深字。darkAlgorithm 让这些内部 token 一次性翻转，
 * CSS 层因此只需负责材质（圆角、玻璃材质、光效），不再负责配色。
 *
 * 静态方法（Modal.confirm / message / notification）渲染在 React 树之外，
 * 通过 ConfigProvider.config 的 holderRender 注入同一套主题，保证所有确认框与提示
 * 都是 HUD 外观，而不是 antd 默认浅色（也不回退到浏览器原生 alert/confirm）。
 */
export default function AntdThemeProvider({ children }: { children: ReactNode }) {
  const mode = useThemeMode();
  const themeConfig = useMemo<ThemeConfig>(() => {
    const colors = buildAntdColorTheme(mode);
    return {
      algorithm: mode === 'dark' ? antdTheme.darkAlgorithm : antdTheme.defaultAlgorithm,
      token: {
        ...colors.token,
        controlHeight: 32,
        controlHeightSM: 32,
        borderRadius: 10,
        borderRadiusLG: 12,
        borderRadiusSM: 8,
        borderRadiusXS: 8,
      } as ThemeConfig['token'],
      components: {
        ...colors.components,
        Table: { ...colors.components.Table, borderRadius: 12 },
        Card: { ...colors.components.Card, borderRadiusLG: 12 },
        Modal: { ...colors.components.Modal, borderRadiusLG: 12 },
        // 表单控件全局统一：32px 高、10px 圆角（small 与 default 一致），内文 13px
        Button: { ...(colors.components.Button || {}), borderRadius: 10, borderRadiusSM: 10, controlHeight: 32, controlHeightSM: 32, contentFontSize: 13, contentFontSizeSM: 13 },
        Input: { borderRadius: 10, borderRadiusSM: 10, controlHeight: 32, controlHeightSM: 32, inputFontSize: 13, inputFontSizeSM: 13 },
        Select: { borderRadius: 10, borderRadiusSM: 10, controlHeight: 32, controlHeightSM: 32, optionHeight: 32, optionFontSize: 13 },
        InputNumber: { borderRadius: 10, borderRadiusSM: 10, controlHeight: 32, controlHeightSM: 32, fontSize: 13, inputFontSizeSM: 13 },
        DatePicker: { borderRadius: 10, borderRadiusSM: 10, controlHeight: 32, controlHeightSM: 32 },
        Segmented: { trackPadding: 2, borderRadius: 10 },
        // 全局统一 Switch 轨道/手柄尺寸（size=small 与默认完全一致），内部文字 margin 由 AntD 公式派生
        Switch: {
          trackHeight: 24,
          trackHeightSM: 24,
          handleSize: 20,
          handleSizeSM: 20,
          trackMinWidth: 46,
          trackMinWidthSM: 46,
          trackPadding: 2,
          innerMinMargin: 8,
          innerMaxMargin: 26,
          innerMinMarginSM: 8,
          innerMaxMarginSM: 26,
        },
      } as ThemeConfig['components'],
    };
  }, [mode]);

  useEffect(() => {
    ConfigProvider.config({
      holderRender: (holderChildren) => (
        <ConfigProvider theme={themeConfig} button={BUTTON_CONFIG}>
          {holderChildren}
        </ConfigProvider>
      ),
    });
  }, [themeConfig]);

  return (
    <ConfigProvider button={BUTTON_CONFIG} theme={themeConfig}>
      {children}
    </ConfigProvider>
  );
}
