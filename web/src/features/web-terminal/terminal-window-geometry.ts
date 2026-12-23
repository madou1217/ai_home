import type { FloatingRect } from '@/features/floating-window/geometry';
import { moveFloatingWindow } from '@/features/floating-window/geometry';

export type TerminalWindowRect = FloatingRect;

/** Terminal geometry is the shared floating-surface geometry. */
export const moveTerminalWindow = moveFloatingWindow;
