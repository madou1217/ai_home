import { Button as AntButton } from 'antd';
import type { ButtonProps } from 'antd';
import { forwardRef, useCallback, useMemo, useState } from 'react';
import { useDebouncedAction, type DebouncedActionState } from '@/hooks/useDebouncedAction';

type AppButtonVariant = 'primary' | 'secondary' | 'quiet' | 'danger' | 'icon';

export interface AppButtonProps extends ButtonProps {
  appVariant?: AppButtonVariant;
  debounceMs?: number;
  disableDebounce?: boolean;
}

function resolveVariant({
  appVariant,
  danger,
  shape,
  type,
  children
}: Pick<AppButtonProps, 'appVariant' | 'danger' | 'shape' | 'type' | 'children'>): AppButtonVariant {
  if (appVariant) return appVariant;
  if (danger) return 'danger';
  if (shape === 'circle' || !children) return 'icon';
  if (type === 'primary') return 'primary';
  if (type === 'text' || type === 'link') return 'quiet';
  return 'secondary';
}

function joinClassNames(...items: Array<string | undefined | false>) {
  return items.filter(Boolean).join(' ');
}

const IDLE_STATE: DebouncedActionState = { pending: false, cooling: false };

const AppButton = forwardRef<HTMLButtonElement | HTMLAnchorElement, AppButtonProps>(function AppButton({
  appVariant,
  className,
  debounceMs,
  disabled,
  disableDebounce,
  loading,
  onClick,
  ...props
}, ref) {
  const [actionState, setActionState] = useState<DebouncedActionState>(IDLE_STATE);
  const handleStateChange = useCallback((next: DebouncedActionState) => {
    setActionState((prev) => (prev.pending === next.pending && prev.cooling === next.cooling ? prev : next));
  }, []);
  const guardedClick = useDebouncedAction(onClick, {
    wait: debounceMs,
    disabled: disableDebounce || disabled || Boolean(loading) || !onClick,
    onStateChange: handleStateChange
  });
  const variant = resolveVariant({ ...props, appVariant });
  const buttonClassName = useMemo(() => joinClassNames(
    'app-button',
    `app-button--${variant}`,
    className
  ), [className, variant]);

  return (
    <AntButton
      {...props}
      ref={ref as never}
      className={buttonClassName}
      disabled={disabled}
      loading={loading}
      aria-busy={Boolean(loading || actionState.pending) || props['aria-busy'] || undefined}
      data-action-pending={actionState.pending || undefined}
      data-action-cooling={actionState.cooling || undefined}
      onClick={guardedClick}
    />
  );
});

export default AppButton;
