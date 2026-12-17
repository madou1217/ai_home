import { useCallback, useLayoutEffect, useRef } from 'react';
import { message } from 'antd';
import { isNativeTerminalKey, isRunningNativeTmux, readTerminalDirectory } from './use-terminal-directory';
import { useWebTerminalManager } from './web-terminal-context';

interface PendingOpen {
  key: string;
  controller: AbortController;
  result: Promise<boolean>;
}

/** 只接入原 tmux，绝不根据卡片的名字、目录或 NativeID 推断目标或启动命令。 */
export function useOpenSessionTerminal(): (sessionKey: string) => Promise<boolean> {
  const { isScopeLive, openVerifiedNativeTab } = useWebTerminalManager();
  const pending = useRef<PendingOpen | null>(null);
  const mounted = useRef(false);

  useLayoutEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
      pending.current?.controller.abort();
      pending.current = null;
    };
  }, [isScopeLive]);

  return useCallback((sessionKey: string) => {
    if (!mounted.current || !isScopeLive()) return Promise.resolve(false);
    // 合并连点。换选窗口时，只取消前一次只读检查，避免慢响应抢回焦点。
    if (pending.current && pending.current.key === sessionKey) return pending.current.result;
    pending.current?.controller.abort();
    pending.current = null;
    if (!isNativeTerminalKey(sessionKey)) {
      message.warning('此窗口没有可接入的 tmux 会话，请刷新窗口列表');
      return Promise.resolve(false);
    }
    const controller = new AbortController();
    const current = () => !controller.signal.aborted && isScopeLive();
    // 休眠时目录轮询已停，缓存不能作为接入依据。
    const result = readTerminalDirectory(controller.signal, 15_000).then((sessions) => {
      if (!current()) return false;
      const session = sessions.find((item) => isRunningNativeTmux(item) && item.sessionKey === sessionKey);
      if (!session) {
        message.warning('当前设备未找到仍在运行的原 tmux 会话，请刷新窗口列表');
        return false;
      }
      if (openVerifiedNativeTab(session)) return true;
      if (current()) message.warning('当前无法显示终端，请稍后重试');
      return false;
    }).catch((error: unknown) => {
      if (current()) {
        message.error(error instanceof Error && error.name === 'TimeoutError'
          ? '检查终端会话超时，请稍后重试' : '无法读取当前设备的终端会话，请稍后重试');
      }
      return false;
    }).finally(() => {
      if (pending.current?.controller === controller) pending.current = null;
    });
    pending.current = { key: sessionKey, controller, result };
    return result;
  }, [isScopeLive, openVerifiedNativeTab]);
}
