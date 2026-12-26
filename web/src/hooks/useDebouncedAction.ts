import { useCallback, useEffect, useRef } from 'react';

export interface DebouncedActionState {
  pending: boolean;
  cooling: boolean;
}

interface DebouncedActionOptions {
  wait?: number;
  disabled?: boolean;
  onStateChange?: (state: DebouncedActionState) => void;
}

function isPromiseLike(value: unknown): value is Promise<unknown> {
  return Boolean(value && typeof (value as Promise<unknown>).then === 'function');
}

export function useDebouncedAction<TArgs extends unknown[]>(
  handler: ((...args: TArgs) => unknown) | undefined,
  options: DebouncedActionOptions = {}
) {
  const { wait = 420, disabled = false, onStateChange } = options;
  const lockedRef = useRef(false);
  const timerRef = useRef<number | null>(null);
  const mountedRef = useRef(true);
  const onStateChangeRef = useRef(onStateChange);
  onStateChangeRef.current = onStateChange;

  const notifyState = useCallback((state: DebouncedActionState) => {
    if (!mountedRef.current) return;
    onStateChangeRef.current?.(state);
  }, []);

  const releaseAfterWait = useCallback(() => {
    if (timerRef.current !== null) {
      window.clearTimeout(timerRef.current);
    }

    notifyState({ pending: false, cooling: true });
    timerRef.current = window.setTimeout(() => {
      lockedRef.current = false;
      timerRef.current = null;
      notifyState({ pending: false, cooling: false });
    }, wait);
  }, [notifyState, wait]);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      if (timerRef.current !== null) {
        window.clearTimeout(timerRef.current);
        timerRef.current = null;
      }
      lockedRef.current = false;
    };
  }, []);

  return useCallback((...args: TArgs) => {
    if (!handler) return undefined;
    if (disabled) return handler(...args);
    if (lockedRef.current) return undefined;

    lockedRef.current = true;
    let result: unknown;
    try {
      result = handler(...args);
    } catch (error) {
      releaseAfterWait();
      throw error;
    }

    if (isPromiseLike(result)) {
      notifyState({ pending: true, cooling: false });
      result.finally(releaseAfterWait);
    } else {
      releaseAfterWait();
    }

    return result;
  }, [disabled, handler, notifyState, releaseAfterWait]);
}
