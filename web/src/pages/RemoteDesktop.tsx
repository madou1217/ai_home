import PageScaffold from '@/components/ui/PageScaffold';
import RemoteDesktopPanel from '@/features/remote-desktop/RemoteDesktopPanel';

// 独立页面：远程桌面面板自身消费 /remote-desktop/* 接口，不依赖插件报告。
// 插件页的「业务功能」入口继续保留，这里只是让通道在任何浏览器/扩展环境下都能打开。
export default function RemoteDesktop() {
  return (
    <PageScaffold
      title="远程桌面"
      code="REMOTE_DESKTOP"
      subTitle="从当前 Server 建立到远端 Mac / Windows 的多路径桌面通道；宿主或本机重启后会自动重连。"
      ghost
    >
      <RemoteDesktopPanel />
    </PageScaffold>
  );
}
