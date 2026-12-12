import PageScaffold from '@/components/ui/PageScaffold';
import PluginPage from '@/features/plugins/PluginPage';

export default function Plugins() {
  return <PageScaffold title="插件管理" code="PLUGINS" subTitle="在所选 Server 上管理插件并使用业务功能。" ghost>
    <PluginPage />
  </PageScaffold>;
}
