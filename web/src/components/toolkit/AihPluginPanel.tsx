import { useCallback, useEffect, useMemo, useState } from 'react';
import { Card, Collapse, Drawer, Empty, Input, Modal, Select, Space, Tag, Typography, message } from 'antd';
import {
  ApiOutlined,
  CheckCircleOutlined,
  DeleteOutlined,
  SettingOutlined,
  PauseCircleOutlined,
  PlayCircleOutlined,
  PlusOutlined,
  ReloadOutlined
} from '@ant-design/icons';
import Button from '@/components/ui/AppButton';
import { accountsAPI, listScheduledTasks, toolkitAPI } from '@/services/api';
import PluginAccountActions, { collectPluginActions } from './PluginAccountActions';
import AihPluginInstallModal from './AihPluginInstallModal';
import PluginRuntimePanel from './PluginRuntimePanel';
import type {
  AihPluginDoctorContribution,
  AihPluginDoctorReport,
  AihPluginInstalled,
  AihPluginInstance,
  AihPluginReport, Account, ScheduledTaskEvent
} from '@/types';

interface AihPluginGroup {
  pluginId: string;
  versions: AihPluginInstalled[];
  active?: AihPluginInstalled;
  instance?: AihPluginInstance;
  others: AihPluginInstalled[];
}

function compareVersion(left: string, right: string): number {
  return right.localeCompare(left, undefined, { numeric: true, sensitivity: 'base' });
}

export default function AihPluginPanel() {
  const [report, setReport] = useState<AihPluginReport | null>(null);
  const [doctor, setDoctor] = useState<AihPluginDoctorReport | null>(null);
  const [busy, setBusy] = useState('');
  const [installOpen, setInstallOpen] = useState(false);
  const [managePluginId, setManagePluginId] = useState('');
  const [invokePluginId, setInvokePluginId] = useState('');
  const [invokeContributionId, setInvokeContributionId] = useState('');
  const [invokeValue, setInvokeValue] = useState('{}');
  const [invokeResult, setInvokeResult] = useState('');
  const [invokeBusy, setInvokeBusy] = useState(false);
  const [activityAccounts,setActivityAccounts] = useState<Account[]>([]);
  const [activityEvents,setActivityEvents] = useState<ScheduledTaskEvent[]>([]);
  const [activityLoading,setActivityLoading] = useState(false);
  const [activityError,setActivityError] = useState('');
  const loadActivities = useCallback(async()=>{
    setActivityLoading(true);setActivityError('');
    try {
      const [accounts,tasks] = await Promise.all([accountsAPI.list(),listScheduledTasks()]);
      setActivityAccounts(accounts.accounts || []);
      setActivityEvents(tasks.events || []);
    } catch(error) {
      setActivityAccounts([]);setActivityEvents([]);
      setActivityError(error instanceof Error?error.message:'读取插件操作失败');
    } finally {setActivityLoading(false);}
  },[]);


  const load = useCallback(async () => {
    setBusy('load');
    try {
      const [nextReport, nextDoctor] = await Promise.all([
        toolkitAPI.getAihPlugins(),
        toolkitAPI.getAihPluginDoctor()
      ]);
      setReport(nextReport);
      setDoctor(nextDoctor);
    } catch (error) {
      message.error(error instanceof Error ? error.message : 'AIH 插件状态读取失败');
    } finally {
      setBusy('');
    }
  }, []);

  useEffect(() => { void load(); }, [load]);
  useEffect(() => { if(doctor?.contributions?.some(item=>item.capability==='account.activity' && item.active)) void loadActivities(); }, [doctor?.revision, loadActivities]);

  const operate = async (action: 'enable' | 'disable' | 'uninstall', input: Record<string, unknown>) => {
    setBusy(action);
    try {
      await toolkitAPI.operateAihPlugin(action, input);
      message.success(`AIH 插件${action === 'enable' ? '已启用' : action === 'disable' ? '已停用' : '已卸载'}`);
      await load();
    } catch (error) {
      message.error(error instanceof Error ? error.message : 'AIH 插件操作失败');
      await load();
    } finally {
      setBusy('');
    }
  };

  const confirmEnable = (plugin: AihPluginInstalled, instance?: AihPluginInstance) => {
    const upgrade = Boolean(instance && instance.version !== plugin.version);
    const inspected = doctor?.installed?.find(item => item.pluginId === plugin.pluginId && item.version === plugin.version && item.digest === plugin.digest);
    const permissions = plugin.permissions ?? inspected?.permissions ?? null;
    if (!inspected || doctor?.revision !== report?.revision) {
      message.warning('无法核对插件权限，请重新探测后再启用。');
      return;
    }
    Modal.confirm({
      title: upgrade ? '确认切换插件版本' : '确认启用插件',
      content: (
        <Space direction="vertical" size={8} style={{ width: '100%' }}>
          <Typography.Text strong>{plugin.pluginId}@{plugin.version}</Typography.Text>
          {plugin.signature?.status !== 'signed' ? <Typography.Text type="warning">此制品未验证发布者签名，请确认来源可信。</Typography.Text> : null}
          {permissions?.accountRequest === true ? <Typography.Text>账号请求：允许该插件通过宿主使用当前账号的认证请求能力。</Typography.Text> : null}
          <Typography.Text type="secondary">完整权限声明（不包含凭据值）</Typography.Text>
          <pre style={{ maxHeight: 240, overflow: 'auto', whiteSpace: 'pre-wrap', fontSize: 12 }}>{JSON.stringify(permissions || {}, null, 2)}</pre>
          <Typography.Text type="secondary">确认后按所示权限启用当前版本。</Typography.Text>
        </Space>
      ),
      okText: '同意权限并启用',
      cancelText: '取消',
      onOk: () => operate('enable', {
        pluginId: plugin.pluginId,
        version: plugin.version,
        instanceId: instance?.instanceId || plugin.pluginId,
        expectedRevision: report?.revision,
        acceptPermissions: true
      })
    });
  };

  const installed = report?.installed || [];
  const instances = report?.instances || [];
  // 按 pluginId 聚合：当前实例版本作为主卡，旧版本收进折叠区，避免所有版本平铺。
  const groups = useMemo<AihPluginGroup[]>(() => {
    const byId = new Map<string, AihPluginGroup>();
    for (const plugin of installed) {
      const group = byId.get(plugin.pluginId) || { pluginId: plugin.pluginId, versions: [], others: [] };
      if (!group.versions.some((item) => item.version === plugin.version)) {
        group.versions.push(plugin);
      }
      byId.set(plugin.pluginId, group);
    }
    for (const instance of instances) {
      const group = byId.get(instance.pluginId) || { pluginId: instance.pluginId, versions: [], others: [] };
      if (!group.instance || (instance.enabled && !group.instance.enabled)) group.instance = instance;
      byId.set(instance.pluginId, group);
    }
    const result = Array.from(byId.values());
    for (const group of result) {
      group.versions.sort((left, right) => compareVersion(left.version, right.version));
      const activeVersion = group.instance?.version;
      group.active = group.versions.find((item) => item.version === activeVersion) || group.versions[0];
      group.others = group.versions.filter((item) => item.version !== group.active?.version);
    }
    return result.sort((left, right) => left.pluginId.localeCompare(right.pluginId));
  }, [installed, instances]);
  // 同一个插件的多个安装版本会重复列出同一贡献项；目录只展示一份，并优先保留活跃版本。
  const contributionCatalog = useMemo(() => {
    const byKey = new Map<string, AihPluginDoctorContribution>();
    for (const item of doctor?.contributions || []) {
      const key = `${item.pluginId}:${item.contributionId}`;
      const previous = byKey.get(key);
      if (!previous || (item.active && !previous.active)) byKey.set(key, item);
    }
    return Array.from(byKey.values()).sort((left, right) => {
      if (left.active !== right.active) return left.active ? -1 : 1;
      if (left.capability !== right.capability) return left.capability.localeCompare(right.capability);
      return `${left.pluginId}:${left.contributionId}`.localeCompare(`${right.pluginId}:${right.contributionId}`);
    });
  }, [doctor]);
  const capabilityCatalog = useMemo(() => {
    const counts = new Map<string, number>();
    for (const item of contributionCatalog) {
      counts.set(item.capability, (counts.get(item.capability) || 0) + 1);
    }
    return Array.from(counts.entries()).sort(([left], [right]) => left.localeCompare(right));
  }, [contributionCatalog]);
  const contributionsFor = (pluginId: string) => (doctor?.contributions || []).filter((item) => item.pluginId === pluginId);
  const hasInstanceManager = (pluginId: string) => contributionsFor(pluginId).some((item) => item.capability === 'app.instances' && item.active);
  const directContributions = (pluginId: string) => contributionsFor(pluginId).filter(item => item.active && item.capability !== 'account.activity');
  const openInvoke = (pluginId: string) => {
    const list = directContributions(pluginId);
    setInvokePluginId(pluginId);
    setInvokeContributionId(list[0]?.contributionId || '');
    setInvokeValue(list[0]?.capability === 'app.instances' ? '{\n  "kind": "list"\n}' : '{\n  "action": "describe"\n}');
    setInvokeResult('');
  };
  const runInvoke = async () => {
    if (!invokeContributionId) return;
    let parsed: unknown = {};
    try {
      parsed = invokeValue.trim() ? JSON.parse(invokeValue) : {};
    } catch {
      message.error('value 必须是合法 JSON');
      return;
    }
    setInvokeBusy(true);
    setInvokeResult('');
    try {
      const result = await toolkitAPI.invokeAihPlugin({
        contributionId: invokeContributionId,
        value: parsed,
        timeoutMs: 120000
      });
      setInvokeResult(JSON.stringify(result.value ?? result, null, 2));
    } catch (error) {
      setInvokeResult(error instanceof Error ? error.message : '调用失败');
    } finally {
      setInvokeBusy(false);
    }
  };
  const signatureTag = (signature?: { status?: string; keyId?: string }) => {
    if (signature?.status === 'signed') return <Tag color="success">已签名</Tag>;
    if (signature?.status === 'untrusted') return <Tag color="warning">签名未验证</Tag>;
    return <Tag>未签名</Tag>;
  };
  return (
    <section className="toolkit-page toolkit-domain-panel" aria-labelledby="toolkit-aih-plugins">
      <header className="toolkit-panel-header">
        <div>
          <div className="toolkit-panel-kicker">AIH CAPABILITY PLUGINS</div>
          <h2 id="toolkit-aih-plugins">AIH 能力插件</h2>
          <Typography.Text type="secondary">安装并管理 AIH 插件，直接使用已启用插件提供的功能。</Typography.Text>
        </div>
        <Space>
          <Button icon={<PlusOutlined />} type="primary" onClick={() => setInstallOpen(true)}>安装</Button>
          <Button icon={<ReloadOutlined />} loading={busy === 'load'} onClick={() => void load()}>重新探测</Button>
        </Space>
      </header>
      {!groups.length ? <Empty description="当前没有已安装的 AIH 插件" /> : null}
      <Space direction="vertical" size={12} style={{ width: '100%' }}>
        {groups.map((group) => {
          const plugin = group.active;
          const instance = group.instance;
          const enabled = Boolean(instance?.enabled);
          const running = enabled && contributionsFor(group.pluginId).some(item => item.active);
          const stateLabel = instance ? (enabled ? (running ? '运行中' : '已启用 · 未激活') : '已停用') : '未启用';
          const activityContributions = contributionsFor(group.pluginId).filter(item => item.capability === 'account.activity' && item.active);
          return (
            <Card
              key={group.pluginId}
              size="small"
              title={(
                <Space wrap>
                  <strong>{group.pluginId}</strong>
                  {plugin ? <Tag>{plugin.version}</Tag> : instance ? <Tag>{instance.version}</Tag> : null}
                  <Tag color="processing">{plugin?.kind || 'capability'}</Tag>
                  {plugin ? signatureTag(plugin.signature) : null}
                  {group.others.length ? <Tag>{group.others.length} 个旧版本</Tag> : null}
                </Space>
              )}
            >
              <Space direction="vertical" size={8} style={{ width: '100%' }}>
                {!activityContributions.length ? <Typography.Text type="secondary">贡献项：{plugin?.contributes?.length ? plugin.contributes.join(' · ') : '未声明'}</Typography.Text> : null}
                <Space wrap>
                  <Tag icon={<CheckCircleOutlined />} color={running ? 'success' : 'default'}>{stateLabel}</Tag>

                  {enabled && instance ? (
                    <Button key="disable" size="small" disabled={Boolean(busy)} icon={<PauseCircleOutlined />} loading={busy === 'disable'} onClick={() => operate('disable', { instanceId: instance.instanceId, expectedRevision: report?.revision })}>停用</Button>
                  ) : plugin ? (
                    <Button key="enable" size="small" type="primary" disabled={Boolean(busy)} icon={<PlayCircleOutlined />} loading={busy === 'enable'} onClick={() => confirmEnable(plugin, instance)}>启用</Button>
                  ) : null}
                  {!enabled && plugin ? (
                    <Button size="small" danger disabled={Boolean(busy)} icon={<DeleteOutlined />} loading={busy === 'uninstall'} onClick={() => void operate('uninstall', { pluginId: group.pluginId, version: plugin.version, expectedRevision: report?.revision })}>卸载</Button>
                  ) : null}
                  {directContributions(group.pluginId).length ? (
                    <Button size="small" icon={<ApiOutlined />} onClick={() => openInvoke(group.pluginId)}>调用</Button>
                  ) : null}
                  {hasInstanceManager(group.pluginId) ? (
                    <Button size="small" icon={<SettingOutlined />} onClick={() => setManagePluginId(group.pluginId)}>管理</Button>
                  ) : null}
                </Space>
                {activityContributions.length ? (
                  <>
                    {activityError ? <Typography.Text type="danger">{activityError}</Typography.Text> : null}
                    <PluginAccountActions pluginId={group.pluginId} actions={collectPluginActions(group.pluginId,activityAccounts,activityEvents)} loading={activityLoading} onRefresh={()=>void loadActivities()}/>
                  </>
                ) : null}
                {group.others.length ? (
                  <Collapse
                    ghost
                    size="small"
                    items={[{
                      key: 'versions',
                      label: `其他已安装版本（${group.others.length}）`,
                      children: (
                        <Space direction="vertical" size={4}>
                          {group.others.map((item) => (
                            <Space key={item.version} wrap size={6}>
                              <Tag>{item.version}</Tag>
                              {signatureTag(item.signature)}
                              <Button size="small" disabled={Boolean(busy)} icon={<PlayCircleOutlined />} loading={busy === 'enable'} onClick={() => confirmEnable(item, instance)}>切换到此版本</Button>
                              <Button
                                size="small"
                                danger
                                icon={<DeleteOutlined />}
                                loading={busy === 'uninstall'}
                                onClick={() => void operate('uninstall', { pluginId: group.pluginId, version: item.version })}
                              >移除</Button>
                            </Space>
                          ))}
                        </Space>
                      )
                    }]}
                  />
                ) : null}
              </Space>
            </Card>
          );
        })}
      </Space>
      {capabilityCatalog.length ? (
        <Card size="small" title="声明的能力槽">
          <Space wrap size={[6, 6]}>
            {capabilityCatalog.map(([capability, count]) => (
              <Tag key={capability}>{capability} × {count}</Tag>
            ))}
          </Space>
        </Card>
      ) : null}
      <Drawer
        title={managePluginId ? `${managePluginId} · 管理` : '插件管理'}
        width={1120}
        open={Boolean(managePluginId)}
        onClose={() => setManagePluginId('')}
        destroyOnClose
      >
        {managePluginId ? <PluginRuntimePanel pluginId={managePluginId} embedded /> : null}
      </Drawer>
      <Modal
        title={invokePluginId ? `调用 ${invokePluginId}` : '调用插件'}
        open={Boolean(invokePluginId)}
        width={760}
        onCancel={() => setInvokePluginId('')}
        footer={[
          <Button key="close" onClick={() => setInvokePluginId('')}>关闭</Button>,
          <Button key="run" type="primary" loading={invokeBusy} disabled={!invokeContributionId} onClick={() => void runInvoke()}>调用</Button>
        ]}
      >
        <Space direction="vertical" size={10} style={{ width: '100%' }}>
          <Select
            style={{ width: '100%' }}
            value={invokeContributionId || undefined}
            placeholder="选择 contributionId"
            options={directContributions(invokePluginId).map((item) => ({
              value: item.contributionId,
              label: `${item.contributionId} · ${item.capability}${item.active ? '' : ' · 未激活'}`
            }))}
            onChange={(value) => setInvokeContributionId(value)}
          />
          <Input.TextArea
            rows={7}
            value={invokeValue}
            onChange={(event) => setInvokeValue(event.target.value)}
            spellCheck={false}
          />
          {invokeResult ? <pre className="plugin-runtime-log">{invokeResult}</pre> : null}
        </Space>
      </Modal>
      {contributionCatalog.length ? (
        <Card size="small" title="贡献项目录">
          <Space direction="vertical" size={6} style={{ width: '100%' }}>
            {contributionCatalog.map((item) => {
              const scope = item.scope
                ? (Object.entries(item.scope) as Array<[string, string[]]>)
                  .flatMap(([key, values]) => (values?.length ? [`${key}:${values.join('|')}`] : []))
                  .join(' ')
                : '';
              return (
                <Space wrap key={`${item.pluginId}:${item.contributionId}`} size={6}>
                  <Tag color="processing">{item.capability}</Tag>
                  {item.reserved ? <Tag color="warning">预留</Tag> : null}
                  <Tag color={item.active ? 'success' : 'default'}>{item.active ? '活跃' : '未激活'}</Tag>
                  <Typography.Text code>{item.contributionId}</Typography.Text>
                  <Typography.Text type="secondary">
                    {item.pluginId} · order {item.order} · {item.failurePolicy}
                    {scope ? ` · scope ${scope}` : ''}
                    {item.calls > 0
                      ? ` · 调用 ${item.calls} · 失败 ${item.failures} · 拒绝 ${item.rejections} · 最近 ${item.lastDurationMs}ms`
                      : ' · 尚未调用'}
                  </Typography.Text>
                  {item.lastError ? <Tag color="error">{item.lastError}</Tag> : null}
                  {item.lastRejectReason ? <Tag color="warning">拒绝：{item.lastRejectReason}</Tag> : null}
                </Space>
              );
            })}
          </Space>
        </Card>
      ) : null}
      {doctor?.warnings?.length ? (
        <Card size="small" title="Doctor 警告">
          <Space direction="vertical" size={4} style={{ width: '100%' }}>
            {doctor.warnings.map((warning, index) => (
              <Typography.Text type="secondary" key={`${warning.code}:${warning.pluginId || ''}:${index}`}>
                {warning.code}
                {warning.pluginId ? ` · ${warning.pluginId}` : ''}
                {warning.detail ? ` · ${warning.detail}` : ''}
              </Typography.Text>
            ))}
          </Space>
        </Card>
      ) : null}
      {doctor ? <Typography.Text type="secondary" style={{ display: 'block', marginTop: 12 }}>Doctor：{doctor.ok ? '健康' : `${doctor.issues?.length || 0} 个问题`}；runtime {String(doctor.runtime?.state || 'unknown')}</Typography.Text> : null}
      <AihPluginInstallModal
        open={installOpen}
        onClose={() => setInstallOpen(false)}
        onInstalled={() => void load()}
      />
    </section>
  );
}
