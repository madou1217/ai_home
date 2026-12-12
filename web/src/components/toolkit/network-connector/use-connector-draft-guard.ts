import { useEffect } from "react";
import { history } from "@umijs/max";
import { Modal } from "antd";

// Keep drafts in this device workspace. Never put keys into URL or browser storage.
export function useConnectorDraftGuard(dirty: boolean) {
  useEffect(() => {
    if (!dirty) return;
    const beforeUnload = (event: BeforeUnloadEvent) => {
      event.preventDefault();
      event.returnValue = "";
    };
    window.addEventListener("beforeunload", beforeUnload);
    let dialog: ReturnType<typeof Modal.confirm> | undefined;
    const unblock = history.block((transition) => {
      if (dialog) return;
      dialog = Modal.confirm({
        title: "连接设置尚未保存",
        content: "离开会放弃本页的修改，已保存的连接配置不受影响。",
        okText: "放弃修改并离开",
        cancelText: "继续编辑",
        onOk: () => {
          unblock();
          transition.retry();
        },
        afterClose: () => {
          dialog = undefined;
        },
      });
    });
    return () => {
      unblock();
      dialog?.destroy();
      window.removeEventListener("beforeunload", beforeUnload);
    };
  }, [dirty]);
}
