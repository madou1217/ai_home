import type { ComponentType, ReactNode, RefObject } from 'react';

export interface MarkdownFrameProps {
  workspace: ReactNode;
  surfaces: ReactNode;
  library: ReactNode;
  children: ReactNode;
  railOpen: boolean;
  compact: boolean;
  closeDrawer: () => void;
  drawerClose: RefObject<HTMLButtonElement>;
  sidebarToggle: ReactNode;
}
export interface MarkdownLayout {
  Frame: ComponentType<MarkdownFrameProps>;
  appearance: 'app' | 'hud';
  className?: string;
}
