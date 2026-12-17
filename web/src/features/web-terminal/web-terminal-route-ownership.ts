import { useCallback, useRef, useState } from 'react';

// 会话窗口及其历史入口都只渲染卡片，不再自带终端。仅由实际挂载的内嵌
// 视图接管浮窗。异步打开回调也须同步看到刚发生的接管/释放，不能仅凭路径判断。
export function useTerminalOverviewOwnership() {
  const [overviewVisible, setVisible] = useState(false);
  const visible = useRef(false);
  const setOverviewVisible = useCallback((value: boolean) => {
    visible.current = value;
    setVisible(value);
  }, []);
  const isOverviewVisible = useCallback(() => visible.current, []);
  return { overviewVisible, setOverviewVisible, isOverviewVisible };
}
