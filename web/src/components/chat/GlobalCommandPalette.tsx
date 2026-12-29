import { scopedRoute } from '@/services/app-navigation';
import { memo, useEffect, useLayoutEffect, useState, useMemo, useRef } from 'react';
import { applyThemeModeAnimated } from '@/services/theme-transition';
import { history } from '@umijs/max';
import { useCollapsePresence } from '@/hooks/use-collapse-presence';
import { useFlipReorder } from '@/hooks/use-flip-reorder';import {
  SearchOutlined,
  MessageOutlined,
  AppstoreOutlined,
  LineChartOutlined,
  ControlOutlined,
  SettingOutlined,
  ClearOutlined,
  BgColorsOutlined,
} from '@ant-design/icons';
import styles from './chat-overlays.module.css';

interface Props {
  open: boolean;
  onClose: () => void;
  onSelectModel?: (model: string) => void;
  onClearContext?: () => void;
}

interface CommandItem {
  id: string;
  title: string;
  category: '导航' | '快捷操作' | '模型切换';
  icon: any;
  action: () => void;
  shortcut?: string;
}

const PALETTE_EXIT_MS = 160;

export const GlobalCommandPalette = memo(function GlobalCommandPalette({
  open,
  onClose,
  onClearContext,
}: Props) {
  const [search, setSearch] = useState('');
  const [selectedIndex, setSelectedIndex] = useState(0);
  const inputRef = useRef<HTMLInputElement>(null);

  useEffect(() => {
    if (open) {
      setSearch('');
      setSelectedIndex(0);
      setTimeout(() => inputRef.current?.focus(), 50);
    }
  }, [open]);

  const commands: CommandItem[] = useMemo(() => [
    {
      id: 'nav-chat',
      title: '前往 AI 会话 (Chat)',
      category: '导航',
      icon: <MessageOutlined />,
      action: () => { history.push(scopedRoute('/chat')); onClose(); },
    },
    {
      id: 'nav-accounts',
      title: '前往 账号管理 (Accounts)',
      category: '导航',
      icon: <AppstoreOutlined />,
      action: () => { history.push(scopedRoute('/accounts')); onClose(); },
    },
    {
      id: 'nav-models',
      title: '前往 模型目录 (Models)',
      category: '导航',
      icon: <ControlOutlined />,
      action: () => { history.push(scopedRoute('/models')); onClose(); },
    },
    {
      id: 'nav-usage',
      title: '前往 用量监控 (Usage)',
      category: '导航',
      icon: <LineChartOutlined />,
      action: () => { history.push(scopedRoute('/usage')); onClose(); },
    },
    {
      id: 'nav-settings',
      title: '前往 系统设置 (Settings)',
      category: '导航',
      icon: <SettingOutlined />,
      action: () => { history.push(scopedRoute('/settings')); onClose(); },
    },
    {
      id: 'act-theme',
      title: '切换 HUD 主题 (深色 / 日光)',
      category: '快捷操作',
      icon: <BgColorsOutlined />,
      action: () => {
        const isDark = document.documentElement.getAttribute('data-theme') === 'dark';
        applyThemeModeAnimated(isDark ? 'light' : 'dark');
        try {
          import('@/services/cross-tab-session-sync').then((m) =>
            m.crossTabSync.broadcast('THEME_CHANGED', { theme: isDark ? 'light' : 'dark' })
          );
        } catch {}
        onClose();
      },
    },
    {
      id: 'act-clear',
      title: '清空会话上下文 (/clear)',
      category: '快捷操作',
      icon: <ClearOutlined />,
      action: () => {
        if (onClearContext) {
          onClearContext();
        }
        onClose();
      },
    },
  ], [onClearContext, onClose]);

  const filtered = useMemo(() => {
    if (!search.trim()) return commands;
    const q = search.toLowerCase().trim();
    return commands.filter((c) =>
      c.title.toLowerCase().includes(q) || c.category.toLowerCase().includes(q)
    );
  }, [commands, search]);

  // 关闭时先留在 DOM 里播完退场再卸载；过滤结果用 FLIP 重排，避免列表瞬间跳位
  const { present } = useCollapsePresence(open, PALETTE_EXIT_MS);
  const listFlipRef = useFlipReorder<HTMLDivElement>(filtered);

  // 液态高亮滑块：初始落位无位移（不从上飞入），后续选中/悬停切换按弹簧曲线滑行
  const [liquidThumb, setLiquidThumb] = useState<{ x: number; y: number; w: number; h: number; visible: boolean; animate: boolean }>({
    x: 0, y: 0, w: 0, h: 0, visible: false, animate: false,
  });
  const thumbPlacedRef = useRef(false);

  useEffect(() => {
    if (open) thumbPlacedRef.current = false;
  }, [open]);

  useLayoutEffect(() => {
    const list = listFlipRef.current;
    if (!list || !present) return undefined;
    const updateThumb = () => {
      const items = list.querySelectorAll<HTMLElement>('[data-flip-key]');
      const active = items[selectedIndex];
      if (!open || !active) {
        setLiquidThumb((prev) => (prev.visible ? { ...prev, visible: false } : prev));
        return;
      }
      const listRect = list.getBoundingClientRect();
      const itemRect = active.getBoundingClientRect();
      const next = {
        x: itemRect.left - listRect.left + list.scrollLeft,
        y: itemRect.top - listRect.top + list.scrollTop,
        w: itemRect.width,
        h: itemRect.height,
        visible: true,
        animate: thumbPlacedRef.current,
      };
      thumbPlacedRef.current = true;
      setLiquidThumb((prev) => (
        prev.x === next.x && prev.y === next.y && prev.w === next.w && prev.h === next.h && prev.visible === next.visible && prev.animate === next.animate
          ? prev
          : next
      ));
    };
    updateThumb();
    const raf = window.requestAnimationFrame(updateThumb);
    return () => window.cancelAnimationFrame(raf);
  }, [selectedIndex, filtered, listFlipRef, open, present]);

  useEffect(() => {
    const handleKeyDown = (e: KeyboardEvent) => {
      if (!open) return;
      if (e.key === 'Escape') {
        onClose();
      } else if (e.key === 'ArrowDown') {
        e.preventDefault();
        setSelectedIndex((prev) => (prev + 1) % (filtered.length || 1));
      } else if (e.key === 'ArrowUp') {
        e.preventDefault();
        setSelectedIndex((prev) => (prev - 1 + (filtered.length || 1)) % (filtered.length || 1));
      } else if (e.key === 'Enter') {
        e.preventDefault();
        if (filtered[selectedIndex]) {
          filtered[selectedIndex].action();
        }
      }
    };
    window.addEventListener('keydown', handleKeyDown);
    return () => window.removeEventListener('keydown', handleKeyDown);
  }, [filtered, onClose, open, selectedIndex]);

  if (!present) return null;

  return (
    <div
      className={`${styles.commandPaletteOverlay}${open ? '' : ` ${styles.commandPaletteClosing}`}`}
      data-state={open ? 'open' : 'closing'}
      aria-hidden={open ? undefined : true}
      onClick={open ? onClose : undefined}
    >
      <div className={styles.commandPaletteCard} onClick={(e) => e.stopPropagation()}>
        <div className={styles.commandPaletteInputWrapper}>
          <SearchOutlined className={styles.commandPaletteSearchIcon} />
          <input
            ref={inputRef}
            className={styles.commandPaletteInput}
            placeholder="搜索全局页面、执行指令或切换模型..."
            value={search}
            onChange={(e) => {
              setSearch(e.target.value);
              setSelectedIndex(0);
            }}
          />
          <kbd className={styles.commandPaletteKbd}>ESC</kbd>
        </div>

        <div ref={listFlipRef} className={styles.commandPaletteList}>
          <div
            aria-hidden="true"
            className={liquidThumb.animate ? styles.commandPaletteLiquidThumb : `${styles.commandPaletteLiquidThumb} ${styles.commandPaletteLiquidThumbInstant}`}
            style={{
              opacity: liquidThumb.visible && liquidThumb.w > 0 ? 1 : 0,
              width: liquidThumb.w || 0,
              height: liquidThumb.h || 0,
              transform: `translate3d(${liquidThumb.x}px, ${liquidThumb.y}px, 0)`,
            }}
          />
          {filtered.length === 0 ? (
            <div className={styles.commandPaletteEmpty}>无匹配的全局指令</div>
          ) : (
            filtered.map((item, idx) => {
              const isSelected = idx === selectedIndex;
              return (
                <div
                  key={item.id}
                  data-flip-key={item.id}
                  aria-selected={isSelected}
                  className={`${styles.commandPaletteItem} ${isSelected ? styles.commandPaletteItemSelected : ''}`}
                  onMouseEnter={() => setSelectedIndex(idx)}
                  onClick={() => item.action()}
                >
                  <span className={styles.commandPaletteItemIcon}>{item.icon}</span>
                  <span className={styles.commandPaletteItemTitle}>{item.title}</span>
                  <span className={styles.commandPaletteItemCategory}>{item.category}</span>
                  {item.shortcut && <kbd className={styles.commandPaletteItemKbd}>{item.shortcut}</kbd>}
                </div>
              );
            })
          )}
        </div>

        <div className={styles.commandPaletteFooter}>
          <span>↑↓ 导航</span>
          <span>↵ 确认执行</span>
          <span>ESC 退出</span>
        </div>
      </div>
    </div>
  );
});

export default GlobalCommandPalette;
